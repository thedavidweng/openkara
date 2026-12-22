package state

import "github.com/thedavidweng/openkara/internal/model"

// SourceBehindLyrics is the online source whose page the lyrics cover, or nil
// when they were opened from the library.
func (s *Store) SourceBehindLyrics() *model.StreamingSource {
	id := s.ActiveStreamingSourceID.Get()
	if id == "" || s.ActiveView.Get() != ViewLibrary {
		return nil
	}
	for _, source := range s.StreamingSources.Get() {
		if source.SourceID == id && source.Enabled {
			return &source
		}
	}
	return nil
}
