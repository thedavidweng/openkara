//go:build !darwin

package library

func nativeArtworkJPEGs([]byte, int, int) ([]byte, []byte, bool) { return nil, nil, false }
