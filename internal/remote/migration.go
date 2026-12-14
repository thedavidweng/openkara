package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
)

type legacyManifest struct {
	DatabasePath string `json:"database_path"`
}

// MigrateLegacyManifest performs the one-time bridge from generation manifests
// to the root snapshot. Old generation files are deliberately left untouched.
func MigrateLegacyManifest(ctx context.Context, store Store) error {
	if _, _, err := store.Stat(ctx, snapshotObject); err == nil {
		return nil
	} else if errors.Is(err, ErrChoiceNeeded) {
		return nil
	} else if err != ErrNotFound {
		return err
	}
	manifestReader, err := store.ReadRange(ctx, ".openkara-repository.json", 0, -1)
	if err == ErrNotFound {
		return nil
	}
	if err != nil {
		return err
	}
	manifestData, err := io.ReadAll(manifestReader)
	_ = manifestReader.Close()
	if err != nil {
		return err
	}
	var manifest legacyManifest
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		return err
	}
	if manifest.DatabasePath == "" {
		return nil
	}
	dbReader, err := store.ReadRange(ctx, manifest.DatabasePath, 0, -1)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(dbReader)
	_ = dbReader.Close()
	if err != nil {
		return err
	}
	_, err = store.Put(ctx, snapshotObject, bytes.NewReader(data), int64(len(data)), "")
	if err == ErrConflict {
		return nil
	}
	return err
}
