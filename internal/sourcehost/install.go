package sourcehost

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/thedavidweng/openkara/internal/model"
)

func verifyIntegrity(data []byte, integrity string) bool {
	if !strings.HasPrefix(integrity, "sha512-") {
		return false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(integrity, "sha512-"))
	if err != nil {
		return false
	}
	sum := sha512.Sum512(data)
	return subtleConstantEqual(decoded, sum[:])
}

func subtleConstantEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := range a {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}

func safeRelative(path string) (string, error) {
	if path == "" || strings.ContainsAny(path, "\\:\x00") || filepath.IsAbs(path) {
		return "", errors.New("unsafe archive path")
	}
	clean := filepath.Clean(filepath.FromSlash(path))
	if clean == "." || strings.HasPrefix(clean, "..") {
		return "", errors.New("unsafe archive path")
	}
	return clean, nil
}

func extractTarGz(data []byte, output string) error {
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer reader.Close()
	tarReader := tar.NewReader(reader)
	seen := map[string]bool{}
	var expanded uint64
	for {
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name, err := safeRelative(header.Name)
		if err != nil {
			return err
		}
		if seen[name] || len(seen) > 100000 {
			return errors.New("invalid package archive")
		}
		seen[name] = true
		if header.FileInfo().Mode()&os.ModeSymlink != 0 {
			return errors.New("invalid package archive")
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(filepath.Join(output, name), 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			expanded += uint64(header.Size)
			if expanded > 4<<30 {
				return errors.New("package archive expands too large")
			}
			path := filepath.Join(output, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(file, io.LimitReader(tarReader, header.Size+1))
			closeErr := file.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		default:
			return errors.New("unsupported file in package archive")
		}
	}
}

func readManifest(packageDir string) (model.SourceManifest, error) {
	var manifest model.SourceManifest
	data, err := os.ReadFile(filepath.Join(packageDir, "package", "manifest.json"))
	if err != nil {
		data, err = os.ReadFile(filepath.Join(packageDir, "manifest.json"))
	}
	if err != nil {
		return manifest, err
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return manifest, err
	}
	if manifest.ManifestVersion != 1 || manifest.SourceID == "" || manifest.PackageID == "" || manifest.Entry == "" || manifest.Version == "" {
		return manifest, errors.New("invalid source manifest")
	}
	major := false
	for _, candidate := range manifest.Protocol.Majors {
		if candidate == protocolMajor {
			major = true
		}
	}
	if !major || manifest.Runtime.Kind != runtimeKind || manifest.Runtime.Major != runtimeMajor {
		return manifest, errors.New("incompatible source runtime or protocol")
	}
	return manifest, nil
}

func (h *Host) InstallSource(ctx context.Context, registryID, packageID, version string, pinnedVersion *string) error {
	h.mu.RLock()
	_, pkg := h.findPackageLocked(registryID, packageID)
	if pkg == nil {
		h.mu.RUnlock()
		return fmt.Errorf("package not found: %s", packageID)
	}
	pkgCopy := cloneJSON(*pkg)
	h.mu.RUnlock()
	wanted := &version
	if version == "" {
		wanted = nil
	}
	selected := selectVersion(&pkgCopy, wanted)
	if selected == nil {
		return errors.New("no compatible package version")
	}
	var body []byte
	var lastErr error
	for _, rawurl := range selected.URLs {
		body, lastErr = h.fetchBytes(ctx, rawurl, maxPackageBytes)
		if lastErr == nil {
			break
		}
	}
	if lastErr != nil {
		return lastErr
	}
	if uint64(len(body)) != selected.Size || !verifyIntegrity(body, selected.Integrity) {
		return errors.New("package does not match registry integrity")
	}
	sha := sha256.Sum256(body)
	dirName := hex.EncodeToString(sha[:])
	packageDir := filepath.Join(h.dataRoot, "packages", dirName)
	if _, err := os.Stat(packageDir); err == nil {
		manifest, err := readManifest(packageDir)
		if err == nil {
			return h.activateInstalledSource(pkgCopy, *selected, manifest, packageDir, pinnedVersion)
		}
	}
	if err := os.RemoveAll(packageDir); err != nil {
		return err
	}
	if err := os.MkdirAll(packageDir, 0o755); err != nil {
		return err
	}
	if err := extractTarGz(body, packageDir); err != nil {
		_ = os.RemoveAll(packageDir)
		return err
	}
	manifest, err := readManifest(packageDir)
	if err != nil {
		_ = os.RemoveAll(packageDir)
		return err
	}
	if manifest.PackageID != packageID || manifest.SourceID != pkgCopy.SourceID || manifest.Version != selected.Version {
		_ = os.RemoveAll(packageDir)
		return errors.New("package manifest does not match registry")
	}
	return h.activateInstalledSource(pkgCopy, *selected, manifest, packageDir, pinnedVersion)
}

func (h *Host) activateInstalledSource(pkg registryPackage, version registryVersion, manifest model.SourceManifest, packageDir string, pinnedVersion *string) error {
	owner := "registry:" + pkg.PackageID
	// Owner binding includes the registry id at the boundary; package id alone is publisher scoped.
	h.mu.Lock()
	defer h.mu.Unlock()
	existing, exists := h.state.Sources[pkg.SourceID]
	if exists && existing.OwnerBinding != "" && existing.PackageID != pkg.PackageID {
		return errors.New("source id is already owned by another package")
	}
	registryID := ""
	for _, entry := range h.state.Registries {
		if entry.Document == nil {
			continue
		}
		for _, candidate := range entry.Document.Packages {
			if candidate.PackageID == pkg.PackageID {
				registryID = entry.RegistryID
			}
		}
	}
	if registryID == "" {
		return errors.New("registry entry not found")
	}
	owner = "registry:" + registryID + "/" + pkg.PackageID
	enabled := false
	if exists {
		enabled = existing.Enabled
	}
	h.state.Sources[pkg.SourceID] = storedSource{OwnerBinding: owner, Enabled: enabled, PinnedVersion: pinnedVersion, Active: &storedRelease{Manifest: manifest, ArchiveSHA256: filepath.Base(packageDir), PackageDir: packageDir}, RegistryID: registryID, PackageID: pkg.PackageID}
	if _, isRuntime := h.runtimes[pkg.SourceID]; isRuntime {
		delete(h.runtimes, pkg.SourceID)
	}
	return h.saveLocked()
}

func (h *Host) UpdateSource(ctx context.Context, sourceID string) error {
	h.mu.RLock()
	stored, ok := h.state.Sources[sourceID]
	h.mu.RUnlock()
	if !ok {
		return fmt.Errorf("source not installed: %s", sourceID)
	}
	return h.InstallSource(ctx, stored.RegistryID, stored.PackageID, "", stored.PinnedVersion)
}

func (h *Host) RemoveSource(ctx context.Context, sourceID string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.state.Sources[sourceID]; !ok {
		return fmt.Errorf("source not installed: %s", sourceID)
	}
	delete(h.state.Sources, sourceID)
	delete(h.runtimes, sourceID)
	_ = h.credentials.Delete("openkara-streaming", sourceID)
	return h.saveLocked()
}

func (h *Host) SetSourceEnabled(ctx context.Context, sourceID string, enabled bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	stored, ok := h.state.Sources[sourceID]
	if !ok {
		return fmt.Errorf("source not installed: %s", sourceID)
	}
	if stored.Active == nil {
		return errors.New("source has no active package")
	}
	stored.Enabled = enabled
	h.state.Sources[sourceID] = stored
	if !enabled {
		delete(h.runtimes, sourceID)
	}
	return h.saveLocked()
}
