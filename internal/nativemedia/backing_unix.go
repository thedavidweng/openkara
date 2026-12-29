//go:build unix

package nativemedia

import "os"

// createScratchFile opens an unlinked temp file so preview audio never lingers
// on disk even if the process terminates abruptly.
func createScratchFile() (*os.File, func(), error) {
	f, err := os.CreateTemp("", "openkara-native-*")
	if err != nil {
		return nil, nil, err
	}
	path := f.Name()
	_ = os.Remove(path)
	return f, func() {}, nil
}
