//go:build !unix

package nativemedia

import (
	"os"
	"runtime"
)

func createScratchFile() (*os.File, func(), error) {
	if runtime.GOOS == "js" {
		return nil, nil, os.ErrPermission
	}
	f, err := os.CreateTemp("", "openkara-native-*")
	if err != nil {
		return nil, nil, err
	}
	path := f.Name()
	return f, func() { _ = os.Remove(path) }, nil
}
