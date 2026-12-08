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

func stemCacheRelative(root *Root, path *string, required bool) (string, *string, error) {
	if path == nil || *path == "" {
		if required {
			return "", nil, errors.New("required stem path is missing")
		}
		return "", nil, nil
	}
	absolute, err := filepath.Abs(*path)
	if err != nil {
		return "", nil, err
	}
	info, err := os.Stat(absolute)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return "", nil, fmt.Errorf("stem file is missing or empty: %s", absolute)
	}
	relative, err := root.ToRelative(absolute)
	if err != nil {
		return "", nil, err
	}
	return relative, &relative, nil
}

func (s *Service) SaveSeparatedStems(ctx context.Context, record separator.StemCacheRecord) error {
	root, _, err := s.active()
	if err != nil {
		return err
	}
	vocals, _, err := stemCacheRelative(root, record.Paths.Vocals, true)
	if err != nil {
		return err
	}
	entry := cache.StemCacheEntry{SongHash: record.SongID, VocalsPath: vocals, SeparatedAt: time.Now().Unix(), ModelVariant: string(record.ModelVariant)}
	if record.Mode == model.StemModeFour {
		optional := []**string{&entry.DrumsPath, &entry.BassPath, &entry.OtherPath}
		for i, path := range []*string{record.Paths.Drums, record.Paths.Bass, record.Paths.Other} {
			_, portable, err := stemCacheRelative(root, path, true)
			if err != nil {
				return err
			}
			*optional[i] = portable
		}
	} else {
		accomp, _, err := stemCacheRelative(root, record.Paths.Accomp, true)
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
	return db.RecordRemotePublish(ctx, []string{songID}, false)
}
