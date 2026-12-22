package audio

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"

	"github.com/thedavidweng/openkara/internal/model"
)

var kitMuxMagic = []byte{0x01, 0xce, 0xd7}

type refreshableMultitrackError struct{ err error }

func (e refreshableMultitrackError) Error() string { return e.err.Error() }
func (e refreshableMultitrackError) Unwrap() error { return e.err }

type muxDemuxed struct {
	paths   map[uint8]string
	cleanup func()
}

func readExactlyOrEOF(reader io.Reader, buf []byte) (bool, error) {
	_, err := io.ReadFull(reader, buf)
	if errors.Is(err, io.EOF) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// demuxKitMuxV1 reads one complete kit_mux_v1 stream into temporary stem
// files. Chunks for every entry must be contiguous and in offset order, which
// keeps validation independent of the source-declared stem list.
func demuxKitMuxV1(reader io.Reader, specs []model.PreviewStemSpec) (muxDemuxed, error) {
	declared := map[uint8]bool{}
	for _, spec := range specs {
		if spec.EntryID == 0 || declared[spec.EntryID] {
			return muxDemuxed{}, errors.New("multitrack stem entry ids must be unique")
		}
		declared[spec.EntryID] = true
	}
	header := make([]byte, 4)
	if _, err := io.ReadFull(reader, header); err != nil {
		return muxDemuxed{}, fmt.Errorf("read multitrack header: %w", err)
	}
	if header[0] != kitMuxMagic[0] || header[1] != kitMuxMagic[1] || header[2] != kitMuxMagic[2] || header[3] == 0 {
		return muxDemuxed{}, errors.New("invalid kit_mux_v1 header")
	}
	count := int(header[3])
	type entry struct {
		total   uint64
		written uint64
		file    *os.File
		path    string
	}
	entries := map[uint8]*entry{}
	directory := make([]byte, 5)
	for i := 0; i < count; i++ {
		if _, err := io.ReadFull(reader, directory); err != nil {
			return muxDemuxed{}, fmt.Errorf("read multitrack directory: %w", err)
		}
		id := directory[0]
		if id == 0 || entries[id] != nil {
			return muxDemuxed{}, errors.New("invalid or duplicate multitrack directory entry")
		}
		entries[id] = &entry{total: uint64(binary.BigEndian.Uint32(directory[1:5]))}
	}
	files := []*os.File{}
	cleanup := func() {
		for _, file := range files {
			path := file.Name()
			_ = file.Close()
			_ = os.Remove(path)
		}
	}
	fail := func(err error) (muxDemuxed, error) {
		cleanup()
		return muxDemuxed{}, err
	}
	for _, spec := range specs {
		entry := entries[spec.EntryID]
		if entry == nil {
			return muxDemuxed{}, errors.New("multitrack directory is missing a declared stem entry")
		}
		if entry.total != spec.SizeBytes {
			return muxDemuxed{}, errors.New("multitrack directory size disagrees with the stem spec")
		}
	}
	for id, entry := range entries {
		if !declared[id] {
			continue
		}
		file, err := os.CreateTemp("", "openkara-preview-stem-*")
		if err != nil {
			return fail(err)
		}
		files = append(files, file)
		entry.file, entry.path = file, file.Name()
	}
	chunkHeader := make([]byte, 9)
	for {
		ok, err := readExactlyOrEOF(reader, chunkHeader)
		if err != nil {
			return fail(fmt.Errorf("read multitrack chunk header: %w", err))
		}
		if !ok {
			break
		}
		id := chunkHeader[0]
		entry := entries[id]
		if entry == nil {
			return fail(errors.New("multitrack chunk references an undeclared entry"))
		}
		length := uint64(binary.BigEndian.Uint32(chunkHeader[1:5]))
		offset := uint64(binary.BigEndian.Uint32(chunkHeader[5:9]))
		if offset != entry.written || offset+length > entry.total {
			return fail(errors.New("multitrack chunks are out of order or exceed the declared size"))
		}
		writer := io.Writer(io.Discard)
		if entry.file != nil {
			writer = entry.file
		}
		written, err := io.CopyN(writer, reader, int64(length))
		entry.written += uint64(written)
		if err != nil {
			return fail(fmt.Errorf("read multitrack chunk payload: %w", err))
		}
	}
	for _, spec := range specs {
		entry := entries[spec.EntryID]
		if entry.written != spec.SizeBytes {
			return fail(fmt.Errorf("multitrack stem %s incomplete: %d of %d bytes", spec.ID, entry.written, spec.SizeBytes))
		}
	}
	paths := map[uint8]string{}
	for id, entry := range entries {
		if entry.file == nil {
			continue
		}
		if err := entry.file.Close(); err != nil {
			return fail(err)
		}
		paths[id] = entry.path
	}
	var once sync.Once
	return muxDemuxed{paths: paths, cleanup: func() { once.Do(cleanup) }}, nil
}

type removeFilesCleanup struct {
	paths []string
	once  sync.Once
}

func (c *removeFilesCleanup) cleanup() {
	c.once.Do(func() {
		for _, path := range c.paths {
			_ = os.Remove(path)
		}
	})
}

func alignMultitrackStemTracks(tracks []StemTrack) ([]StemTrack, error) {
	if len(tracks) == 0 {
		return nil, errors.New("audio: multitrack preview has no stems")
	}
	if err := validateOneStemTrack(tracks[0]); err != nil {
		return nil, err
	}
	reference := normalizeStemTrack(tracks[0])
	targetRate, targetFrames := stemTrackRate(reference), stemTrackFrames(reference)
	tolerance := float64(max(2, targetRate*stemTimelineToleranceMS/1000))
	aligned := make([]StemTrack, len(tracks))
	for i, track := range tracks {
		var err error
		aligned[i], err = alignStemTrack(track, targetRate, targetFrames, tolerance)
		if err != nil {
			closeStemTracks(aligned[:i])
			return nil, err
		}
	}
	return aligned, nil
}

func (e *Engine) decodeMultitrackPreviewOnce(ctx context.Context, preview model.StreamingPreview) (*loadedMedia, error) {
	multitrack := preview.Multitrack
	if multitrack == nil || multitrack.Container.URL == "" {
		return nil, errors.New("audio: multitrack preview has no container URL")
	}
	if len(multitrack.Stems) == 0 {
		return nil, errors.New("audio: multitrack preview has no stems")
	}
	client, err := e.streamingMediaClient(preview.SourceID)
	if err != nil {
		return nil, err
	}
	headers, err := e.validatedPreviewHeaders(preview.SourceID, multitrack.Container.URL, multitrack.Container.Headers)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, multitrack.Container.URL, nil)
	if err != nil {
		return nil, err
	}
	copyHeaders(request.Header, headers)
	response, err := doWithStallTimeout(client, request, e.mediaStallTimeout)
	if err != nil {
		if isInvalidMediaResourceError(err) {
			return nil, err
		}
		return nil, refreshableMultitrackError{err}
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		err := errors.New("multitrack upstream returned " + response.Status)
		if response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusGone {
			err = refreshableMultitrackError{err}
		}
		return nil, err
	}
	demuxed, err := demuxKitMuxV1(response.Body, multitrack.Stems)
	if err != nil {
		return nil, refreshableMultitrackError{err}
	}
	tracks := make([]StemTrack, 0, len(multitrack.Stems))
	remove := &removeFilesCleanup{}
	closeAll := func() {
		closeStemTracks(tracks)
		remove.cleanup()
		demuxed.cleanup()
	}
	defer func() {
		if err != nil {
			closeAll()
		}
	}()
	for _, spec := range multitrack.Stems {
		path := demuxed.paths[spec.EntryID]
		if path == "" {
			err = fmt.Errorf("multitrack stem %s missing from container", spec.ID)
			return nil, err
		}
		remove.paths = append(remove.paths, path)
		var track StemTrack
		track, err = decodeStemFile(path, StemRolePreview)
		if err != nil {
			return nil, fmt.Errorf("decode multitrack stem %s: %w", spec.ID, err)
		}
		track.PreviewID, track.PreviewRole, track.PreviewLabel = spec.ID, spec.Role, spec.Label
		track.Volume = 1
		tracks = append(tracks, track)
	}
	aligned, err := alignMultitrackStemTracks(tracks)
	if err != nil {
		return nil, err
	}
	tracks = aligned
	songID := model.StreamingQueueID(preview.SourceID, preview.RemoteTrackID)
	title, artist, album := preview.Title, preview.Artist, preview.Album
	song := model.Song{Hash: songID, FilePath: &multitrack.Container.URL, Title: &title, Artist: &artist, Album: &album, DurationMS: preview.DurationMs}
	reference := tracks[0].PCM
	return &loadedMedia{song: song, original: reference, originalTrack: StemTrack{}, stemTracks: tracks, cleanup: closeAll}, nil
}

func sameMultitrackShape(a, b *model.ResolvedMultitrack) bool {
	if a == nil || b == nil || len(a.Stems) != len(b.Stems) {
		return false
	}
	for i := range a.Stems {
		if a.Stems[i].ID != b.Stems[i].ID || a.Stems[i].EntryID != b.Stems[i].EntryID || a.Stems[i].SizeBytes != b.Stems[i].SizeBytes {
			return false
		}
	}
	return true
}

func (e *Engine) decodeMultitrackPreview(ctx context.Context, preview model.StreamingPreview, allowRefresh bool) (*loadedMedia, error) {
	media, err := e.decodeMultitrackPreviewOnce(ctx, preview)
	if err == nil || !allowRefresh || e.streamingPreviewResolver == nil {
		return media, err
	}
	var refreshable refreshableMultitrackError
	if !errors.As(err, &refreshable) {
		return nil, err
	}
	fresh, resolveErr := e.streamingPreviewResolver.Preview(ctx, preview.SourceID, preview.RemoteTrackID)
	if resolveErr != nil {
		return nil, resolveErr
	}
	if !sameMultitrackShape(preview.Multitrack, fresh.Multitrack) {
		return nil, errors.New("refreshed multitrack preview no longer declares the same stems")
	}
	return e.decodeMultitrackPreviewOnce(ctx, fresh)
}
