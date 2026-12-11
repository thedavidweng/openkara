package library

import (
	"errors"
	"path/filepath"
)

func latestDiagnosticLog(dir string) (string, error) {
	matches, err := filepath.Glob(filepath.Join(dir, "openkara.*.log"))
	if err != nil {
		return "", err
	}
	if len(matches) == 0 {
		return "", errors.New("debug log file does not exist")
	}
	return matches[len(matches)-1], nil
}
