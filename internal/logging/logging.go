// Package logging installs process-wide file logging with daily rotation.
package logging

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	logPrefix   = "openkara."
	logSuffix   = ".log"
	maxLogFiles = 7
)

func LogFileHint(dir string) string {
	return filepath.Join(dir, "openkara.<date>.log")
}

type rotatingWriter struct {
	dir  string
	now  func() time.Time
	mu   sync.Mutex
	day  string
	file *os.File
}

func newRotatingWriter(dir string, now func() time.Time) (*rotatingWriter, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return &rotatingWriter{dir: dir, now: now}, nil
}

func (w *rotatingWriter) logPath(day string) string {
	return filepath.Join(w.dir, logPrefix+day+logSuffix)
}

func (w *rotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	day := w.now().Format("2006-01-02")
	if w.file == nil || w.day != day {
		if w.file != nil {
			_ = w.file.Close()
			w.file = nil
		}
		file, err := os.OpenFile(w.logPath(day), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return 0, err
		}
		w.file, w.day = file, day
		w.pruneLocked()
	}
	return w.file.Write(p)
}

func (w *rotatingWriter) pruneLocked() {
	entries, err := os.ReadDir(w.dir)
	if err != nil {
		return
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() && strings.HasPrefix(name, logPrefix) && strings.HasSuffix(name, logSuffix) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for len(names) > maxLogFiles {
		_ = os.Remove(filepath.Join(w.dir, names[0]))
		names = names[1:]
	}
}

func (w *rotatingWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}

// Init sends the standard logger to stderr and the rotating OpenKara log file.
// The writer stays open for the process lifetime, like the Rust tracing writer.
func Init(dir string) error {
	writer, err := newRotatingWriter(dir, time.Now)
	if err != nil {
		return err
	}
	log.SetOutput(io.MultiWriter(os.Stderr, writer))
	return nil
}
