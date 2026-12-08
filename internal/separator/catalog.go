package separator

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

const (
	StablePointerURL          = "https://raw.githubusercontent.com/thedavidweng/openkara-models/main/catalog/channels/stable-v2.json"
	PointerSchemaV1           = "openkara.catalog/channel-v1"
	PointerSchemaV2           = "openkara.catalog/channel-v2"
	ReleaseSchemaV1           = "openkara.catalog/release-v1"
	ReleaseSchemaV2           = "openkara.catalog/release-v2"
	InstalledIdentitySchemaV1 = "openkara.app/installed-artifact-v1"
	maxPointerBytes           = 64 * 1024
	maxManifestBytes          = 8 * 1024 * 1024
	loadableTensorInterface   = "spectral-core"
)

//go:embed catalogdata/stable-pointer.json
var embeddedPointerJSON []byte

//go:embed catalogdata/release-manifest.json
var embeddedManifestJSON []byte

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
	SchemaVersion string              `json:"schema_version"`
	Generation    uint64              `json:"generation"`
	ReleaseID     string              `json:"release_id"`
	Artifacts     CatalogArtifacts    `json:"artifacts"`
	Compatibility []CompatibilityEdge `json:"compatibility"`
}

type CatalogArtifacts struct {
	Models   []CatalogModel   `json:"models"`
	Runtimes []CatalogRuntime `json:"runtimes"`
	Plugins  []CatalogPlugin  `json:"plugins"`
}

type CatalogFileDigest struct {
	SHA256 string `json:"sha256"`
	Size   uint64 `json:"size"`
}

type CatalogDeprecation struct {
	Deprecated            bool    `json:"deprecated"`
	ReplacementArtifactID *string `json:"replacement_artifact_id"`
}

type CatalogModel struct {
	ArtifactID           string                       `json:"artifact_id"`
	Variant              string                       `json:"variant"`
	Profile              string                       `json:"profile"`
	Filename             string                       `json:"filename"`
	ByteSize             uint64                       `json:"byte_size"`
	ArchiveDigest        string                       `json:"archive_digest"`
	DownloadURL          string                       `json:"download_url"`
	ExtractedFileDigests map[string]CatalogFileDigest `json:"extracted_file_digests"`
	Deprecation          CatalogDeprecation           `json:"deprecation"`
	Upstream             CatalogUpstream              `json:"upstream"`
	Model                CatalogModelMetadata         `json:"model"`
}

type CatalogUpstream struct {
	Tag string `json:"tag"`
}

type CatalogModelMetadata struct {
	CacheKey             string   `json:"cache_key"`
	CompatibleRuntimeIDs []string `json:"compatible_runtime_ids"`
	Format               string   `json:"format"`
	Precision            string   `json:"precision"`
	TensorInterface      string   `json:"tensor_interface"`
	StemProfile          string   `json:"stem_profile"`
}

type CatalogRuntime struct {
	ArtifactID           string                       `json:"artifact_id"`
	TargetTriple         *string                      `json:"target_triple"`
	Filename             string                       `json:"filename"`
	ByteSize             uint64                       `json:"byte_size"`
	ArchiveDigest        string                       `json:"archive_digest"`
	DownloadURL          string                       `json:"download_url"`
	ExtractedFileDigests map[string]CatalogFileDigest `json:"extracted_file_digests"`
	Runtime              CatalogRuntimeMetadata       `json:"runtime"`
	Deprecation          CatalogDeprecation           `json:"deprecation"`
}

type CatalogRuntimeMetadata struct {
	Version                   string   `json:"version"`
	OrtCAPILevel              string   `json:"ort_c_api_level"`
	ExecutionProviders        []string `json:"execution_providers"`
	SupportedModelArtifactIDs []string `json:"supported_model_artifact_ids"`
	CompanionFiles            []string `json:"companion_files"`
}

type CatalogPlugin struct {
	ArtifactID           string                       `json:"artifact_id"`
	TargetTriple         string                       `json:"target_triple"`
	Provider             string                       `json:"provider"`
	Version              string                       `json:"version"`
	Filename             string                       `json:"filename"`
	ByteSize             uint64                       `json:"byte_size"`
	ArchiveDigest        string                       `json:"archive_digest"`
	DownloadURL          string                       `json:"download_url"`
	ExtractedFileDigests map[string]CatalogFileDigest `json:"extracted_file_digests"`
}

type CompatibilityEdge struct {
	ExecutionProvider string `json:"execution_provider"`
	ModelArtifactID   string `json:"model_artifact_id"`
	RuntimeArtifactID string `json:"runtime_artifact_id"`
	Status            string `json:"status"`
	TargetTriple      string `json:"target_triple"`
}

type VerifiedCatalog struct {
	Generation uint64
	ReleaseID  string
	Manifest   ReleaseManifest
}

type InstalledFileRecord struct {
	Path   string `json:"path"`
	Size   uint64 `json:"size"`
	SHA256 string `json:"sha256"`
}

type InstalledArtifactRecord struct {
	RecordSchema    string                `json:"record_schema"`
	CatalogSchema   string                `json:"catalog_schema"`
	Generation      uint64                `json:"generation"`
	ReleaseID       string                `json:"release_id"`
	ArtifactID      string                `json:"artifact_id"`
	Kind            string                `json:"kind"`
	Target          *string               `json:"target"`
	Variant         *string               `json:"variant"`
	Profile         *string               `json:"profile"`
	Format          *string               `json:"format"`
	Precision       *string               `json:"precision"`
	TensorInterface *string               `json:"tensor_interface"`
	UpstreamVersion string                `json:"upstream_version"`
	DownloadURL     string                `json:"download_url"`
	ArchiveSize     uint64                `json:"archive_size"`
	ArchiveSHA256   string                `json:"archive_sha256"`
	Files           []InstalledFileRecord `json:"files"`
	CompatibleIDs   []string              `json:"compatible_ids"`
	InstalledAtUnix uint64                `json:"installed_at_unix"`
}

func sha256HexBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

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

func validSHA256(v string) bool {
	if len(v) != 64 {
		return false
	}
	for _, c := range v {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func ParseStablePointer(b []byte) (*StablePointer, error) {
	var p StablePointer
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, err
	}
	if p.SchemaVersion != PointerSchemaV1 && p.SchemaVersion != PointerSchemaV2 {
		return nil, fmt.Errorf("unsupported catalog format %s", p.SchemaVersion)
	}
	if p.Channel != "stable" || p.Generation == 0 || p.ReleaseID == "" || !validSHA256(p.ReleaseManifestSHA256) || p.ReleaseManifestSize == 0 || p.ReleaseManifestSize > maxManifestBytes || !strings.HasPrefix(p.ReleaseManifestURL, "https://") {
		return nil, errors.New("invalid stable catalog pointer")
	}
	return &p, nil
}

func VerifyAndParseManifest(b []byte, p *StablePointer) (*ReleaseManifest, error) {
	if uint64(len(b)) != p.ReleaseManifestSize {
		return nil, fmt.Errorf("release manifest size mismatch: got %d want %d", len(b), p.ReleaseManifestSize)
	}
	if got := sha256HexBytes(b); got != strings.ToLower(p.ReleaseManifestSHA256) && got != p.ReleaseManifestSHA256 {
		return nil, fmt.Errorf("release manifest digest mismatch: got %s", got)
	}
	var m ReleaseManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	expected := ReleaseSchemaV1
	if p.SchemaVersion == PointerSchemaV2 {
		expected = ReleaseSchemaV2
	}
	if m.SchemaVersion != expected {
		return nil, fmt.Errorf("unsupported catalog format %s", m.SchemaVersion)
	}
	if m.Generation != p.Generation || m.ReleaseID != p.ReleaseID {
		return nil, errors.New("release manifest does not match stable pointer")
	}
	if err := validateManifest(&m); err != nil {
		return nil, err
	}
	return &m, nil
}

func validateManifest(m *ReleaseManifest) error {
	if len(m.Artifacts.Models) == 0 || len(m.Artifacts.Runtimes) == 0 || len(m.Compatibility) == 0 {
		return errors.New("release manifest is structurally incomplete")
	}
	ids := map[string]bool{}
	runtimes := map[string]bool{}
	for _, r := range m.Artifacts.Runtimes {
		if ids[r.ArtifactID] || r.ByteSize == 0 || !validSHA256(r.ArchiveDigest) || !strings.HasPrefix(r.DownloadURL, "https://") {
			return fmt.Errorf("invalid runtime artifact %s", r.ArtifactID)
		}
		ids[r.ArtifactID] = true
		runtimes[r.ArtifactID] = true
	}
	for _, pl := range m.Artifacts.Plugins {
		if ids[pl.ArtifactID] || pl.Provider != "webgpu" || pl.ByteSize == 0 || !validSHA256(pl.ArchiveDigest) || !strings.HasPrefix(pl.DownloadURL, "https://") {
			return fmt.Errorf("invalid plugin artifact %s", pl.ArtifactID)
		}
		ids[pl.ArtifactID] = true
	}
	for _, mm := range m.Artifacts.Models {
		if ids[mm.ArtifactID] || mm.ByteSize == 0 || !validSHA256(mm.ArchiveDigest) || !strings.HasPrefix(mm.DownloadURL, "https://") || strings.ContainsAny(mm.Filename, `/\\`) {
			return fmt.Errorf("invalid model artifact %s", mm.ArtifactID)
		}
		ids[mm.ArtifactID] = true
		if _, _, err := mm.PrimaryModelFile(); err != nil {
			return err
		}
		if mm.Model.Format != "onnx" {
			return fmt.Errorf("model %s format is not onnx", mm.ArtifactID)
		}
		for _, rid := range mm.Model.CompatibleRuntimeIDs {
			if !runtimes[rid] {
				return fmt.Errorf("model %s references unknown runtime %s", mm.ArtifactID, rid)
			}
		}
	}
	return nil
}

func (m *CatalogModel) PrimaryModelFile() (string, CatalogFileDigest, error) {
	var found []string
	for path := range m.ExtractedFileDigests {
		if strings.HasSuffix(path, ".onnx") {
			found = append(found, path)
		}
	}
	if len(found) != 1 {
		return "", CatalogFileDigest{}, fmt.Errorf("model %s declares %d onnx files", m.ArtifactID, len(found))
	}
	return found[0], m.ExtractedFileDigests[found[0]], nil
}
func (m *CatalogModel) IsArchived() bool {
	return strings.HasSuffix(m.Filename, ".tar.gz") || strings.HasSuffix(m.Filename, ".tgz") || strings.HasSuffix(m.Filename, ".zip")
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
	return &VerifiedCatalog{Generation: m.Generation, ReleaseID: m.ReleaseID, Manifest: *m}, nil
}

func CurrentTargetTriple() string {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "darwin/arm64":
		return "aarch64-apple-darwin"
	case "darwin/amd64":
		return "x86_64-apple-darwin"
	case "linux/amd64":
		return "x86_64-unknown-linux-gnu"
	case "linux/arm64":
		return "aarch64-unknown-linux-gnu"
	case "windows/amd64":
		return "x86_64-pc-windows-msvc"
	default:
		return runtime.GOARCH + "-unknown-" + runtime.GOOS
	}
}

func ResolveRuntime(m *ReleaseManifest, target string, preferred model.ExecutionProvider) (*CatalogRuntime, error) {
	var matches []int
	for i, r := range m.Artifacts.Runtimes {
		if r.TargetTriple != nil && *r.TargetTriple == target && !r.Deprecation.Deprecated {
			matches = append(matches, i)
		}
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("catalog has no active runtime for target %s", target)
	}
	for _, i := range matches {
		r := &m.Artifacts.Runtimes[i]
		if len(r.Runtime.ExecutionProviders) == 1 && r.Runtime.ExecutionProviders[0] == "cpu" {
			return r, nil
		}
	}
	return &m.Artifacts.Runtimes[matches[0]], nil
}

func ResolveModel(m *ReleaseManifest, variant model.ModelVariant) (*CatalogModel, error) {
	var best *CatalogModel
	for i := range m.Artifacts.Models {
		mm := &m.Artifacts.Models[i]
		if mm.Variant == string(variant) && !mm.Deprecation.Deprecated && mm.Model.TensorInterface == loadableTensorInterface && (best == nil || mm.ByteSize < best.ByteSize) {
			best = mm
		}
	}
	if best == nil {
		return nil, fmt.Errorf("catalog has no loadable spectral-core model for variant %s", variant)
	}
	return best, nil
}

func ResolveWebGPUPlugin(m *ReleaseManifest, target string) *CatalogPlugin {
	for i := range m.Artifacts.Plugins {
		p := &m.Artifacts.Plugins[i]
		if p.Provider == "webgpu" && p.TargetTriple == target {
			return p
		}
	}
	return nil
}

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	var buf bytes.Buffer
	if _, err := io.CopyN(&buf, r, limit+1); err != nil && err != io.EOF {
		return nil, err
	}
	if int64(buf.Len()) > limit {
		return nil, errors.New("response exceeded size bound")
	}
	return buf.Bytes(), nil
}

type HTTPClient interface {
	Do(*http.Request) (*http.Response, error)
}

func FetchStableCatalog(client HTTPClient) (*VerifiedCatalog, error) {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	embedded, err := EmbeddedCatalog()
	if err != nil {
		return nil, err
	}
	req, _ := http.NewRequest(http.MethodGet, StablePointerURL, nil)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("catalog pointer HTTP %s", resp.Status)
	}
	pb, err := readLimited(resp.Body, maxPointerBytes)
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
	req, _ = http.NewRequest(http.MethodGet, p.ReleaseManifestURL, nil)
	resp, err = client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("release manifest HTTP %s", resp.Status)
	}
	mb, err := readLimited(resp.Body, maxManifestBytes)
	if err != nil {
		return nil, err
	}
	manifest, err := VerifyAndParseManifest(mb, p)
	if err != nil {
		return nil, err
	}
	return &VerifiedCatalog{Generation: manifest.Generation, ReleaseID: manifest.ReleaseID, Manifest: *manifest}, nil
}

func InstalledIdentityPath(modelPath string) string { return modelPath + ".identity.json" }

func (r *InstalledArtifactRecord) structurallyValid() bool {
	if r.RecordSchema != InstalledIdentitySchemaV1 || !validSHA256(r.ArchiveSHA256) || r.ArchiveSize == 0 || r.Generation == 0 || r.ArtifactID == "" {
		return false
	}
	for _, f := range r.Files {
		if f.Path == "" || !validSHA256(f.SHA256) {
			return false
		}
	}
	return true
}

func ReadArtifactRecord(path string) *InstalledArtifactRecord {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var r InstalledArtifactRecord
	if json.Unmarshal(b, &r) != nil || !r.structurallyValid() {
		return nil
	}
	return &r
}
func ReadInstalledIdentity(modelPath string) *InstalledArtifactRecord {
	return ReadArtifactRecord(InstalledIdentityPath(modelPath))
}

func WriteArtifactRecord(path string, r *InstalledArtifactRecord) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
func WriteInstalledIdentity(modelPath string, r *InstalledArtifactRecord) error {
	return WriteArtifactRecord(InstalledIdentityPath(modelPath), r)
}
func DeleteInstalledIdentity(modelPath string) error {
	err := os.Remove(InstalledIdentityPath(modelPath))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func IdentityFromCatalogModel(mm *CatalogModel, c *VerifiedCatalog) *InstalledArtifactRecord {
	files := make([]InstalledFileRecord, 0, len(mm.ExtractedFileDigests))
	for p, d := range mm.ExtractedFileDigests {
		files = append(files, InstalledFileRecord{Path: p, Size: d.Size, SHA256: d.SHA256})
	}
	variant, profile := mm.Variant, mm.Profile
	format, precision, tensor := mm.Model.Format, mm.Model.Precision, mm.Model.TensorInterface
	return &InstalledArtifactRecord{RecordSchema: InstalledIdentitySchemaV1, CatalogSchema: mmSchema(c), Generation: c.Generation, ReleaseID: c.ReleaseID, ArtifactID: mm.ArtifactID, Kind: "model", Variant: &variant, Profile: &profile, Format: &format, Precision: &precision, TensorInterface: &tensor, UpstreamVersion: mm.Upstream.Tag, DownloadURL: mm.DownloadURL, ArchiveSize: mm.ByteSize, ArchiveSHA256: mm.ArchiveDigest, Files: files, CompatibleIDs: append([]string(nil), mm.Model.CompatibleRuntimeIDs...), InstalledAtUnix: uint64(time.Now().Unix())}
}
func mmSchema(c *VerifiedCatalog) string { return c.Manifest.SchemaVersion }

func RecordFromCatalogRuntime(rt *CatalogRuntime, c *VerifiedCatalog) *InstalledArtifactRecord {
	files := make([]InstalledFileRecord, 0, len(rt.ExtractedFileDigests))
	for p, d := range rt.ExtractedFileDigests {
		files = append(files, InstalledFileRecord{Path: p, Size: d.Size, SHA256: d.SHA256})
	}
	return &InstalledArtifactRecord{RecordSchema: InstalledIdentitySchemaV1, CatalogSchema: c.Manifest.SchemaVersion, Generation: c.Generation, ReleaseID: c.ReleaseID, ArtifactID: rt.ArtifactID, Kind: "runtime", Target: rt.TargetTriple, UpstreamVersion: rt.Runtime.Version, DownloadURL: rt.DownloadURL, ArchiveSize: rt.ByteSize, ArchiveSHA256: rt.ArchiveDigest, Files: files, CompatibleIDs: append([]string(nil), rt.Runtime.SupportedModelArtifactIDs...), InstalledAtUnix: uint64(time.Now().Unix())}
}

func CompareInstalledArtifact(installed *InstalledArtifactRecord, artifactID, digest string, catalog *VerifiedCatalog, fileExists bool) (model.ModelUpdateState, *InstalledArtifactRecord, error) {
	if installed == nil {
		if fileExists {
			return model.ModelUpdateInstalledWithoutIdentity, nil, nil
		}
		return model.ModelUpdateNotInstalled, nil, nil
	}
	if installed.Generation > catalog.Generation {
		return "", nil, fmt.Errorf("catalog generation %d is older than installed generation %d", catalog.Generation, installed.Generation)
	}
	if installed.ArtifactID == artifactID && strings.EqualFold(installed.ArchiveSHA256, digest) {
		return model.ModelUpdateUpToDate, installed, nil
	}
	return model.ModelUpdateAvailable, installed, nil
}
