package app

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"time"
)

// InstallFileLogging mirrors stderr diagnostics into OpenKara's daily log file.
func InstallFileLogging(dir string, at time.Time) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "openkara."+at.Format("2006-01-02")+".log")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return "", err
	}
	log.SetOutput(io.MultiWriter(os.Stderr, file))
	return path, nil
}
