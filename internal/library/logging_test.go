package library

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLatestDiagnosticLogChoosesNewestOpenKaraLog(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"openkara.2026-12-10.log", "openkara.2026-12-11.log", "other.log"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	path, err := latestDiagnosticLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "openkara.2026-12-11.log" {
		t.Fatalf("latest log %q", path)
	}
}
