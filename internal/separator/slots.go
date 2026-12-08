package separator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	RuntimeSlotsSchemaV1  = "openkara.app/runtime-slots-v1"
	RuntimeRecordFilename = "record.json"
	maxActivationAttempts = 2
)

func ORTRuntimeFilename() string {
	if runtime.GOOS == "windows" {
		return "onnxruntime.dll"
	}
	if runtime.GOOS == "darwin" {
		return "libonnxruntime.dylib"
	}
	return "libonnxruntime.so"
}
func RuntimesRoot(appDataDir string) string { return filepath.Join(appDataDir, "runtimes") }
func RuntimeArtifactDir(appDataDir, installKey string) string {
	return filepath.Join(RuntimesRoot(appDataDir), installKey)
}
func slotsPath(appDataDir string) string {
	return filepath.Join(RuntimesRoot(appDataDir), "slots.json")
}
func LegacyRuntimePath(appDataDir string) string {
	preferred := filepath.Join(appDataDir, "onnxruntime", ORTRuntimeFilename())
	if _, err := os.Stat(preferred); err == nil {
		return preferred
	}
	previous := filepath.Join(appDataDir, "runtime", ORTRuntimeFilename())
	if _, err := os.Stat(previous); err == nil {
		return previous
	}
	return preferred
}

type ActivationFailure struct {
	ArtifactID string `json:"artifact_id"`
	Error      string `json:"error"`
	AtUnix     uint64 `json:"at_unix"`
}
type RuntimeSlots struct {
	Schema             string             `json:"schema"`
	Active             *string            `json:"active"`
	Candidate          *string            `json:"candidate"`
	Previous           *string            `json:"previous"`
	ActivationPending  bool               `json:"activation_pending"`
	ActivationAttempts uint32             `json:"activation_attempts"`
	LastFailure        *ActivationFailure `json:"last_failure"`
}

func defaultSlots() RuntimeSlots { return RuntimeSlots{Schema: RuntimeSlotsSchemaV1} }
func ReadSlots(appDataDir string) RuntimeSlots {
	b, e := os.ReadFile(slotsPath(appDataDir))
	if e != nil {
		return defaultSlots()
	}
	var s RuntimeSlots
	if json.Unmarshal(b, &s) != nil || s.Schema != RuntimeSlotsSchemaV1 {
		return defaultSlots()
	}
	return s
}
func WriteSlots(appDataDir string, s *RuntimeSlots) error {
	if er := os.MkdirAll(RuntimesRoot(appDataDir), 0o755); er != nil {
		return er
	}
	b, er := json.MarshalIndent(s, "", "  ")
	if er != nil {
		return er
	}
	tmp := slotsPath(appDataDir) + ".tmp"
	if er = os.WriteFile(tmp, b, 0o644); er != nil {
		return er
	}
	return os.Rename(tmp, slotsPath(appDataDir))
}

func RuntimeInstallKey(artifactID, digest string) string {
	n := min(12, len(digest))
	return artifactID + "+" + digest[:n]
}
func ArtifactIDOfInstallKey(key string) string {
	if i := strings.LastIndexByte(key, '+'); i > 0 && len(key)-i-1 == 12 {
		return key[:i]
	}
	return key
}
func installKeyMatchesRecord(key string, r *InstalledArtifactRecord) bool {
	return key == r.ArtifactID || key == RuntimeInstallKey(r.ArtifactID, r.ArchiveSHA256)
}

type InstalledRuntime struct {
	Record      *InstalledArtifactRecord
	Dir         string
	LibraryPath string
}

func (r *InstalledRuntime) InstallKey() string { return filepath.Base(r.Dir) }

func runtimeLibraryPath(paths []string) string {
	versioned := ""
	for _, p := range paths {
		parts := strings.Split(filepath.ToSlash(p), "/")
		filename := parts[len(parts)-1]
		valid := len(parts) == 1 || (len(parts) == 2 && parts[0] == "lib") || (len(parts) == 3 && parts[1] == "lib")
		if !valid {
			continue
		}
		if filename == ORTRuntimeFilename() {
			return p
		}
		if runtime.GOOS == "linux" && strings.HasPrefix(filename, "libonnxruntime.so.") {
			versioned = p
		}
		if runtime.GOOS == "darwin" && strings.HasPrefix(filename, "libonnxruntime.") && strings.HasSuffix(filename, ".dylib") {
			versioned = p
		}
	}
	return versioned
}
func InstalledRuntimeForKey(appDataDir, key string) *InstalledRuntime {
	dir := RuntimeArtifactDir(appDataDir, key)
	rec := ReadArtifactRecord(filepath.Join(dir, RuntimeRecordFilename))
	if rec == nil || rec.Kind != "runtime" || !installKeyMatchesRecord(key, rec) {
		return nil
	}
	paths := make([]string, 0, len(rec.Files))
	for _, f := range rec.Files {
		paths = append(paths, f.Path)
	}
	lib := runtimeLibraryPath(paths)
	if lib == "" {
		return nil
	}
	full := filepath.Join(dir, filepath.FromSlash(lib))
	st, er := os.Stat(full)
	if er != nil || st.IsDir() {
		return nil
	}
	return &InstalledRuntime{Record: rec, Dir: dir, LibraryPath: full}
}
func FindInstalledRuntime(appDataDir, artifactID, digest string) *InstalledRuntime {
	if r := InstalledRuntimeForKey(appDataDir, artifactID); r != nil && strings.EqualFold(r.Record.ArchiveSHA256, digest) {
		return r
	}
	return InstalledRuntimeForKey(appDataDir, RuntimeInstallKey(artifactID, digest))
}
func VerifyRuntimeFiles(r *InstalledRuntime) bool {
	for _, f := range r.Record.Files {
		p := filepath.Join(r.Dir, filepath.FromSlash(f.Path))
		st, er := os.Stat(p)
		if er != nil || uint64(st.Size()) != f.Size {
			return false
		}
		sum, er := sha256File(p)
		if er != nil || !strings.EqualFold(sum, f.SHA256) {
			return false
		}
	}
	return true
}

type RuntimeInventory struct {
	Active, Candidate *InstalledRuntime
	LegacyPath        string
	LastFailure       *ActivationFailure
}

func RuntimeInventoryFor(appDataDir string) RuntimeInventory {
	s := ReadSlots(appDataDir)
	inv := RuntimeInventory{LastFailure: s.LastFailure}
	if s.Active != nil {
		inv.Active = InstalledRuntimeForKey(appDataDir, *s.Active)
	}
	if s.Candidate != nil {
		inv.Candidate = InstalledRuntimeForKey(appDataDir, *s.Candidate)
	}
	if st, er := os.Stat(LegacyRuntimePath(appDataDir)); er == nil && !st.IsDir() {
		inv.LegacyPath = LegacyRuntimePath(appDataDir)
	}
	return inv
}

func unixNow() uint64 { return uint64(time.Now().Unix()) }
func ActivateFirstInstall(appDataDir, key string) error {
	s := ReadSlots(appDataDir)
	s.Previous = s.Active
	s.Active = &key
	s.Candidate = nil
	s.ActivationPending = false
	s.ActivationAttempts = 0
	s.LastFailure = nil
	er := WriteSlots(appDataDir, &s)
	pruneUnreferenced(appDataDir, &s)
	return er
}
func StageCandidate(appDataDir, key string) error {
	s := ReadSlots(appDataDir)
	s.Candidate = &key
	return WriteSlots(appDataDir, &s)
}
func FinishActivationSuccess(appDataDir string) error {
	s := ReadSlots(appDataDir)
	s.ActivationPending = false
	s.ActivationAttempts = 0
	s.LastFailure = nil
	er := WriteSlots(appDataDir, &s)
	pruneUnreferenced(appDataDir, &s)
	_ = os.RemoveAll(filepath.Join(appDataDir, "runtime"))
	return er
}
func RollbackFailedActivation(appDataDir, failedID, message string) (*InstalledRuntime, error) {
	s := ReadSlots(appDataDir)
	s.Active = s.Previous
	s.Previous = nil
	s.ActivationPending = false
	s.ActivationAttempts = 0
	s.LastFailure = &ActivationFailure{ArtifactID: failedID, Error: message, AtUnix: unixNow()}
	if er := WriteSlots(appDataDir, &s); er != nil {
		return nil, er
	}
	_ = os.RemoveAll(RuntimeArtifactDir(appDataDir, failedID))
	if s.Active == nil {
		return nil, nil
	}
	r := InstalledRuntimeForKey(appDataDir, *s.Active)
	if r != nil && !VerifyRuntimeFiles(r) {
		return nil, nil
	}
	return r, nil
}

type StartupLoadPlan struct {
	LibraryPath      string
	Record           *InstalledArtifactRecord
	InstallKey       string
	ProvingCandidate bool
	IsLegacy         bool
}

func BeginStartup(appDataDir string) (*StartupLoadPlan, error) {
	s := ReadSlots(appDataDir)
	if s.ActivationPending {
		var pending *InstalledRuntime
		if s.Active != nil {
			pending = InstalledRuntimeForKey(appDataDir, *s.Active)
			if pending != nil && !VerifyRuntimeFiles(pending) {
				pending = nil
			}
		}
		if pending != nil && s.ActivationAttempts < maxActivationAttempts {
			s.ActivationAttempts++
			if er := WriteSlots(appDataDir, &s); er != nil {
				return nil, er
			}
			return &StartupLoadPlan{LibraryPath: pending.LibraryPath, Record: pending.Record, InstallKey: *s.Active, ProvingCandidate: true}, nil
		}
		failed := s.Active
		s.Active = s.Previous
		s.Previous = nil
		s.ActivationPending = false
		s.ActivationAttempts = 0
		if failed != nil {
			s.LastFailure = &ActivationFailure{ArtifactID: *failed, Error: "runtime activation kept failing and was rolled back", AtUnix: unixNow()}
			_ = os.RemoveAll(RuntimeArtifactDir(appDataDir, *failed))
		}
		if er := WriteSlots(appDataDir, &s); er != nil {
			return nil, er
		}
	}
	if s.Candidate != nil {
		candidate := InstalledRuntimeForKey(appDataDir, *s.Candidate)
		if candidate != nil && VerifyRuntimeFiles(candidate) {
			old := s.Active
			s.Previous = old
			s.Active = s.Candidate
			s.Candidate = nil
			s.ActivationPending = true
			s.ActivationAttempts = 1
			if er := WriteSlots(appDataDir, &s); er != nil {
				return nil, er
			}
			return &StartupLoadPlan{LibraryPath: candidate.LibraryPath, Record: candidate.Record, InstallKey: filepath.Base(candidate.Dir), ProvingCandidate: true}, nil
		}
		bad := *s.Candidate
		s.Candidate = nil
		s.LastFailure = &ActivationFailure{ArtifactID: bad, Error: "staged runtime candidate failed verification", AtUnix: unixNow()}
		_ = os.RemoveAll(RuntimeArtifactDir(appDataDir, bad))
		if er := WriteSlots(appDataDir, &s); er != nil {
			return nil, er
		}
	}
	if s.Active != nil {
		active := InstalledRuntimeForKey(appDataDir, *s.Active)
		if active != nil && VerifyRuntimeFiles(active) {
			return &StartupLoadPlan{LibraryPath: active.LibraryPath, Record: active.Record, InstallKey: filepath.Base(active.Dir)}, nil
		}
		bad := *s.Active
		s.Active = nil
		s.LastFailure = &ActivationFailure{ArtifactID: bad, Error: "active runtime failed verification", AtUnix: unixNow()}
		_ = os.RemoveAll(RuntimeArtifactDir(appDataDir, bad))
		if er := WriteSlots(appDataDir, &s); er != nil {
			return nil, er
		}
	}
	inv := RuntimeInventoryFor(appDataDir)
	if inv.LegacyPath != "" {
		return &StartupLoadPlan{LibraryPath: inv.LegacyPath, IsLegacy: true}, nil
	}
	pruneUnreferenced(appDataDir, &s)
	return nil, nil
}

func pruneUnreferenced(appDataDir string, s *RuntimeSlots) {
	entries, er := os.ReadDir(RuntimesRoot(appDataDir))
	if er != nil {
		return
	}
	refs := map[string]bool{}
	for _, p := range []*string{s.Active, s.Candidate, s.Previous} {
		if p != nil {
			refs[*p] = true
		}
	}
	for _, e := range entries {
		if e.IsDir() && !refs[e.Name()] {
			_ = os.RemoveAll(filepath.Join(RuntimesRoot(appDataDir), e.Name()))
		}
	}
}
func DeleteRuntime(appDataDir string) error {
	_ = WriteSlots(appDataDir, &RuntimeSlots{Schema: RuntimeSlotsSchemaV1})
	if er := os.RemoveAll(RuntimesRoot(appDataDir)); er != nil {
		return er
	}
	if er := os.RemoveAll(filepath.Join(appDataDir, "runtime")); er != nil {
		return er
	}
	return os.RemoveAll(filepath.Join(appDataDir, "onnxruntime"))
}

func InstallRuntimeArtifact(ctx context.Context, client HTTPClient, appDataDir string, rt *CatalogRuntime, catalog *VerifiedCatalog, progress func(uint64, *uint64)) (string, error) {
	if existing := FindInstalledRuntime(appDataDir, rt.ArtifactID, rt.ArchiveDigest); existing != nil {
		return existing.InstallKey(), nil
	}
	key := rt.ArtifactID
	if st, er := os.Stat(RuntimeArtifactDir(appDataDir, key)); er == nil && st.IsDir() {
		key = RuntimeInstallKey(rt.ArtifactID, rt.ArchiveDigest)
	}
	root := RuntimesRoot(appDataDir)
	if er := os.MkdirAll(root, 0o755); er != nil {
		return "", er
	}
	tmp, er := DownloadVerifiedToTemp(ctx, client, rt.DownloadURL, rt.ByteSize, rt.ArchiveDigest, root, progress)
	if er != nil {
		return "", er
	}
	defer os.Remove(tmp)
	kind, er := ArchiveKindForFilename(rt.Filename)
	if er != nil {
		return "", er
	}
	staging := uniqueTempPath(root, "runtime-install")
	defer os.RemoveAll(staging)
	extracted, er := ExtractArchivePreservingRoot(tmp, kind, staging)
	if er != nil {
		return "", er
	}
	if _, er = VerifyExtractedFiles(staging, rt.ExtractedFileDigests, extracted); er != nil {
		return "", er
	}
	rec := RecordFromCatalogRuntime(rt, catalog)
	files, er := VerifyExtractedFiles(staging, rt.ExtractedFileDigests, extracted)
	if er != nil {
		return "", er
	}
	rec.Files = files
	if er = WriteArtifactRecord(filepath.Join(staging, RuntimeRecordFilename), rec); er != nil {
		return "", er
	}
	dest := RuntimeArtifactDir(appDataDir, key)
	if er = os.Rename(staging, dest); er != nil {
		return "", er
	}
	return key, nil
}

var errNoRuntime = errors.New("ONNX Runtime is not installed")
var ErrNoRuntime = errNoRuntime
var _ = fmt.Sprintf
