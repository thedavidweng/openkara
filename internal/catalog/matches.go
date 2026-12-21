package catalog

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

func sourceCapabilityAllows(ctx context.Context, caller any, source model.StreamingSource, capability string) bool {
	if !source.Enabled || source.Manifest == nil || !slices.Contains(source.Manifest.Capabilities, capability) {
		return false
	}
	operation := capability
	if capability == "import" {
		operation = "media.resolve"
	}
	if !slices.Contains(source.Manifest.RequiresAuthentication, operation) {
		return true
	}
	sessions, ok := caller.(sourceSessioner)
	if !ok {
		return false
	}
	session, err := sessions.Session(ctx, source.SourceID)
	return err == nil && session.SignedIn && !session.Expired
}

func lookupPlayableMatch(ctx context.Context, q sqlExecutor, sourceID, remoteTrackID string) (model.PlayableMatchTarget, bool, error) {
	var matchSource, matchRemote string
	err := q.QueryRowContext(ctx, `SELECT match_source,match_remote_track_id FROM playable_matches WHERE source=? AND remote_track_id=?`, sourceID, remoteTrackID).Scan(&matchSource, &matchRemote)
	if errors.Is(err, sql.ErrNoRows) {
		return model.PlayableMatchTarget{}, false, nil
	}
	if err != nil {
		return model.PlayableMatchTarget{}, false, err
	}
	return model.PlayableMatchTarget{SourceID: matchSource, RemoteTrackID: matchRemote}, true, nil
}

func (s *Service) FindPlayableMatches(ctx context.Context, sourceID, remoteTrackID string) (model.PlayableMatch, error) {
	if err := ctx.Err(); err != nil {
		return model.PlayableMatch{}, err
	}
	if s.host == nil {
		return model.PlayableMatch{}, errors.New("source host is not configured")
	}
	s.mu.Lock()
	original, ok := s.trackCache[key(sourceID, remoteTrackID)]
	s.mu.Unlock()
	if !ok {
		return model.PlayableMatch{}, errors.New("not_found: the track is no longer available; reload the source listing")
	}
	sources, err := s.host.ListSources(ctx)
	if err != nil {
		return model.PlayableMatch{}, err
	}
	db, _, err := s.openLibraryDatabase()
	if err != nil {
		return model.PlayableMatch{}, err
	}
	if remembered, ok, err := lookupPlayableMatch(ctx, db, sourceID, remoteTrackID); err != nil {
		return model.PlayableMatch{}, err
	} else if ok {
		for _, source := range sources {
			if source.SourceID == remembered.SourceID && sourceCapabilityAllows(ctx, s.host, source, "import") {
				return model.PlayableMatch{Remembered: &remembered, Candidates: []model.StreamingTrack{}}, nil
			}
		}
	}
	firstArtist, _, _ := strings.Cut(original.Artist, ", ")
	query := strings.TrimSpace(original.Title + " " + firstArtist)
	searchable := []model.StreamingSource{}
	for _, source := range sources {
		if source.SourceID != sourceID && sourceCapabilityAllows(ctx, s.host, source, "search") {
			searchable = append(searchable, source)
		}
	}
	type result struct {
		tracks []model.StreamingTrack
	}
	results := make(chan result, len(searchable))
	var wg sync.WaitGroup
	for _, source := range searchable {
		wg.Add(1)
		go func(sourceID string) {
			defer wg.Done()
			listing, err := s.Search(ctx, sourceID, query, nil)
			if err == nil {
				results <- result{tracks: listing.Tracks}
			}
		}(source.SourceID)
	}
	wg.Wait()
	close(results)
	candidates := []model.StreamingTrack{}
	for result := range results {
		candidates = append(candidates, result.tracks...)
	}
	return model.PlayableMatch{Candidates: rankPlayableCandidates(original, candidates)}, nil
}

func (s *Service) RememberPlayableMatch(ctx context.Context, sourceID, remoteTrackID, matchSourceID, matchRemoteTrackID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if remoteTrackID == "" || matchSourceID == "" || matchRemoteTrackID == "" {
		return errors.New("match subject and target are required")
	}
	if sourceID == matchSourceID {
		return errors.New("a playable match must come from another source")
	}
	target := model.PlayableMatchTarget{SourceID: matchSourceID, RemoteTrackID: matchRemoteTrackID}
	db, _, err := s.openLibraryDatabase()
	if err != nil {
		return err
	}
	return storePlayableMatch(ctx, db, sourceID, remoteTrackID, target)
}

func storePlayableMatch(ctx context.Context, q sqlExecutor, sourceID, remoteTrackID string, target model.PlayableMatchTarget) error {
	_, err := q.ExecContext(ctx, `INSERT OR REPLACE INTO playable_matches(source,remote_track_id,match_source,match_remote_track_id,matched_at_ms) VALUES(?,?,?,?,?)`, sourceID, remoteTrackID, target.SourceID, target.RemoteTrackID, time.Now().UnixMilli())
	return err
}
