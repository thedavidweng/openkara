package catalog

import (
	"context"
	"errors"
	"sort"
	"strings"
	"unicode"

	"github.com/thedavidweng/openkara/internal/model"
)

func normalized(text string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(text) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func matchScore(song model.Song, track model.StreamingTrack) int {
	score := 0
	title, artist := "", ""
	if song.Title != nil {
		title = *song.Title
	}
	if song.Artist != nil {
		artist = *song.Artist
	}
	nt, nc := normalized(title), normalized(track.Title)
	if nt != "" && nt == nc {
		score += 70
	} else if nt != "" && (strings.Contains(nc, nt) || strings.Contains(nt, nc)) {
		score += 35
	}
	na, ta := normalized(artist), normalized(track.Artist)
	if na != "" && na == ta {
		score += 30
	} else if na != "" && ta != "" && (strings.Contains(ta, na) || strings.Contains(na, ta)) {
		score += 15
	}
	if song.DurationMS > 0 && track.DurationMS != nil {
		diff := song.DurationMS - int64(*track.DurationMS)
		if diff < 0 {
			diff = -diff
		}
		if diff <= 1500 {
			score += 10
		} else if diff <= 5000 {
			score += 4
		}
	}
	return score
}

func (s *Service) findSong(ctx context.Context, songID string) (model.Song, error) {
	if s.library == nil {
		return model.Song{}, errors.New("library service is not configured")
	}
	songs, err := s.library.ListSongs(ctx)
	if err != nil {
		return model.Song{}, err
	}
	for _, song := range songs {
		if song.Hash == songID {
			return song, nil
		}
	}
	return model.Song{}, errors.New("song not found")
}

func (s *Service) ResolveMatch(ctx context.Context, songID string) (model.PlayableMatch, error) {
	song, err := s.findSong(ctx, songID)
	if err != nil {
		return model.PlayableMatch{}, err
	}
	result := model.PlayableMatch{Candidates: []model.StreamingTrack{}}
	s.mu.Lock()
	if remembered, ok := s.matches[songID]; ok {
		copy := remembered
		result.Remembered = &copy
	}
	s.mu.Unlock()
	if s.host == nil {
		return result, nil
	}
	sources, err := s.host.ListSources(ctx)
	if err != nil {
		return result, err
	}
	query := ""
	if song.Title != nil {
		query = *song.Title
	}
	if song.Artist != nil && *song.Artist != "" {
		query += " " + *song.Artist
	}
	for _, source := range sources {
		if !source.Enabled || source.State == model.SourceDisabled {
			continue
		}
		listing, err := s.Search(ctx, source.SourceID, query, nil)
		if err != nil {
			continue
		}
		for _, track := range listing.Tracks {
			if track.Refusal == nil && matchScore(song, track) >= 70 {
				result.Candidates = append(result.Candidates, track)
			}
		}
	}
	sort.SliceStable(result.Candidates, func(i, j int) bool {
		return matchScore(song, result.Candidates[i]) > matchScore(song, result.Candidates[j])
	})
	if len(result.Candidates) > 8 {
		result.Candidates = result.Candidates[:8]
	}
	return result, nil
}

func playableMatchKey(sourceID, remoteTrackID string) string {
	if sourceID == "" || sourceID == "library" {
		return remoteTrackID
	}
	return key(sourceID, remoteTrackID)
}

func (s *Service) RememberPlayableMatch(ctx context.Context, sourceID, remoteTrackID, matchSourceID, matchRemoteTrackID string) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	if remoteTrackID == "" || matchSourceID == "" || matchRemoteTrackID == "" {
		return errors.New("match subject and target are required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.matches[playableMatchKey(sourceID, remoteTrackID)] = model.PlayableMatchTarget{SourceID: matchSourceID, RemoteTrackID: matchRemoteTrackID}
	return s.saveJSONLocked("playable-matches.json", s.matches)
}

func (s *Service) RememberPlayableMatchForSong(ctx context.Context, songID, sourceID, remoteTrackID string) error {
	return s.RememberPlayableMatch(ctx, "library", songID, sourceID, remoteTrackID)
}
