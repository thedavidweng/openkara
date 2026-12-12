package logging

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRotatingWriterRollsDailyAndPrunesOldFiles(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 7, 20, 12, 0, 0, 0, time.Local)
	writer, err := newRotatingWriter(dir, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	if _, err := writer.Write([]byte("first\n")); err != nil {
		t.Fatal(err)
	}
	now = now.AddDate(0, 0, 1)
	if _, err := writer.Write([]byte("second\n")); err != nil {
		t.Fatal(err)
	}
	for day := 2; day < 10; day++ {
		now = time.Date(2026, 7, 20+day, 12, 0, 0, 0, time.Local)
		if _, err := writer.Write([]byte("later\n")); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	oldest := false
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "openkara.") && strings.HasSuffix(entry.Name(), ".log") {
			count++
			oldest = oldest || strings.Contains(entry.Name(), "2026-07-20")
		}
	}
	if count != maxLogFiles {
		t.Fatalf("kept %d log files, want %d", count, maxLogFiles)
	}
	if oldest {
		t.Fatal("oldest log was not pruned")
	}
	first, err := os.ReadFile(filepath.Join(dir, "openkara.2026-07-20.log"))
	if err == nil && strings.Contains(string(first), "first") {
		t.Fatal("pruned first log remained readable")
	}
}

func TestLogFileHint(t *testing.T) {
	if got := LogFileHint("/tmp/logs"); got != filepath.Join("/tmp/logs", "openkara.<date>.log") {
		t.Fatalf("LogFileHint() = %q", got)
	}
}
