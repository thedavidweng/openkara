package remote

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/config"
	librarypkg "github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/model"
)

func (s *Service) RegisterSyncedFolder(ctx context.Context, rootPath, display string) (model.LibraryRegistrySnapshot, error) {
	rootPath = filepath.Clean(rootPath)
	id := config.LibraryIDForPath("synced:" + rootPath)
	if _, err := os.Stat(rootPath); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	if _, err := librarypkg.OpenRoot(rootPath); err != nil {
		if _, createErr := librarypkg.CreateRoot(rootPath); createErr != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
	}
	dbPath := filepath.Join(s.liveRoot(id), cache.LibraryDatabaseFilename)
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	lib := model.RegisteredLibrary{Kind: model.LibraryKindSyncedFolder, ID: id, DisplayName: firstNonempty(display, filepath.Base(rootPath)), RootPath: rootPath, CachedDBPath: &dbPath}
	if err := s.cfg.Update(func(c *config.AppConfig) {
		for i := range c.Libraries {
			if c.Libraries[i].ID == id {
				c.Libraries[i] = lib
				c.ActiveLibraryID = &c.Libraries[i].ID
				return
			}
		}
		c.Libraries = append(c.Libraries, lib)
		c.ActiveLibraryID = &c.Libraries[len(c.Libraries)-1].ID
	}); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	rt, err := s.runtimeFor(ctx, lib)
	if err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	if rev, _, err := rt.store.Stat(ctx, snapshotObject); err == nil {
		if err := s.adoptRemote(ctx, rt, rev); err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
	} else if err == ErrNotFound {
		db, err := cache.Open(dbPath)
		if err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
		_ = db.Close()
		s.markRuntimeDirty(rt)
		_ = s.publishRuntime(ctx, rt, false)
	}
	return model.LibraryRegistrySnapshot{ActiveLibraryID: &id, Libraries: s.cfg.Config().Libraries}, nil
}

func ICloudDriveRoot() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	root := filepath.Join(home, "Library", "Mobile Documents", "com~apple~CloudDocs")
	if st, err := os.Stat(root); err == nil && st.IsDir() {
		return root
	}
	return ""
}
func ICloudDriveLibraryRoot() string {
	root := ICloudDriveRoot()
	if root == "" {
		return ""
	}
	return filepath.Join(root, "OpenKara", "Library")
}
func ICloudDriveSourcesRoot() string {
	root := ICloudDriveRoot()
	if root == "" {
		return ""
	}
	return filepath.Join(root, "OpenKara", "Sources")
}
func ICloudDriveLibraryExists() bool {
	root := ICloudDriveLibraryRoot()
	if root == "" {
		return false
	}
	if _, err := os.Stat(filepath.Join(root, snapshotObject)); err == nil {
		return true
	}
	_, err := librarypkg.OpenRoot(root)
	return err == nil
}

func (s *Service) EnableICloudDrive(ctx context.Context, moveActive bool) (model.LibraryRegistrySnapshot, error) {
	libraryRoot := ICloudDriveLibraryRoot()
	if libraryRoot == "" {
		return model.LibraryRegistrySnapshot{}, errors.New("iCloud Drive is not available")
	}
	exists := ICloudDriveLibraryExists()
	if !exists && moveActive {
		if err := s.copyActiveLibraryToICloud(libraryRoot); err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
	} else if !exists {
		if _, err := librarypkg.CreateRoot(libraryRoot); err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
	}
	return s.RegisterSyncedFolder(ctx, libraryRoot, "iCloud Drive")
}

func (s *Service) copyActiveLibraryToICloud(dst string) error {
	cfgValue := s.cfg.Config()
	active := cfgValue.ActiveLibrary()
	if active == nil || active.Kind != model.LibraryKindLocal || active.RootPath == "" {
		return errors.New("no active local library to move")
	}
	src := active.RootPath
	if _, err := librarypkg.OpenRoot(src); err != nil {
		return err
	}
	if _, err := librarypkg.CreateRoot(dst); err != nil {
		return err
	}
	for _, dir := range []string{"media", "media-g", "stems", "artwork"} {
		if err := copyDirectoryTree(filepath.Join(src, dir), filepath.Join(dst, dir)); err != nil {
			return err
		}
	}
	snapshot, err := vacuumSnapshot(filepath.Join(src, cache.LibraryDatabaseFilename))
	if err != nil {
		return err
	}
	defer os.Remove(snapshot)
	data, err := os.ReadFile(snapshot)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dst, snapshotObject), data, 0o600)
}

func copyDirectoryTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.MkdirAll(to, 0o755)
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		out, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err == nil {
			_, err = io.Copy(out, in)
		}
		if out == nil {
			_ = in.Close()
			return err
		}
		return errors.Join(err, in.Close(), out.Close())
	})
}
