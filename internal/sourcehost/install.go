package sourcehost

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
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
	return subtle.ConstantTimeCompare(decoded, sum[:]) == 1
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

func packageInventory(directory string) (map[string]string, error) {
	records := map[string]string{}
	err := filepath.Walk(directory, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if path == directory {
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("package contains a symlink")
		}
		rel, err := filepath.Rel(directory, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if info.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() {
			return errors.New("package contains a non-regular file")
		}
		if rel == ".verified-files.json" {
			return nil
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		sum := sha256.New()
		_, copyErr := io.Copy(sum, file)
		closeErr := file.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		records[rel] = hex.EncodeToString(sum.Sum(nil))
		return nil
	})
	return records, err
}

func sealPackage(directory string) error {
	if info, err := os.Lstat(directory); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("invalid package directory")
	}
	if _, err := os.Lstat(filepath.Join(directory, ".verified-files.json")); err == nil {
		return errors.New("package is already sealed")
	}
	records, err := packageInventory(directory)
	if err != nil {
		return err
	}
	data, err := json.Marshal(records)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(directory, ".verified-files.json"), data, 0o644)
}

func verifyPackageSeal(directory string) error {
	if info, err := os.Lstat(directory); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("invalid package directory")
	}
	sealPath := filepath.Join(directory, ".verified-files.json")
	if info, err := os.Lstat(sealPath); err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("package seal is missing")
	}
	data, err := os.ReadFile(sealPath)
	if err != nil {
		return err
	}
	var expected map[string]string
	if err := json.Unmarshal(data, &expected); err != nil {
		return err
	}
	actual, err := packageInventory(directory)
	if err != nil {
		return err
	}
	if len(actual) != len(expected) {
		return errors.New("package files do not match their seal")
	}
	for name, digest := range expected {
		if actual[name] != digest {
			return errors.New("package files do not match their seal")
		}
	}
	return nil
}

func manifestEntryPath(packageDir, entry string) (string, error) {
	rel, err := safeRelative(entry)
	if err != nil || !strings.HasSuffix(rel, ".mjs") {
		return "", errors.New("invalid source entry")
	}
	for _, base := range []string{packageDir, filepath.Join(packageDir, "package")} {
		candidate := filepath.Join(base, rel)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate, nil
		}
	}
	return "", errors.New("source entry is missing")
}

func readManifest(packageDir string, allowLoopback bool) (model.SourceManifest, error) {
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
	if manifest.ManifestVersion != 1 || manifest.SourceID == "" || manifest.PackageID == "" || manifest.Entry == "" || !validSemver(manifest.Version) || !validSemver(manifest.MinimumHostVersion) {
		return manifest, errors.New("invalid source manifest")
	}
	if !protocolSupported(manifest.Protocol.Majors) || manifest.Protocol.MinimumMinor > protocolMinor || manifest.Runtime.Kind != runtimeKind || manifest.Runtime.Major != runtimeMajor {
		return manifest, errors.New("incompatible source runtime or protocol")
	}
	if !uniqueValues(manifest.ResourceOrigins) || !uniqueValues(manifest.MediaOrigins) || !uniqueValues(manifest.Capabilities) || !uniqueValues(manifest.OptionalCapabilities) {
		return manifest, errors.New("invalid source manifest declarations")
	}
	for _, origin := range append(append([]string(nil), manifest.ResourceOrigins...), manifest.MediaOrigins...) {
		if !validExactOrigin(origin, allowLoopback) {
			return manifest, errors.New("invalid source manifest origin")
		}
	}
	for _, capability := range append(append([]string(nil), manifest.Capabilities...), manifest.OptionalCapabilities...) {
		if !validCapability(capability) {
			return manifest, errors.New("invalid source manifest capability")
		}
	}
	if _, err := manifestEntryPath(packageDir, manifest.Entry); err != nil {
		return manifest, err
	}
	return manifest, nil
}

func (h *Host) validateCandidateDescribe(ctx context.Context, manifest model.SourceManifest, packageDir, ownerBinding string) error {
	candidate, err := newPluginRuntime(ctx, h, manifest.SourceID, packageDir, manifest, ownerBinding)
	if err != nil {
		return err
	}
	candidate.closeAndWait()
	return nil
}

func (h *Host) InstallSource(ctx context.Context, registryID, packageID, version string, pinnedVersion *string) error {
	return h.installPackage(ctx, registryID, packageID, version, pinnedVersion, false)
}

// installPackage installs a listed package. With onlyIdle it fails with
// errSourceInUse instead of stopping the source's running work.
func (h *Host) installPackage(ctx context.Context, registryID, packageID, version string, pinnedVersion *string, onlyIdle bool) (err error) {
	h.mu.RLock()
	_, pkg := h.findPackageLocked(registryID, packageID)
	h.mu.RUnlock()
	if pkg == nil {
		return fmt.Errorf("package not found: %s", packageID)
	}
	pkgCopy := cloneJSON(*pkg)
	installCtx, cancel := context.WithCancel(ctx)
	h.mu.Lock()
	if _, exists := h.installCancels[pkgCopy.SourceID]; exists {
		h.mu.Unlock()
		cancel()
		return fmt.Errorf("source install already running: %s", pkgCopy.SourceID)
	}
	h.installCancels[pkgCopy.SourceID] = cancel
	h.installingPackages[pkgCopy.SourceID] = installingPackage{RegistryID: registryID, Package: pkgCopy}
	h.mu.Unlock()
	defer func() {
		h.finishInstall(pkgCopy.SourceID)
		cancel()
	}()
	ctx = installCtx
	wanted := &version
	if version == "" {
		wanted = nil
	}
	selected := h.selectVersion(&pkgCopy, wanted)
	if selected == nil {
		return errors.New("no compatible package version")
	}
	defer func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if err == nil {
			delete(h.failedInstalls, pkgCopy.SourceID)
		} else if ctx.Err() == nil && !errors.Is(err, errSourceInUse) {
			h.failedInstalls[pkgCopy.SourceID] = selected.Version
		}
	}()
	var body []byte
	var lastErr error
	total := selected.Size
	for _, rawurl := range selected.URLs {
		h.setInstallProgress(pkgCopy.SourceID, "package", 0, &total)
		body, lastErr = h.fetchBytesProgress(ctx, rawurl, int64(selected.Size), func(completed uint64) {
			if completed > total {
				completed = total
			}
			h.setInstallProgress(pkgCopy.SourceID, "package", completed, &total)
		})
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
	packageDir := filepath.Join(h.dataRoot, "packages", hex.EncodeToString(sha[:]))
	owner := "registry:" + registryID + "/" + packageID
	usePackage := func(manifest model.SourceManifest) error {
		if manifest.PackageID != packageID || manifest.SourceID != pkgCopy.SourceID || manifest.Version != selected.Version {
			return errors.New("package manifest does not match registry")
		}
		if manifest.Protocol.MinimumMinor > protocolMinor || !h.allCapabilitiesSupported(manifest.Capabilities) {
			return errors.New("source requires capabilities or protocol minor unsupported by this host")
		}
		if !sameSet(manifest.ResourceOrigins, selected.ResourceOrigins) || !sameSet(manifest.MediaOrigins, selected.MediaOrigins) || !sameSet(manifest.Capabilities, selected.Capabilities) {
			return errors.New("package manifest declares different access than the registry")
		}
		if len(selected.OptionalCapabilities) > 0 && !sameSet(manifest.OptionalCapabilities, selected.OptionalCapabilities) {
			return errors.New("package manifest declares different optional capabilities than the registry")
		}
		h.setInstallProgress(pkgCopy.SourceID, "describe", 0, nil)
		if err := h.validateCandidateDescribe(ctx, manifest, packageDir, owner); err != nil {
			return err
		}
		return h.activateInstalledSource(registryID, pkgCopy, *selected, manifest, packageDir, pinnedVersion, onlyIdle)
	}
	if _, err := os.Stat(packageDir); err == nil {
		if manifest, err := readManifest(packageDir, h.loopback); err == nil && verifyPackageSeal(packageDir) == nil {
			return usePackage(manifest)
		}
		if err := os.RemoveAll(packageDir); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(packageDir, 0o755); err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(packageDir)
		}
	}()
	if err := extractTarGz(body, packageDir); err != nil {
		return err
	}
	if err := sealPackage(packageDir); err != nil {
		return err
	}
	manifest, err := readManifest(packageDir, h.loopback)
	if err != nil {
		return err
	}
	if err := usePackage(manifest); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (h *Host) activateInstalledSource(registryID string, pkg registryPackage, version registryVersion, manifest model.SourceManifest, packageDir string, pinnedVersion *string, onlyIdle bool) error {
	// Owner binding includes the registry id at the boundary; package id alone is publisher scoped.
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, reserved := h.builtins[pkg.SourceID]; reserved {
		return fmt.Errorf("source id %q is reserved for a built-in source", pkg.SourceID)
	}
	if onlyIdle && h.sourceInUseLocked(pkg.SourceID) {
		return errSourceInUse
	}
	existing, exists := h.state.Sources[pkg.SourceID]
	owner := "registry:" + registryID + "/" + pkg.PackageID
	replaceableRetired := exists && existing.Active == nil && existing.Staged == nil && existing.PackageID == "" && existing.Retired != nil
	if exists && existing.OwnerBinding != "" && existing.OwnerBinding != owner && !replaceableRetired {
		return errors.New("source id is already owned by another package")
	}
	if replaceableRetired && existing.OwnerBinding != owner {
		_ = h.credentials.Delete("openkara-streaming", pkg.SourceID)
	}
	enabled := false
	if exists {
		enabled = existing.Enabled
	}
	var retired *retiredInstall
	if exists && existing.Retired != nil && !existing.Retired.CredentialsRemoved {
		carried := *existing.Retired
		carried.NoticeDismissed = true
		if carried.PreviousOwnerBinding == nil && existing.OwnerBinding != "" && existing.OwnerBinding != owner {
			previous := existing.OwnerBinding
			carried.PreviousOwnerBinding = &previous
		}
		retired = &carried
	}
	h.state.Sources[pkg.SourceID] = storedSource{OwnerBinding: owner, Enabled: enabled, PinnedVersion: pinnedVersion, Active: &storedRelease{Manifest: manifest, ArchiveSHA256: filepath.Base(packageDir), PackageDir: packageDir}, RegistryID: registryID, PackageID: pkg.PackageID, Retired: retired}
	h.bumpSourceGenerationLocked(pkg.SourceID)
	if runtime := h.runtimes[pkg.SourceID]; runtime != nil {
		delete(h.runtimes, pkg.SourceID)
		runtime.abort()
	}
	return h.saveLocked()
}

// UpdateSource installs a listed version of an installed source. A version that
// adds origins or capabilities fails with consent_required unless consent is set.
func (h *Host) UpdateSource(ctx context.Context, sourceID, version string, consent bool) error {
	h.mu.RLock()
	stored, ok := h.state.Sources[sourceID]
	_, pkg := h.findPackageLocked(stored.RegistryID, stored.PackageID)
	h.mu.RUnlock()
	if !ok {
		return fmt.Errorf("source not installed: %s", sourceID)
	}
	if pkg == nil {
		return fmt.Errorf("package not found: %s", stored.PackageID)
	}
	if next := h.selectVersion(pkg, &version); next != nil && stored.Active != nil && !consent {
		if origins, capabilities := addedDeclarations(&stored.Active.Manifest, next); len(origins) > 0 || len(capabilities) > 0 {
			return newProtocolError("consent_required", "update adds access: "+strings.Join(append(origins, capabilities...), ", "))
		}
	}
	return h.InstallSource(ctx, stored.RegistryID, stored.PackageID, version, stored.PinnedVersion)
}

func (h *Host) RemoveSource(ctx context.Context, sourceID string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, builtin := h.builtins[sourceID]; builtin {
		return fmt.Errorf("built-in source cannot be removed: %s", sourceID)
	}
	if _, ok := h.state.Sources[sourceID]; !ok {
		return fmt.Errorf("source not installed: %s", sourceID)
	}
	delete(h.state.Sources, sourceID)
	h.bumpSourceGenerationLocked(sourceID)
	if runtime := h.runtimes[sourceID]; runtime != nil {
		delete(h.runtimes, sourceID)
		runtime.abort()
	}
	_ = h.credentials.Delete("openkara-streaming", sourceID)
	if h.accounts != nil {
		h.accounts.SourceRemoved(sourceID)
	}
	return h.saveLocked()
}

func (h *Host) CancelInstallSource(ctx context.Context, sourceID string) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	h.mu.Lock()
	cancel := h.installCancels[sourceID]
	h.mu.Unlock()
	if cancel == nil {
		return fmt.Errorf("source install not running: %s", sourceID)
	}
	cancel()
	return nil
}

func (h *Host) PinSource(ctx context.Context, sourceID string, version *string) (model.StreamingSource, error) {
	select {
	case <-ctx.Done():
		return model.StreamingSource{}, ctx.Err()
	default:
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	stored, ok := h.state.Sources[sourceID]
	if !ok {
		return model.StreamingSource{}, fmt.Errorf("source not installed: %s", sourceID)
	}
	if version != nil && (stored.Active == nil || stored.Active.Manifest.Version != *version) {
		return model.StreamingSource{}, errors.New("only the installed version can be pinned")
	}
	stored.PinnedVersion = version
	h.state.Sources[sourceID] = stored
	if err := h.saveLocked(); err != nil {
		return model.StreamingSource{}, err
	}
	return h.streamingSourceLocked(sourceID, stored), nil
}

func (h *Host) SetSourceEnabled(ctx context.Context, sourceID string, enabled bool) error {
	if builtin := h.builtinFor(sourceID); builtin != nil {
		return builtin.SetEnabled(ctx, enabled)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	stored, ok := h.state.Sources[sourceID]
	if !ok {
		return fmt.Errorf("source not installed: %s", sourceID)
	}
	if stored.Active == nil {
		return errors.New("source has no active package")
	}
	changed := stored.Enabled != enabled
	stored.Enabled = enabled
	h.state.Sources[sourceID] = stored
	if changed {
		h.bumpSourceGenerationLocked(sourceID)
	}
	if !enabled {
		if runtime := h.runtimes[sourceID]; runtime != nil {
			delete(h.runtimes, sourceID)
			runtime.abort()
		}
	}
	return h.saveLocked()
}

func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}
