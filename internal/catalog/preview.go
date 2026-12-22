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

func (s *Service) Track(ctx context.Context, sourceID, remoteTrackID string) (model.StreamingTrack, error) {
	tracks, err := s.importTracksDetails(ctx, sourceID, []string{remoteTrackID})
	if err != nil {
		return model.StreamingTrack{}, err
	}
	if len(tracks) == 0 {
		return model.StreamingTrack{}, errors.New("source did not return the requested track")
	}
	return tracks[0], nil
}

func (s *Service) Preview(ctx context.Context, sourceID, remoteTrackID string) (model.StreamingPreview, error) {
	if sourceID == "" || remoteTrackID == "" {
		return model.StreamingPreview{}, errors.New("source and remote track are required")
	}
	tracks, err := s.importTracksDetails(ctx, sourceID, []string{remoteTrackID})
	if err != nil {
		return model.StreamingPreview{}, err
	}
	if len(tracks) == 0 {
		return model.StreamingPreview{}, errors.New("source did not return the requested track")
	}
	track := tracks[0]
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
	var media *resolvedMedia
	var multitrack *model.ResolvedMultitrack
	if resolution.Kind == "multitrack" {
		if resolution.Container == nil {
			return model.StreamingPreview{}, errInvalidMultitrack
		}
		multitrack = &model.ResolvedMultitrack{Container: *resolution.Container, Stems: append([]model.PreviewStemSpec(nil), resolution.StemSpecs...)}
		if err := validateMultitrack(multitrack, func(rawURL string, headers map[string]string) error {
			return s.validateMediaRequest(sourceID, rawURL, headers)
		}); err != nil {
			return model.StreamingPreview{}, err
		}
	} else {
		if resolution.Kind != "media" || resolution.Media == nil || resolution.Media.URL == "" {
			return model.StreamingPreview{}, fmt.Errorf("source returned unsupported preview resolution %q", resolution.Kind)
		}
		if err := s.validateMediaRequest(sourceID, resolution.Media.URL, resolution.Media.Headers); err != nil {
			return model.StreamingPreview{}, err
		}
		media = resolution.Media
	}
	preview := model.StreamingPreview{SourceID: sourceID, RemoteTrackID: remoteTrackID, Title: track.Title, Artist: track.Artist, Headers: map[string]string{}, Multitrack: multitrack, Key: track.Key}
	if media != nil {
		preview.StreamURL = media.URL
		preview.ExpiresAtMs = previewExpiry(media.ExpiresAt)
	} else {
		preview.ExpiresAtMs = previewExpiry(multitrack.Container.ExpiresAt)
	}
	if track.Album != nil {
		preview.Album = *track.Album
	}
	if track.CoverURL != nil {
		preview.ArtworkURL = *track.CoverURL
	}
	if media != nil {
		for name, value := range media.Headers {
			preview.Headers[name] = value
		}
		if media.DurationMS != nil {
			preview.DurationMs = int64(*media.DurationMS)
		}
	}
	if preview.DurationMs == 0 && multitrack != nil && multitrack.Container.DurationMS != nil {
		preview.DurationMs = int64(*multitrack.Container.DurationMS)
	}
	if preview.DurationMs == 0 && track.DurationMS != nil {
		preview.DurationMs = int64(*track.DurationMS)
	}
	if songID, ok := s.lookupImportedSongID(ctx, sourceID, remoteTrackID); ok {
		preview.LibrarySongID = songID
	}
	return preview, nil
}
