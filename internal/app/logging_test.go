package app

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestInstallFileLoggingWritesDailyDiagnosticLog(t *testing.T) {
	previous := log.Writer()
	defer log.SetOutput(previous)
	dir := t.TempDir()
	path, err := InstallFileLogging(dir, time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "openkara.2026-12-11.log" {
		t.Fatalf("path %q", path)
	}
	log.Print("diagnostic-test-line")
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(contents, []byte("diagnostic-test-line")) {
		t.Fatalf("log contents %q", contents)
	}
}
