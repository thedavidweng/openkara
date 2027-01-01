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
	"github.com/thedavidweng/openkara/internal/nativemedia"
)

type resolvedMedia struct {
	URL           string            `json:"url,omitempty"`
	Headers       map[string]string `json:"headers,omitempty"`
	ExpiresAt     *string           `json:"expires_at,omitempty"`
	ContentType   string            `json:"content_type,omitempty"`
	FileExtension string            `json:"file_extension,omitempty"`
	SizeBytes     *uint64           `json:"size_bytes,omitempty"`
	DurationMS    *uint64           `json:"duration_ms,omitempty"`
	BitRate       *uint32           `json:"bit_rate,omitempty"`

	// Native media backend resolution (mutually exclusive with URL).
	Backend   string  `json:"backend,omitempty"`
	Ref       string  `json:"ref,omitempty"`
	AccountID *string `json:"account_id,omitempty"`
	Container string  `json:"container,omitempty"`
	Codec     string  `json:"codec,omitempty"`
	Quality   string  `json:"quality,omitempty"`
}

func (m resolvedMedia) isNative() bool {
	return m.Backend != "" || m.Ref != ""
}

func (s *Service) validateResolvedMedia(sourceID string, media *resolvedMedia) error {
	if media == nil {
		return errors.New("source returned empty media resolution")
	}
	hasURL := media.URL != ""
	hasNative := media.isNative()
	if hasURL && hasNative {
		return errors.New("source returned both direct URL and native media backend")
	}
	if !hasURL && !hasNative {
		return errors.New("source returned media resolution without url or native backend")
	}
	if hasURL {
		return s.validateMediaRequest(sourceID, media.URL, media.Headers)
	}
	if !nativemedia.ValidBackendName(media.Backend) {
		return fmt.Errorf("source returned invalid native media backend %q", media.Backend)
	}
	if err := nativemedia.ValidateRef(media.Ref); err != nil {
		return err
	}
	if err := nativemedia.ValidateQuality(media.Quality); err != nil {
		return err
	}
	if err := nativemedia.ValidateCodec(media.Codec); err != nil {
		return err
	}
	if s.nativeMedia == nil || !s.nativeMedia.SourceAllowsNativeBackend(sourceID, media.Backend) {
		return fmt.Errorf("source %q is not permitted to use native media backend %q", sourceID, media.Backend)
	}
	return nil
}

func (m resolvedMedia) nativeDescriptor() *model.NativeMediaDescriptor {
	if !m.isNative() {
		return nil
	}
	return &model.NativeMediaDescriptor{
		Backend:       m.Backend,
		Ref:           m.Ref,
		AccountID:     m.AccountID,
		Container:     m.Container,
		Codec:         m.Codec,
		Quality:       m.Quality,
		ContentType:   m.ContentType,
		FileExtension: m.FileExtension,
		DurationMS:    m.DurationMS,
		SizeBytes:     m.SizeBytes,
	}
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

func (s *Service) qualityForPurpose(purpose string) string {
	if purpose == "preview" {
		return "high"
	}
	if s.config != nil {
		cfg := s.config.Config()
		return cfg.EffectiveStreamingAudioQuality()
	}
	return "high"
}

func (s *Service) resolveMediaPurpose(ctx context.Context, sourceID, remoteID, purpose string) (mediaResolution, error) {
	var resolution mediaResolution
	params := map[string]any{"track_id": remoteID, "purpose": purpose}
	if quality := s.qualityForPurpose(purpose); quality != "" {
		params["quality"] = quality
	}
	err := s.source.CallSource(ctx, sourceID, "media.resolve", params, &resolution)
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
			// Only a silent network counts as a stall, not slow storage.
			timer.Stop()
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

func (s *Service) downloadNativeMedia(ctx context.Context, job *importJob, track model.StreamingTrack, media resolvedMedia) (string, string, error) {
	if s.nativeMedia == nil {
		return "", "", errors.New("native media opener is not configured")
	}
	accountID := ""
	if media.AccountID != nil {
		accountID = *media.AccountID
	} else if track.AccountID != nil {
		accountID = *track.AccountID
	}
	obj, err := s.nativeMedia.OpenNativeMedia(ctx, nativemedia.OpenRequest{
		SourceID:  job.sourceID,
		Backend:   media.Backend,
		Ref:       media.Ref,
		AccountID: accountID,
		Purpose:   "import",
		Quality:   media.Quality,
	})
	if err != nil {
		return "", "", err
	}
	defer obj.Close()

	ext := media.FileExtension
	if ext == "" {
		ext = obj.Meta().FileExtension
	}
	if ext == "" {
		ext = "m4a"
	}
	file, err := os.CreateTemp("", "openkara-stream-*."+sanitizeDownloadExtension(ext))
	if err != nil {
		return "", "", err
	}
	path := file.Name()
	total := obj.Meta().SizeBytes
	if total <= 0 && media.SizeBytes != nil {
		total = int64(*media.SizeBytes)
	}
	hash, lastPercent := sha256.New(), -1
	written := int64(0)
	buf := make([]byte, 128*1024)
	var copyErr error
	for {
		n, readErr := obj.Read(buf)
		if n > 0 {
			if _, wErr := file.Write(buf[:n]); wErr != nil {
				copyErr = wErr
				break
			}
			_, _ = hash.Write(buf[:n])
			written += int64(n)
			if written > 1024<<20 {
				copyErr = fmt.Errorf("downloaded media exceeds %d MiB", 1024)
				break
			}
			if total > 0 {
				if percent := int(written * 100 / total); percent != lastPercent {
					lastPercent = percent
					p := uint8(min(100, percent))
					s.report(job, track, model.StreamingImportTrackState{Kind: "downloading", Percent: &p})
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			copyErr = readErr
			break
		}
	}
	if err := errors.Join(copyErr, file.Close()); err != nil {
		_ = os.Remove(path)
		return "", "", err
	}
	return path, hex.EncodeToString(hash.Sum(nil)), nil
}

func (s *Service) downloadMedia(ctx context.Context, job *importJob, track model.StreamingTrack, media resolvedMedia) (string, string, error) {
	if media.isNative() {
		return s.downloadNativeMedia(ctx, job, track, media)
	}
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
	if err := s.validateResolvedMedia(job.sourceID, resolution.Media); err != nil {
		var refusalErr *nativemedia.RefusalError
		if errors.As(err, &refusalErr) {
			refusal := refusalModel(track, string(refusalErr.Reason))
			return fetchedImportTrack{track: track, refusal: &refusal}
		}
		return fetchedImportTrack{track: track, err: err}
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
		var refusalErr *nativemedia.RefusalError
		if errors.As(audioErr, &refusalErr) {
			refusal := refusalModel(track, string(refusalErr.Reason))
			return fetchedImportTrack{track: track, refusal: &refusal}
		}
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
