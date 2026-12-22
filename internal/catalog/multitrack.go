package catalog

import (
	"errors"

	"github.com/thedavidweng/openkara/internal/model"
)

var errInvalidMultitrack = errors.New("source returned an invalid multitrack descriptor")

func validPreviewStemID(id string) bool {
	if id == "" || len(id) > 32 {
		return false
	}
	for _, c := range []byte(id) {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

func validPreviewStemExtension(ext string) bool {
	switch ext {
	case "ogg", "mp3", "m4a", "aac", "flac", "wav":
		return true
	default:
		return false
	}
}

func (s *Service) multitrackFrom(sourceID string, resolution mediaResolution) (*model.ResolvedMultitrack, error) {
	if resolution.Kind != "multitrack" || resolution.Container == nil {
		return nil, errInvalidMultitrack
	}
	multitrack := &model.ResolvedMultitrack{Container: *resolution.Container, Stems: append([]model.PreviewStemSpec(nil), resolution.StemSpecs...)}
	return multitrack, validateMultitrack(multitrack, func(rawURL string, headers map[string]string) error {
		return s.validateMediaRequest(sourceID, rawURL, headers)
	})
}

func validateMultitrack(resolved *model.ResolvedMultitrack, validateMedia func(rawURL string, headers map[string]string) error) error {
	if resolved == nil || resolved.Container.Format != "kit_mux_v1" || resolved.Container.URL == "" || len(resolved.Stems) < 1 || len(resolved.Stems) > 8 {
		return errInvalidMultitrack
	}
	if validateMedia != nil {
		if err := validateMedia(resolved.Container.URL, resolved.Container.Headers); err != nil {
			return err
		}
	}
	ids := map[string]bool{}
	entries := map[uint8]bool{}
	hasAccompaniment := false
	for _, stem := range resolved.Stems {
		if !validPreviewStemID(stem.ID) || ids[stem.ID] || stem.EntryID == 0 || entries[stem.EntryID] || !validPreviewStemExtension(stem.FileExtension) {
			return errInvalidMultitrack
		}
		switch stem.Role {
		case model.PreviewStemRoleAccompaniment:
			hasAccompaniment = true
		case model.PreviewStemRoleLeadVocal, model.PreviewStemRoleBackingVocal:
		default:
			return errInvalidMultitrack
		}
		ids[stem.ID] = true
		entries[stem.EntryID] = true
	}
	if !hasAccompaniment {
		return errInvalidMultitrack
	}
	return nil
}
