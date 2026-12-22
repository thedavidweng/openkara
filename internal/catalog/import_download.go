package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

type resolvedMedia struct {
	URL           string            `json:"url"`
	Headers       map[string]string `json:"headers"`
	ExpiresAt     *string           `json:"expires_at"`
	ContentType   string            `json:"content_type"`
	FileExtension string            `json:"file_extension"`
	SizeBytes     *uint64           `json:"size_bytes"`
	DurationMS    *uint64           `json:"duration_ms"`
	BitRate       *uint32           `json:"bit_rate"`
}

type mediaResolution struct {
	Kind    string `json:"kind"`
	Refusal *struct {
		Reason  string `json:"reason"`
		Message string `json:"message"`
	} `json:"refusal"`
	Media     *resolvedMedia          `json:"media"`
	Container *model.PreviewContainer `json:"container"`
	StemSpecs []model.PreviewStemSpec `json:"stems"`
	// ReportAfterMS is how long an offline song must play to count as a play.
	ReportAfterMS uint64 `json:"report_after_ms"`
}

func (r mediaResolution) refused() error {
	if r.Refusal != nil && r.Refusal.Message != "" {
		return errors.New(r.Refusal.Message)
	}
	return errors.New("preview refused")
}

func (s *Service) resolveMediaPurpose(ctx context.Context, sourceID, remoteID, purpose string) (mediaResolution, error) {
	var resolution mediaResolution
	err := s.source.CallSource(ctx, sourceID, "media.resolve", map[string]any{"track_id": remoteID, "purpose": purpose}, &resolution)
	return resolution, err
}

func (s *Service) resolveMedia(ctx context.Context, sourceID, remoteID string) (mediaResolution, error) {
	return s.resolveMediaPurpose(ctx, sourceID, remoteID, "import")
}

func sanitizeDownloadExtension(ext string) string {
	ext = strings.ToLower(strings.TrimPrefix(ext, "."))
	if len(ext) == 0 || len(ext) > 8 {
		return "bin"
	}
	for _, c := range []byte(ext) {
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
			return "bin"
		}
	}
	return ext
}

// transferMedia copies a media resource to dst, and calls progress after each
// write with the bytes copied and the total, or -1 when that is unknown.
func (s *Service) transferMedia(ctx context.Context, sourceID, rawURL string, headers map[string]string, limit int64, dst io.Writer, progress func(written, total int64)) error {
	if rawURL == "" {
		return errors.New("source returned an empty media URL")
	}
	if err := s.validateMediaRequest(sourceID, rawURL, headers); err != nil {
		return err
	}
	client, err := s.mediaClientFor(sourceID)
	if err != nil {
		return err
	}
	// Downloads share the link, so only silence is bounded, never the total time.
	stall := s.importStallTimeout()
	stalled := fmt.Errorf("media download stalled, no data for %s: %w", stall, context.DeadlineExceeded)
	downloadCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	timer := time.AfterFunc(stall, func() { cancel(stalled) })
	defer timer.Stop()
	// fail reports why the transfer ended: the job, the stall timer or the transport.
	fail := func(err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if context.Cause(downloadCtx) == stalled {
			return stalled
		}
		return err
	}
	bodyClient := *client
	bodyClient.Timeout = 0
	req, err := http.NewRequestWithContext(downloadCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	res, err := bodyClient.Do(req)
	if err != nil {
		return fail(err)
	}
	timer.Reset(stall)
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return errors.New("media upstream returned " + res.Status)
	}
	written := int64(0)
	buf := make([]byte, 128*1024)
	for {
		n, readErr := res.Body.Read(buf)
		if n > 0 {
			if _, err := dst.Write(buf[:n]); err != nil {
				return err
			}
			written += int64(n)
			if written > limit {
				return fmt.Errorf("downloaded media exceeds %d MiB", limit>>20)
			}
			if progress != nil {
				progress(written, res.ContentLength)
			}
			timer.Reset(stall)
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return fail(readErr)
		}
	}
}

func (s *Service) downloadMedia(ctx context.Context, job *importJob, track model.StreamingTrack, media resolvedMedia) (string, string, error) {
	file, err := os.CreateTemp("", "openkara-stream-*."+sanitizeDownloadExtension(media.FileExtension))
	if err != nil {
		return "", "", err
	}
	path := file.Name()
	hash, lastPercent := sha256.New(), -1
	err = s.transferMedia(ctx, job.sourceID, media.URL, media.Headers, 1024<<20, io.MultiWriter(file, hash), func(written, total int64) {
		if total <= 0 {
			return
		}
		if percent := int(written * 100 / total); percent != lastPercent {
			lastPercent = percent
			p := uint8(min(100, percent))
			s.report(job, track, model.StreamingImportTrackState{Kind: "downloading", Percent: &p})
		}
	})
	if err = errors.Join(err, file.Close()); err != nil {
		_ = os.Remove(path)
		return "", "", err
	}
	return path, hex.EncodeToString(hash.Sum(nil)), nil
}

func decisionMeta(track model.StreamingTrack, path string) model.LibraryDecisionMeta {
	meta := model.LibraryDecisionMeta{Title: &track.Title, Artist: &track.Artist, Album: track.Album, DurationMS: track.DurationMS, Format: strings.TrimPrefix(filepath.Ext(path), ".")}
	if info, err := os.Stat(path); err == nil {
		meta.FileSizeBytes = uint64(info.Size())
	}
	return meta
}

func (s *Service) importFile(ctx context.Context, job *importJob, track model.StreamingTrack, path string) (string, error) {
	if s.library == nil {
		return "", errors.New("library service is not configured")
	}
	s.report(job, track, stateKind("importing"))
	result, err := s.library.ImportSongs(ctx, []string{path}, model.ImportSongsOptions{SuppressUpdateHook: true})
	if err != nil {
		return "", err
	}
	if len(result.Imported) == 0 {
		if len(result.Failed) > 0 && result.Failed[0].Error != nil {
			return "", errors.New(result.Failed[0].Error.Message)
		}
		return "", errors.New("library did not import downloaded track")
	}
	return result.Imported[0].Hash, nil
}

type fetchedImportTrack struct {
	track       model.StreamingTrack
	refusal     *model.ImportRefusal
	path        string
	sha256      string
	songID      string // set once the audio is in the library
	artworkData []byte
	lyricsRaw   string
	err         error
}

func (s *Service) fetchImportTrack(ctx context.Context, job *importJob, track model.StreamingTrack, fetchDetails bool) fetchedImportTrack {
	if ctx.Err() != nil || job.isCancelled() {
		return fetchedImportTrack{track: track, err: context.Canceled}
	}
	if track.Refusal != nil {
		return fetchedImportTrack{track: track, refusal: track.Refusal}
	}
	s.report(job, track, stateKind("downloading"))
	resolution, err := s.resolveMedia(ctx, job.sourceID, track.RemoteTrackID)
	if err != nil {
		return fetchedImportTrack{track: track, err: err}
	}
	if resolution.Kind == "refusal" {
		reason := "unavailable"
		if resolution.Refusal != nil {
			reason = resolution.Refusal.Reason
		}
		refusal := refusalModel(track, reason)
		return fetchedImportTrack{track: track, refusal: &refusal}
	}
	if resolution.Kind == "multitrack" {
		return fetchedImportTrack{track: track, err: errors.New("multitrack media is available only for preview")}
	}
	if resolution.Kind != "media" || resolution.Media == nil {
		return fetchedImportTrack{track: track, err: errors.New("source returned invalid media resolution")}
	}

	metaCtx, cancelMeta := context.WithCancel(ctx)
	defer cancelMeta()

	var (
		artworkData []byte
		lyricsRaw   string
		wg          sync.WaitGroup
	)
	if fetchDetails {
		if track.CoverURL != nil && s.artwork != nil {
			coverURL := *track.CoverURL
			wg.Add(1)
			go func() {
				defer wg.Done()
				if data, _, artErr := s.artwork.Load(metaCtx, coverURL); artErr == nil && len(data) > 0 {
					artworkData = data
				}
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if raw, lyricErr := s.Lyrics(metaCtx, job.sourceID, track.RemoteTrackID); lyricErr == nil && strings.TrimSpace(raw) != "" {
				lyricsRaw = raw
			}
		}()
	}

	path, sha, audioErr := s.downloadMedia(ctx, job, track, *resolution.Media)
	if audioErr != nil {
		cancelMeta()
		wg.Wait()
		return fetchedImportTrack{track: track, err: audioErr}
	}
	wg.Wait()
	return fetchedImportTrack{
		track:       track,
		path:        path,
		sha256:      sha,
		artworkData: artworkData,
		lyricsRaw:   lyricsRaw,
	}
}
