package separator

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
	"github.com/ulikunitz/xz"
)

const (
	StablePointerURL = "https://raw.githubusercontent.com/thedavidweng/openkara-models/main/catalog/channels/stable-v2.json"
	pointerSchemaV1  = "openkara.catalog/channel-v1"
	pointerSchemaV2  = "openkara.catalog/channel-v2"
	releaseSchemaV1  = "openkara.catalog/release-v1"
	releaseSchemaV2  = "openkara.catalog/release-v2"
	maxPointerBytes  = 64 * 1024
	maxManifestBytes = 8 * 1024 * 1024
	maxDownloadBytes = 4 << 30
	maxExpandedBytes = 2 << 30
	maxArchiveFiles  = 512
)

//go:embed catalogdata/stable-pointer.json
var embeddedPointerJSON []byte

//go:embed catalogdata/release-manifest.json
var embeddedManifestJSON []byte

type UnsupportedCatalogFormatError struct{ Schema string }

func (e *UnsupportedCatalogFormatError) Error() string {
	return fmt.Sprintf("unsupported catalog format %s; update OpenKara to continue", e.Schema)
}

type catalogSchema struct {
	SchemaVersion string `json:"schema_version"`
}

type StablePointer struct {
	SchemaVersion         string `json:"schema_version"`
	Channel               string `json:"channel"`
	Generation            uint64 `json:"generation"`
	ReleaseID             string `json:"release_id"`
	ReleaseManifestURL    string `json:"release_manifest_url"`
	ReleaseManifestSHA256 string `json:"release_manifest_sha256"`
	ReleaseManifestSize   uint64 `json:"release_manifest_size"`
}
type ReleaseManifest struct {
	SchemaVersion string `json:"schema_version"`
	Generation    uint64 `json:"generation"`
	ReleaseID     string `json:"release_id"`
	Artifacts     struct {
		Models   []CatalogModel   `json:"models"`
		Runtimes []CatalogRuntime `json:"runtimes"`
		Plugins  []CatalogPlugin  `json:"plugins"`
	} `json:"artifacts"`
}
type catalogArtifact struct {
	ArtifactID           string              `json:"artifact_id"`
	Filename             string              `json:"filename"`
	ByteSize             uint64              `json:"byte_size"`
	ArchiveDigest        string              `json:"archive_digest"`
	DownloadURL          string              `json:"download_url"`
	ExtractedFileDigests map[string]struct{} `json:"extracted_file_digests"`
}
type CatalogDeprecation struct {
	Deprecated            bool    `json:"deprecated"`
	ReplacementArtifactID *string `json:"replacement_artifact_id"`
	SunsetGeneration      *uint64 `json:"sunset_generation"`
}

type CatalogModelMetadata struct {
	Format               string   `json:"format"`
	TensorInterface      string   `json:"tensor_interface"`
	CompatibleRuntimeIDs []string `json:"compatible_runtime_ids"`
}

type CatalogRuntimeMetadata struct {
	Version            string   `json:"version"`
	ORTCAPILevel       string   `json:"ort_c_api_level"`
	ExecutionProviders []string `json:"execution_providers"`
	SupportedModelIDs  []string `json:"supported_model_artifact_ids"`
	CompanionFiles     []string `json:"companion_files"`
}

type CatalogModel struct {
	catalogArtifact
	Variant     string               `json:"variant"`
	Upstream    struct{ Tag string } `json:"upstream"`
	Model       CatalogModelMetadata `json:"model"`
	Deprecation CatalogDeprecation   `json:"deprecation"`
}
type CatalogRuntime struct {
	catalogArtifact
	TargetTriple string                 `json:"target_triple"`
	Runtime      CatalogRuntimeMetadata `json:"runtime"`
	Deprecation  CatalogDeprecation     `json:"deprecation"`
}
type CatalogPlugin struct {
	catalogArtifact
	TargetTriple string `json:"target_triple"`
	Provider     string `json:"provider"`
}

func (m *CatalogModel) IsDirectModel() bool { return strings.HasSuffix(m.Filename, ".onnx") }

type VerifiedCatalog struct {
	Generation uint64
	ReleaseID  string
	Manifest   ReleaseManifest
}

type HTTPClient interface {
	Do(*http.Request) (*http.Response, error)
}

func sha256HexBytes(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }
func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func validSHA256(s string) bool {
	_, err := hex.DecodeString(s)
	return len(s) == 64 && err == nil
}

func ParseStablePointer(b []byte) (*StablePointer, error) {
	var schema catalogSchema
	if err := json.Unmarshal(b, &schema); err != nil {
		return nil, err
	}
	if schema.SchemaVersion != pointerSchemaV1 && schema.SchemaVersion != pointerSchemaV2 {
		return nil, &UnsupportedCatalogFormatError{Schema: schema.SchemaVersion}
	}
	var p StablePointer
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, err
	}
	if p.Channel != "stable" || p.Generation == 0 || p.ReleaseID == "" || !validSHA256(p.ReleaseManifestSHA256) || p.ReleaseManifestSize == 0 || p.ReleaseManifestSize > maxManifestBytes || !strings.HasPrefix(p.ReleaseManifestURL, "https://") {
		return nil, errors.New("invalid stable catalog pointer")
	}
	return &p, nil
}
func VerifyAndParseManifest(b []byte, p *StablePointer) (*ReleaseManifest, error) {
	if uint64(len(b)) != p.ReleaseManifestSize || !strings.EqualFold(sha256HexBytes(b), p.ReleaseManifestSHA256) {
		return nil, errors.New("release manifest size or digest mismatch")
	}
	var m ReleaseManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	expectedSchema := releaseSchemaV2
	if p.SchemaVersion == pointerSchemaV1 {
		expectedSchema = releaseSchemaV1
	}
	if m.SchemaVersion != expectedSchema {
		return nil, &UnsupportedCatalogFormatError{Schema: m.SchemaVersion}
	}
	if m.Generation != p.Generation || m.ReleaseID != p.ReleaseID {
		return nil, errors.New("release manifest does not match stable pointer")
	}
	return &m, nil
}
func verifiedCatalog(m *ReleaseManifest) *VerifiedCatalog {
	return &VerifiedCatalog{Generation: m.Generation, ReleaseID: m.ReleaseID, Manifest: *m}
}

func EmbeddedCatalog() (*VerifiedCatalog, error) {
	p, err := ParseStablePointer(embeddedPointerJSON)
	if err != nil {
		return nil, err
	}
	m, err := VerifyAndParseManifest(embeddedManifestJSON, p)
	if err != nil {
		return nil, err
	}
	return verifiedCatalog(m), nil
}
func readLimited(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = errors.New("response exceeded size bound")
	}
	return b, err
}
func FetchStableCatalog(client HTTPClient) (*VerifiedCatalog, error) {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	embedded, err := EmbeddedCatalog()
	if err != nil {
		return nil, err
	}
	get := func(url string, limit int64) ([]byte, error) {
		req, _ := http.NewRequest(http.MethodGet, url, nil)
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			return nil, fmt.Errorf("catalog HTTP %s", resp.Status)
		}
		return readLimited(resp.Body, limit)
	}
	pb, err := get(StablePointerURL, maxPointerBytes)
	if err != nil {
		return nil, err
	}
	p, err := ParseStablePointer(pb)
	if err != nil {
		return nil, err
	}
	if p.Generation < embedded.Generation {
		return nil, fmt.Errorf("stable catalog generation %d is older than embedded generation %d", p.Generation, embedded.Generation)
	}
	mb, err := get(p.ReleaseManifestURL, maxManifestBytes)
	if err != nil {
		return nil, err
	}
	m, err := VerifyAndParseManifest(mb, p)
	if err != nil {
		return nil, err
	}
	return verifiedCatalog(m), nil
}

func CurrentTargetTriple() string {
	triples := map[string]string{
		"darwin/arm64": "aarch64-apple-darwin", "darwin/amd64": "x86_64-apple-darwin",
		"linux/amd64": "x86_64-unknown-linux-gnu", "linux/arm64": "aarch64-unknown-linux-gnu",
		"windows/amd64": "x86_64-pc-windows-msvc",
	}
	if triple := triples[runtime.GOOS+"/"+runtime.GOARCH]; triple != "" {
		return triple
	}
	return runtime.GOARCH + "-unknown-" + runtime.GOOS
}
func ResolveRuntime(m *ReleaseManifest, target string) (*CatalogRuntime, error) {
	matches := make([]*CatalogRuntime, 0, len(m.Artifacts.Runtimes))
	for i := range m.Artifacts.Runtimes {
		rt := &m.Artifacts.Runtimes[i]
		if rt.TargetTriple != target || rt.Deprecation.Deprecated {
			continue
		}
		supported := true
		for _, provider := range rt.Runtime.ExecutionProviders {
			if provider != "cpu" && provider != "coreml" && provider != "xnnpack" {
				supported = false
				break
			}
		}
		if supported {
			matches = append(matches, rt)
		}
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("catalog has no active runtime for target %s", target)
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	for _, rt := range matches {
		if len(rt.Runtime.ExecutionProviders) == 1 && rt.Runtime.ExecutionProviders[0] == "cpu" {
			return rt, nil
		}
	}
	return matches[0], nil
}
func ResolveModel(m *ReleaseManifest, variant model.ModelVariant) (*CatalogModel, error) {
	var selected *CatalogModel
	for i := range m.Artifacts.Models {
		mm := &m.Artifacts.Models[i]
		if mm.Variant != string(variant) || mm.Deprecation.Deprecated || mm.Model.TensorInterface != "spectral-core" {
			continue
		}
		if selected == nil || mm.ByteSize < selected.ByteSize {
			selected = mm
		}
	}
	if selected == nil {
		return nil, fmt.Errorf("catalog has no loadable spectral-core model for variant %s", variant)
	}
	return selected, nil
}
func ResolveWebGPUPlugin(m *ReleaseManifest, target string) *CatalogPlugin {
	for i := range m.Artifacts.Plugins {
		if p := &m.Artifacts.Plugins[i]; p.Provider == "webgpu" && p.TargetTriple == target {
			return p
		}
	}
	return nil
}

type progressWriter struct {
	stall    *time.Timer
	w        io.Writer
	total    *uint64
	progress func(uint64, *uint64)
	done     uint64
	last     time.Time
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	p.done += uint64(n)
	p.stall.Reset(downloadStallTimeout)
	if p.progress != nil && time.Since(p.last) >= 150*time.Millisecond {
		p.progress(p.done, p.total)
		p.last = time.Now()
	}
	return n, err
}

// downloadStallTimeout ends a download that stopped receiving data. A slow
// connection may take much longer for the whole file.
var downloadStallTimeout = time.Minute

var errDownloadStalled = errors.New("the download stopped receiving data")

func downloadVerified(ctx context.Context, client HTTPClient, url string, size uint64, digest, dir string, progress func(uint64, *uint64)) (string, error) {
	if size == 0 || size > maxDownloadBytes || !validSHA256(digest) || !strings.HasPrefix(url, "https://") {
		return "", fmt.Errorf("artifact declares invalid size, digest, or URL")
	}
	if client == nil {
		client = &http.Client{}
	}
	_ = os.MkdirAll(dir, 0o755)
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stall := time.AfterFunc(downloadStallTimeout, func() { cancel(errDownloadStalled) })
	defer stall.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", errors.Join(context.Cause(ctx), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("artifact download HTTP %s", resp.Status)
	}
	f, err := os.CreateTemp(dir, "download-*")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		_ = f.Close()
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	h := sha256.New()
	if progress != nil {
		progress(0, &size)
	}
	pw := &progressWriter{w: f, total: &size, progress: progress, last: time.Now(), stall: stall}
	got, copyErr := io.CopyBuffer(pw, io.TeeReader(io.LimitReader(resp.Body, int64(size)+1), h), make([]byte, 64*1024))
	if copyErr != nil {
		return "", errors.Join(context.Cause(ctx), copyErr)
	}
	if uint64(got) > size {
		return "", errors.New("artifact exceeded declared size")
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if uint64(got) != size {
		// A canceled transfer can also end like a short one.
		return "", errors.Join(context.Cause(ctx), fmt.Errorf("artifact truncated: got %d want %d", got, size))
	}
	if actual := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(actual, digest) {
		return "", fmt.Errorf("artifact digest mismatch: got %s want %s", actual, digest)
	}
	if progress != nil {
		progress(uint64(got), &size)
	}
	ok = true
	return tmp, nil
}

func safeArchivePath(raw string) (string, error) {
	raw = strings.ReplaceAll(raw, "\\", "/")
	if raw == "" || strings.HasPrefix(raw, "/") || strings.Contains(raw, ":") {
		return "", fmt.Errorf("archive member %q is not a safe relative path", raw)
	}
	for _, part := range strings.Split(raw, "/") {
		if part == ".." {
			return "", fmt.Errorf("archive member %q attempts traversal", raw)
		}
	}
	clean := path.Clean(raw)
	if clean == "." || clean == "" {
		return "", errors.New("archive member has empty path")
	}
	return clean, nil
}
func writeArchiveFile(dest, name string, r io.Reader, size int64) error {
	full := filepath.Join(dest, filepath.FromSlash(name))
	_ = os.MkdirAll(filepath.Dir(full), 0o755)
	f, err := os.OpenFile(full, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, copyErr := io.CopyN(f, r, size)
	closeErr := f.Close()
	if copyErr == nil {
		copyErr = closeErr
	}
	return copyErr
}
func extractArchive(archive, sourceName, dest string) error {
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	files, expanded := 0, uint64(0)
	add := func(name string, r io.Reader, size int64) error {
		if files >= maxArchiveFiles || size < 0 || uint64(size) > maxExpandedBytes-expanded {
			return errors.New("archive exceeds safety limits")
		}
		if err := writeArchiveFile(dest, name, r, size); err != nil {
			return err
		}
		expanded += uint64(size)
		files++
		return nil
	}
	if strings.HasSuffix(sourceName, ".zip") || strings.HasSuffix(sourceName, ".whl") {
		zr, err := zip.OpenReader(archive)
		if err != nil {
			return err
		}
		defer zr.Close()
		for _, zf := range zr.File {
			if zf.FileInfo().IsDir() || zf.FileInfo().Mode()&os.ModeSymlink != 0 {
				continue
			}
			name, err := safeArchivePath(zf.Name)
			if err != nil {
				return err
			}
			rc, err := zf.Open()
			if err != nil {
				return err
			}
			err = add(name, rc, int64(zf.UncompressedSize64))
			_ = rc.Close()
			if err != nil {
				return err
			}
		}
		return nil
	}
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	var r io.Reader = f
	if strings.HasSuffix(sourceName, ".tar.gz") || strings.HasSuffix(sourceName, ".tgz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		defer gz.Close()
		r = gz
	} else if strings.HasSuffix(sourceName, ".tar.xz") {
		xr, err := xz.NewReader(f)
		if err != nil {
			return err
		}
		r = xr
	} else {
		return fmt.Errorf("unsupported archive format for %s", sourceName)
	}
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		name, err := safeArchivePath(hdr.Name)
		if err != nil {
			return err
		}
		if err := add(name, tr, hdr.Size); err != nil {
			return err
		}
	}
	return nil
}
func ORTRuntimeFilename() string {
	if runtime.GOOS == "windows" {
		return "onnxruntime.dll"
	}
	if runtime.GOOS == "darwin" {
		return "libonnxruntime.dylib"
	}
	return "libonnxruntime.so"
}
func runtimeLibraryPath(files map[string]struct{}) string {
	versioned := ""
	for name := range files {
		base := path.Base(name)
		if base == ORTRuntimeFilename() || base == "onnxruntime.dll" {
			return name
		}
		if strings.HasPrefix(base, "libonnxruntime.") && strings.HasSuffix(base, ".dylib") || strings.HasPrefix(base, "libonnxruntime.so.") {
			versioned = name
		}
	}
	return versioned
}
func webgpuLibraryPath(files map[string]struct{}) string {
	want := "libonnxruntime_providers_webgpu.so"
	if runtime.GOOS == "darwin" {
		want = "libonnxruntime_providers_webgpu.dylib"
	} else if runtime.GOOS == "windows" {
		want = "onnxruntime_providers_webgpu.dll"
	}
	for name := range files {
		if path.Base(name) == want {
			return name
		}
	}
	return ""
}

type activeRuntime struct {
	ArtifactID    string `json:"artifact_id"`
	Version       string `json:"version"`
	Library       string `json:"library"`
	WebGPU        string `json:"webgpu,omitempty"`
	ArchiveSHA256 string `json:"archive_sha256"`
}

func runtimesRoot(appDataDir string) string { return filepath.Join(appDataDir, "runtimes") }
func runtimeDir(appDataDir, artifactID string) string {
	return filepath.Join(runtimesRoot(appDataDir), artifactID)
}
func activeRuntimePath(appDataDir string) string {
	return filepath.Join(runtimesRoot(appDataDir), "active.json")
}
func candidateRuntimePath(appDataDir string) string {
	return filepath.Join(runtimesRoot(appDataDir), "candidate.json")
}
func (a *activeRuntime) libraryPath(appDataDir string) string {
	return filepath.Join(runtimeDir(appDataDir, a.ArtifactID), filepath.FromSlash(a.Library))
}
func (a *activeRuntime) webgpuPath(appDataDir string) string {
	if a.WebGPU == "" {
		return ""
	}
	return filepath.Join(runtimeDir(appDataDir, a.ArtifactID), filepath.FromSlash(a.WebGPU))
}
func writeJSONAtomic(name string, v any) error {
	_ = os.MkdirAll(filepath.Dir(name), 0o755)
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := name + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, name)
}

func readRuntimeRecord(path, appDataDir string) *activeRuntime {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var a activeRuntime
	if json.Unmarshal(b, &a) != nil || a.ArtifactID == "" || a.Library == "" || !validSHA256(a.ArchiveSHA256) {
		return nil
	}
	if st, err := os.Stat(a.libraryPath(appDataDir)); err != nil || st.IsDir() {
		return nil
	}
	return &a
}

// matches reports whether a is the engine rt describes.
func (a *activeRuntime) matches(rt *CatalogRuntime) bool {
	return a != nil && a.ArtifactID == rt.ArtifactID && strings.EqualFold(a.ArchiveSHA256, rt.ArchiveDigest)
}

// upToDate also requires the WebGPU plugin, whose download can fail alone.
func (a *activeRuntime) upToDate(rt *CatalogRuntime, plugin *CatalogPlugin) bool {
	return a.matches(rt) && (a.WebGPU != "" || plugin == nil)
}
func readActiveRuntime(appDataDir string) *activeRuntime {
	return readRuntimeRecord(activeRuntimePath(appDataDir), appDataDir)
}
func readCandidateRuntime(appDataDir string) *activeRuntime {
	return readRuntimeRecord(candidateRuntimePath(appDataDir), appDataDir)
}
func activateRuntime(appDataDir string, a *activeRuntime, previous *activeRuntime) error {
	if err := writeJSONAtomic(activeRuntimePath(appDataDir), a); err != nil {
		return err
	}
	if previous != nil && previous.ArtifactID != a.ArtifactID {
		_ = os.RemoveAll(runtimeDir(appDataDir, previous.ArtifactID))
	}
	return nil
}

func activateCandidateRuntime(appDataDir string) (*activeRuntime, error) {
	candidate := readCandidateRuntime(appDataDir)
	if candidate == nil {
		return nil, errors.New("no runtime candidate is staged")
	}
	previous := readActiveRuntime(appDataDir)
	if err := activateRuntime(appDataDir, candidate, previous); err != nil {
		return nil, err
	}
	_ = os.Remove(candidateRuntimePath(appDataDir))
	return candidate, nil
}

func installArchivedArtifact(ctx context.Context, client HTTPClient, a catalogArtifact, dest string, progress func(uint64, *uint64)) error {
	archive, err := downloadVerified(ctx, client, a.DownloadURL, a.ByteSize, a.ArchiveDigest, filepath.Dir(dest), progress)
	if err != nil {
		return err
	}
	defer os.Remove(archive)
	_ = os.RemoveAll(dest)
	err = extractArchive(archive, a.Filename, dest)
	return err
}
func installWebGPU(ctx context.Context, client HTTPClient, dir string, plugin *CatalogPlugin, progress func(uint64, *uint64)) string {
	if plugin == nil {
		return ""
	}
	library := webgpuLibraryPath(plugin.ExtractedFileDigests)
	if library == "" {
		return ""
	}
	dest := filepath.Join(dir, "webgpu")
	if _, err := os.Stat(filepath.Join(dest, filepath.FromSlash(library))); err == nil {
		return filepath.ToSlash(filepath.Join("webgpu", filepath.FromSlash(library)))
	}
	if err := installArchivedArtifact(ctx, client, plugin.catalogArtifact, dest, progress); err != nil {
		log.Printf("openkara: WebGPU plugin install failed: %v", err)
		return ""
	}
	return filepath.ToSlash(filepath.Join("webgpu", filepath.FromSlash(library)))
}
func installRuntime(ctx context.Context, client HTTPClient, appDataDir string, rt *CatalogRuntime, plugin *CatalogPlugin, progress func(uint64, *uint64)) (*activeRuntime, error) {
	previous := readActiveRuntime(appDataDir)
	if active := previous; active.matches(rt) {
		if active.WebGPU == "" && plugin != nil {
			active.WebGPU = installWebGPU(ctx, client, runtimeDir(appDataDir, active.ArtifactID), plugin, progress)
			_ = writeJSONAtomic(activeRuntimePath(appDataDir), active)
		}
		return active, nil
	}
	if candidate := readCandidateRuntime(appDataDir); candidate.matches(rt) {
		return candidate, nil
	}
	library := runtimeLibraryPath(rt.ExtractedFileDigests)
	if library == "" {
		return nil, errors.New("runtime archive does not contain the ONNX Runtime library")
	}
	dest := runtimeDir(appDataDir, rt.ArtifactID)
	// The loaded library is only still on disk after a deletion on Windows,
	// which cannot replace it: reuse it.
	loaded := filepath.Join(dest, filepath.FromSlash(library))
	if _, err := os.Stat(loaded); err != nil || loaded != committedRuntimePath() {
		if err := installArchivedArtifact(ctx, client, rt.catalogArtifact, dest, progress); err != nil {
			return nil, err
		}
	}
	active := &activeRuntime{ArtifactID: rt.ArtifactID, Version: rt.Runtime.Version, Library: library, ArchiveSHA256: rt.ArchiveDigest}
	active.WebGPU = installWebGPU(ctx, client, dest, plugin, progress)
	return active, writeJSONAtomic(candidateRuntimePath(appDataDir), active)
}

// deleteRuntimeFiles removes the engine. Windows cannot delete a loaded
// library, so there only the records go and the next start removes the files.
func deleteRuntimeFiles(appDataDir string) error {
	if runtime.GOOS != "windows" || committedRuntimePath() == "" {
		return os.RemoveAll(runtimesRoot(appDataDir))
	}
	for _, name := range []string{activeRuntimePath(appDataDir), candidateRuntimePath(appDataDir)} {
		if err := os.Remove(name); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// removeInstallLeftovers deletes interrupted downloads and engine files no
// record refers to. Only call it at startup, before any install runs.
func removeInstallLeftovers(appDataDir string) {
	for _, dir := range []string{filepath.Dir(managedModelPath(appDataDir, model.ModelVariantHtdemucs)), runtimesRoot(appDataDir)} {
		names, _ := filepath.Glob(filepath.Join(dir, "download-*"))
		for _, name := range names {
			_ = os.Remove(name)
		}
	}
	_, activeErr := os.Stat(activeRuntimePath(appDataDir))
	_, candidateErr := os.Stat(candidateRuntimePath(appDataDir))
	if os.IsNotExist(activeErr) && os.IsNotExist(candidateErr) {
		_ = os.RemoveAll(runtimesRoot(appDataDir))
	}
}

type modelDownload struct {
	Variant                              model.ModelVariant
	ArtifactID, Tag, DownloadURL, SHA256 string
	Size                                 uint64
}

type modelMeta struct {
	ArtifactID string `json:"artifact_id"`
	SHA256     string `json:"sha256"`
	Size       uint64 `json:"size"`
	Generation uint64 `json:"generation"`
	Version    string `json:"version"`
}

func modelDownloadFromCatalog(c *VerifiedCatalog, variant model.ModelVariant) (*modelDownload, error) {
	mm, err := ResolveModel(&c.Manifest, variant)
	if err != nil {
		return nil, err
	}
	if mm.IsDirectModel() {
		return &modelDownload{Variant: variant, ArtifactID: mm.ArtifactID, Tag: mm.Upstream.Tag, DownloadURL: mm.DownloadURL, SHA256: mm.ArchiveDigest, Size: mm.ByteSize}, nil
	}
	return nil, fmt.Errorf("model %s is not a direct ONNX artifact", mm.ArtifactID)
}

func embeddedModelDownload(variant model.ModelVariant) (*modelDownload, error) {
	c, err := EmbeddedCatalog()
	if err != nil {
		return nil, err
	}
	return modelDownloadFromCatalog(c, variant)
}
func managedModelPath(appDataDir string, variant model.ModelVariant) string {
	return filepath.Join(appDataDir, "models", string(variant)+".onnx")
}
func modelMetaPath(modelPath string) string { return modelPath + ".meta.json" }
func readModelMeta(modelPath string) *modelMeta {
	b, err := os.ReadFile(modelMetaPath(modelPath))
	if err != nil {
		return nil
	}
	var meta modelMeta
	if json.Unmarshal(b, &meta) != nil || meta.ArtifactID == "" || !validSHA256(meta.SHA256) || meta.Size == 0 {
		return nil
	}
	return &meta
}

type verifiedFile struct {
	size    int64
	modTime time.Time
	sha256  string
}

// verifiedModels remembers digests by path. Models reach 800 MB, and their
// status is read whenever Settings opens and before every separation.
var verifiedModels sync.Map

func rememberModelDigest(path string, info os.FileInfo, digest string) {
	verifiedModels.Store(path, verifiedFile{info.Size(), info.ModTime(), digest})
}

func modelFileValid(modelPath string, meta *modelMeta) bool {
	info, err := os.Stat(modelPath)
	if err != nil || info.IsDir() || uint64(info.Size()) != meta.Size {
		return false
	}
	digest, err := fileDigest(modelPath)
	return err == nil && strings.EqualFold(digest, meta.SHA256)
}

// fileDigest is sha256File for large files that rarely change.
func fileDigest(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if known, ok := verifiedModels.Load(path); ok {
		if v := known.(verifiedFile); v.size == info.Size() && v.modTime.Equal(info.ModTime()) {
			return v.sha256, nil
		}
	}
	digest, err := sha256File(path)
	if err == nil {
		rememberModelDigest(path, info, digest)
	}
	return digest, err
}
func installModel(ctx context.Context, client HTTPClient, appDataDir string, d *modelDownload, generation uint64, progress func(uint64, *uint64)) error {
	dest := managedModelPath(appDataDir, d.Variant)
	if meta := readModelMeta(dest); meta != nil && meta.ArtifactID == d.ArtifactID && strings.EqualFold(meta.SHA256, d.SHA256) && modelFileValid(dest, meta) {
		return nil
	}
	archive, err := downloadVerified(ctx, client, d.DownloadURL, d.Size, d.SHA256, filepath.Dir(dest), progress)
	if err != nil {
		return err
	}
	_ = os.Remove(dest)
	if err = os.Rename(archive, dest); err != nil {
		_ = os.Remove(archive)
		return err
	}
	if info, err := os.Stat(dest); err == nil {
		rememberModelDigest(dest, info, d.SHA256) // the download was verified
	}
	return writeJSONAtomic(modelMetaPath(dest), &modelMeta{ArtifactID: d.ArtifactID, SHA256: d.SHA256, Size: d.Size, Generation: generation, Version: d.Tag})
}
