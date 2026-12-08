package catalog

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

func previewExpiry(raw *string) int64 {
	if raw == nil || *raw == "" {
		return 0
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if at, err := time.Parse(layout, *raw); err == nil {
			return at.UnixMilli()
		}
	}
	return 0
}

func (s *Service) Preview(ctx context.Context, sourceID, remoteTrackID string) (model.StreamingPreview, error) {
	if sourceID == "" || remoteTrackID == "" {
		return model.StreamingPreview{}, errors.New("source and remote track are required")
	}
	track, ok := s.tracks.Get(sourceID, remoteTrackID)
	if !ok {
		tracks, err := s.importTracksDetails(ctx, sourceID, []string{remoteTrackID})
		if err != nil {
			return model.StreamingPreview{}, err
		}
		if len(tracks) == 0 {
			return model.StreamingPreview{}, errors.New("source did not return the requested track")
		}
		track = tracks[0]
	}
	resolution, err := s.resolveMediaPurpose(ctx, sourceID, remoteTrackID, "preview")
	if err != nil {
		return model.StreamingPreview{}, err
	}
	if resolution.Kind == "refusal" {
		message := "preview refused"
		if resolution.Refusal != nil && resolution.Refusal.Message != "" {
			message = resolution.Refusal.Message
		}
		return model.StreamingPreview{}, errors.New(message)
	}
	if resolution.Kind != "media" || resolution.Media == nil || resolution.Media.URL == "" {
		return model.StreamingPreview{}, fmt.Errorf("source returned unsupported preview resolution %q", resolution.Kind)
	}
	media := resolution.Media
	preview := model.StreamingPreview{
		SourceID: sourceID, RemoteTrackID: remoteTrackID,
		Title: track.Title, Artist: track.Artist, StreamURL: media.URL,
		Headers: map[string]string{}, ExpiresAtMs: previewExpiry(media.ExpiresAt),
	}
	if track.Album != nil {
		preview.Album = *track.Album
	}
	if track.CoverURL != nil {
		preview.ArtworkURL = *track.CoverURL
	}
	for name, value := range media.Headers {
		preview.Headers[name] = value
	}
	if media.DurationMS != nil {
		preview.DurationMs = int64(*media.DurationMS)
	} else if track.DurationMS != nil {
		preview.DurationMs = int64(*track.DurationMS)
	}
	s.mu.Lock()
	if identity, ok := s.identities[key(sourceID, remoteTrackID)]; ok {
		preview.LibrarySongID = identity.SongID
	}
	s.mu.Unlock()
	return preview, nil
}
