package separator

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func fabricateRuntime(t *testing.T, app, key, artifact, version string, content []byte) *InstalledRuntime {
	t.Helper()
	dir := RuntimeArtifactDir(app, key)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := ORTRuntimeFilename()
	if err := os.WriteFile(filepath.Join(dir, name), content, 0o755); err != nil {
		t.Fatal(err)
	}
	sum, err := sha256File(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	rec := &InstalledArtifactRecord{RecordSchema: InstalledIdentitySchemaV1, CatalogSchema: ReleaseSchemaV2, Generation: 1, ReleaseID: "r", ArtifactID: artifact, Kind: "runtime", UpstreamVersion: version, DownloadURL: "https://example.invalid/x", ArchiveSize: uint64(len(content)), ArchiveSHA256: sum, Files: []InstalledFileRecord{{Path: name, Size: uint64(len(content)), SHA256: sum}}, InstalledAtUnix: 1}
	if err := WriteArtifactRecord(filepath.Join(dir, RuntimeRecordFilename), rec); err != nil {
		t.Fatal(err)
	}
	r := InstalledRuntimeForKey(app, key)
	if r == nil {
		t.Fatal("fabricated runtime did not resolve")
	}
	return r
}

func TestRuntimeSlotPromotionSuccessAndRollback(t *testing.T) {
	app := t.TempDir()
	fabricateRuntime(t, app, "runtime-a", "runtime-a", "1.0", []byte("old runtime"))
	if err := ActivateFirstInstall(app, "runtime-a"); err != nil {
		t.Fatal(err)
	}
	fabricateRuntime(t, app, "runtime-b", "runtime-b", "1.1", []byte("new runtime"))
	if err := StageCandidate(app, "runtime-b"); err != nil {
		t.Fatal(err)
	}
	plan, err := BeginStartup(app)
	if err != nil {
		t.Fatal(err)
	}
	if plan == nil || !plan.ProvingCandidate || plan.InstallKey != "runtime-b" {
		t.Fatalf("plan %#v", plan)
	}
	s := ReadSlots(app)
	if !s.ActivationPending || s.Active == nil || *s.Active != "runtime-b" {
		t.Fatalf("slots %#v", s)
	}
	if err := FinishActivationSuccess(app); err != nil {
		t.Fatal(err)
	}
	if s := ReadSlots(app); s.ActivationPending {
		t.Fatal("activation still pending")
	}

	fabricateRuntime(t, app, "runtime-c", "runtime-c", "1.2", []byte("bad runtime"))
	if err := StageCandidate(app, "runtime-c"); err != nil {
		t.Fatal(err)
	}
	if _, err := BeginStartup(app); err != nil {
		t.Fatal(err)
	}
	if _, err := RollbackFailedActivation(app, "runtime-c", "probe crashed"); err != nil {
		t.Fatal(err)
	}
	s = ReadSlots(app)
	if s.Active == nil || *s.Active != "runtime-b" || s.LastFailure == nil {
		t.Fatalf("rollback slots %#v", s)
	}
	if _, err := os.Stat(RuntimeArtifactDir(app, "runtime-c")); !os.IsNotExist(err) {
		t.Fatal("failed install was not removed")
	}
}

func TestLegacyRuntimePlan(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("legacy unix path shape")
	}
	app := t.TempDir()
	legacy := LegacyRuntimePath(app)
	if err := os.MkdirAll(filepath.Dir(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("legacy"), 0o755); err != nil {
		t.Fatal(err)
	}
	plan, err := BeginStartup(app)
	if err != nil {
		t.Fatal(err)
	}
	if plan == nil || !plan.IsLegacy || plan.LibraryPath != legacy {
		t.Fatalf("plan %#v", plan)
	}
}

func TestLegacyRuntimePathFallsBackToRuntimeDirectory(t *testing.T) {
	app := t.TempDir()
	old := filepath.Join(app, "runtime", ORTRuntimeFilename())
	if err := os.MkdirAll(filepath.Dir(old), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("runtime"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := LegacyRuntimePath(app); got != old {
		t.Fatalf("legacy runtime path = %q, want %q", got, old)
	}
	preferred := filepath.Join(app, "onnxruntime", ORTRuntimeFilename())
	if err := os.MkdirAll(filepath.Dir(preferred), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(preferred, []byte("runtime"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := LegacyRuntimePath(app); got != preferred {
		t.Fatalf("preferred runtime path = %q, want %q", got, preferred)
	}
}
