package library

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/separator"
)

type separatorStemStore struct{ service *Service }

func (s *Service) SeparatorStemStore() separator.StemStore { return separatorStemStore{service: s} }

func (s *Service) StemDirectory(ctx context.Context, songID string) (string, error) {
	root, _, err := s.active()
	if err != nil {
		return "", err
	}
	if songID == "" || strings.Contains(songID, "/") || strings.Contains(songID, "\\") || songID == "." || songID == ".." {
		return "", errors.New("invalid song id for stem cache")
	}
	return filepath.Join(root.Path(), "stems", songID), nil
}

func stemCacheRelative(root *Root, path *string, required bool) (string, error) {
	if path == nil || *path == "" {
		if required {
			return "", errors.New("required stem path is missing")
		}
		return "", nil
	}
	absolute, err := filepath.Abs(*path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(absolute)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return "", fmt.Errorf("stem file is missing or empty: %s", absolute)
	}
	relative, err := root.ToRelative(absolute)
	if err != nil {
		return "", err
	}
	return relative, nil
}

// stemCacheAbsolute resolves a stored stem path to a local file. Stems of a
// cloud library may live only on the remote, so there a missing file keeps
// its portable path.
func stemCacheAbsolute(root *Root, path *string, required, cloud bool) (string, error) {
	if path == nil || *path == "" {
		if required {
			return "", errors.New("required stem path is missing")
		}
		return "", nil
	}
	absolute := *path
	if !filepath.IsAbs(absolute) {
		absolute = root.Resolve(absolute)
	}
	info, err := os.Stat(absolute)
	if cloud && errors.Is(err, os.ErrNotExist) && !filepath.IsAbs(*path) {
		return filepath.ToSlash(*path), nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return "", fmt.Errorf("stem file is missing or empty: %s", absolute)
	}
	return absolute, nil
}

func cachedStemRecord(root *Root, entry cache.StemCacheEntry, cloud bool) (*separator.StemCacheRecord, error) {
	vocals, err := stemCacheAbsolute(root, &entry.VocalsPath, true, cloud)
	if err != nil {
		return nil, err
	}
	record := &separator.StemCacheRecord{SongID: entry.SongHash, Mode: model.StemModeTwo, ModelVariant: model.ModelVariant(entry.ModelVariant), Paths: model.StemPaths{Vocals: &vocals}}
	if record.ModelVariant == "" {
		record.ModelVariant = model.ModelVariantHtdemucs
	}
	fourStem := entry.DrumsPath != nil && *entry.DrumsPath != "" && entry.BassPath != nil && *entry.BassPath != "" && entry.OtherPath != nil && *entry.OtherPath != ""
	if fourStem {
		record.Mode = model.StemModeFour
		for i, path := range []*string{entry.DrumsPath, entry.BassPath, entry.OtherPath} {
			absolute, err := stemCacheAbsolute(root, path, true, cloud)
			if err != nil {
				return nil, err
			}
			switch i {
			case 0:
				record.Paths.Drums = &absolute
			case 1:
				record.Paths.Bass = &absolute
			case 2:
				record.Paths.Other = &absolute
			}
		}
		return record, nil
	}
	accomp, err := stemCacheAbsolute(root, &entry.AccompPath, true, cloud)
	if err != nil {
		return nil, err
	}
	record.Paths.Accomp = &accomp
	return record, nil
}

func (s *Service) SaveSeparatedStems(ctx context.Context, record separator.StemCacheRecord) error {
	root, _, err := s.active()
	if err != nil {
		return err
	}
	vocals, err := stemCacheRelative(root, record.Paths.Vocals, true)
	if err != nil {
		return err
	}
	entry := cache.StemCacheEntry{SongHash: record.SongID, VocalsPath: vocals, SeparatedAt: time.Now().Unix(), ModelVariant: string(record.ModelVariant)}
	if record.Mode == model.StemModeFour {
		optional := []**string{&entry.DrumsPath, &entry.BassPath, &entry.OtherPath}
		for i, path := range []*string{record.Paths.Drums, record.Paths.Bass, record.Paths.Other} {
			portable, err := stemCacheRelative(root, path, true)
			if err != nil {
				return err
			}
			*optional[i] = &portable
		}
	} else {
		accomp, err := stemCacheRelative(root, record.Paths.Accomp, true)
		if err != nil {
			return err
		}
		entry.AccompPath = accomp
	}
	return s.SaveStemsCache(ctx, entry)
}

func (s separatorStemStore) StemDirectory(ctx context.Context, songID string) (string, error) {
	return s.service.StemDirectory(ctx, songID)
}
func (s separatorStemStore) SaveStems(ctx context.Context, record separator.StemCacheRecord) error {
	return s.service.SaveSeparatedStems(ctx, record)
}
func (s separatorStemStore) DeleteStems(ctx context.Context, songID string) error {
	_, db, err := s.service.active()
	if err != nil {
		return err
	}
	if err := db.DeleteStems(ctx, songID); err != nil {
		return err
	}
	return db.RecordMutation(ctx)
}

func (s separatorStemStore) LoadStems(ctx context.Context, songID string) (*separator.StemCacheRecord, error) {
	root, db, err := s.service.active()
	if err != nil {
		return nil, err
	}
	entry, err := db.GetStems(ctx, songID)
	if err != nil || entry == nil {
		return nil, err
	}
	record, err := cachedStemRecord(root, *entry, s.service.activeIsCloud())
	if err != nil {
		return nil, nil
	}
	return record, nil
}
func (s separatorStemStore) ListStems(ctx context.Context) ([]separator.StemCacheRecord, error) {
	root, db, err := s.service.active()
	if err != nil {
		return nil, err
	}
	entries, err := db.ListStems(ctx)
	if err != nil {
		return nil, err
	}
	cloud := s.service.activeIsCloud()
	out := make([]separator.StemCacheRecord, 0, len(entries))
	for _, entry := range entries {
		if record, err := cachedStemRecord(root, entry, cloud); err == nil && record != nil {
			out = append(out, *record)
		}
	}
	return out, nil
}

func (s *Service) activeIsCloud() bool {
	cfg := s.cfg.Config()
	active := cfg.ActiveLibrary()
	return active != nil && active.Kind == model.LibraryKindRemote
}
