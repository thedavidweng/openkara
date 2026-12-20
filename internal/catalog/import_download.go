package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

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

func (s *Service) downloadMedia(ctx context.Context, job *importJob, track model.StreamingTrack, media resolvedMedia) (string, string, error) {
	if media.URL == "" {
		return "", "", errors.New("source returned an empty media URL")
	}
	if err := s.validateMediaRequest(job.sourceID, media.URL, media.Headers); err != nil {
		return "", "", err
	}
	client, err := s.mediaClientFor(job.sourceID)
	if err != nil {
		return "", "", err
	}
	downloadCtx, cancel := context.WithTimeout(ctx, s.importDownloadTimeout())
	defer cancel()
	job.mu.Lock()
	if job.cancelled {
		job.mu.Unlock()
		return "", "", context.Canceled
	}
	job.cancelDownload = cancel
	job.mu.Unlock()
	defer func() {
		job.mu.Lock()
		job.cancelDownload = nil
		job.mu.Unlock()
	}()
	req, err := http.NewRequestWithContext(downloadCtx, http.MethodGet, media.URL, nil)
	if err != nil {
		return "", "", err
	}
	for name, value := range media.Headers {
		req.Header.Set(name, value)
	}
	res, err := client.Do(req)
	if err != nil {
		if job.isCancelled() {
			return "", "", context.Canceled
		}
		return "", "", err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", "", errors.New("media upstream returned " + res.Status)
	}
	ext := sanitizeDownloadExtension(media.FileExtension)
	file, err := os.CreateTemp("", "openkara-stream-*."+ext)
	if err != nil {
		return "", "", err
	}
	path := file.Name()
	keepFile := false
	defer func() {
		if !keepFile {
			_ = file.Close()
			_ = os.Remove(path)
		}
	}()
	hash, written, total, lastPercent := sha256.New(), int64(0), res.ContentLength, -1
	buf := make([]byte, 128*1024)
	for {
		n, readErr := res.Body.Read(buf)
		if n > 0 {
			if _, err := file.Write(buf[:n]); err != nil {
				return "", "", err
			}
			hash.Write(buf[:n])
			written += int64(n)
			if written > 1024<<20 {
				return "", "", errors.New("downloaded media exceeds 1 GiB")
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
			if job.isCancelled() {
				return "", "", context.Canceled
			}
			return "", "", readErr
		}
		if job.isCancelled() {
			return "", "", context.Canceled
		}
	}
	if err := file.Close(); err != nil {
		return "", "", err
	}
	keepFile = true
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
	result, err := s.library.ImportSongs(ctx, []string{path}, model.ImportSongsOptions{})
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

func (s *Service) processImportTrack(ctx context.Context, job *importJob, track model.StreamingTrack, overwrite *bool) (bool, error) {
	job.mu.Lock()
	cancelled := job.cancelled
	job.mu.Unlock()
	if cancelled {
		s.failTrack(job, track, model.StreamingImportFailureCancelled)
		return false, context.Canceled
	}
	if track.Refusal != nil {
		s.skipRefusal(job, track, track.Refusal)
		return true, nil
	}
	s.report(job, track, stateKind("downloading"))
	resolution, err := s.resolveMedia(ctx, job.sourceID, track.RemoteTrackID)
	if err != nil {
		return s.importFailure(job, track, err)
	}
	if resolution.Kind == "refusal" {
		reason := "unavailable"
		if resolution.Refusal != nil {
			reason = resolution.Refusal.Reason
		}
		refusal := refusalModel(track, reason)
		s.skipRefusal(job, track, &refusal)
		return true, nil
	}
	if resolution.Kind == "multitrack" {
		return s.importFailure(job, track, errors.New("multitrack media is available only for preview"))
	}
	if resolution.Kind != "media" || resolution.Media == nil {
		return s.importFailure(job, track, errors.New("source returned invalid media resolution"))
	}
	path, sha, err := s.downloadMedia(ctx, job, track, *resolution.Media)
	if err != nil {
		return s.importFailure(job, track, err)
	}
	return s.processDownloadedImport(ctx, job, track, path, sha, overwrite)
}
