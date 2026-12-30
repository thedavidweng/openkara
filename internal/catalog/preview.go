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
	if track, ok := s.offlineTrack(sourceID, remoteTrackID); ok {
		return track, nil
	}
	tracks, err := s.importTracksDetails(ctx, sourceID, []string{remoteTrackID})
	if err != nil {
		return model.StreamingTrack{}, err
	}
	if len(tracks) == 0 {
		return model.StreamingTrack{}, errors.New("source did not return the requested track")
	}
	// Cached metadata may predate an import or a removal.
	tracks[0].LibrarySongID = nil
	s.hydrateImportedSongIDs(ctx, sourceID, tracks[:1])
	return tracks[0], nil
}

// previewMedia finds what a song plays from: its download, or the source.
func (s *Service) previewMedia(ctx context.Context, sourceID, remoteTrackID string) (*resolvedMedia, *model.ResolvedMultitrack, error) {
	if multitrack, ok, err := s.offlineMedia(sourceID, remoteTrackID); ok {
		return nil, multitrack, err
	}
	resolution, err := s.resolveMediaPurpose(ctx, sourceID, remoteTrackID, "preview")
	if err != nil {
		return nil, nil, err
	}
	switch {
	case resolution.Kind == "refusal":
		return nil, nil, resolution.refused()
	case resolution.Kind == "multitrack":
		multitrack, err := s.multitrackFrom(sourceID, resolution)
		return nil, multitrack, err
	case resolution.Kind != "media" || resolution.Media == nil:
		return nil, nil, fmt.Errorf("source returned unsupported preview resolution %q", resolution.Kind)
	}
	return resolution.Media, nil, s.validateResolvedMedia(sourceID, resolution.Media)
}

func (s *Service) Preview(ctx context.Context, sourceID, remoteTrackID string) (model.StreamingPreview, error) {
	if sourceID == "" || remoteTrackID == "" {
		return model.StreamingPreview{}, errors.New("source and remote track are required")
	}
	track, err := s.Track(ctx, sourceID, remoteTrackID)
	if err != nil {
		return model.StreamingPreview{}, err
	}
	media, multitrack, err := s.previewMedia(ctx, sourceID, remoteTrackID)
	if err != nil {
		return model.StreamingPreview{}, err
	}
	accountID := ""
	if track.AccountID != nil {
		accountID = *track.AccountID
	}
	preview := model.StreamingPreview{
		SourceID:      sourceID,
		RemoteTrackID: remoteTrackID,
		AccountID:     accountID,
		Title:         track.Title,
		Artist:        track.Artist,
		Headers:       map[string]string{},
		Multitrack:    multitrack,
		Key:           track.Key,
		Extensions:    cloneExtensions(track.Extensions),
	}
	if media != nil {
		if media.isNative() {
			preview.Native = media.nativeDescriptor()
			if preview.Native.AccountID == nil && track.AccountID != nil {
				acc := *track.AccountID
				preview.Native.AccountID = &acc
			}
		} else {
			preview.StreamURL = media.URL
			preview.ExpiresAtMs = previewExpiry(media.ExpiresAt)
		}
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
