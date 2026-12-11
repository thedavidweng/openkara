//go:build !darwin

package airplay

func newPlatformDriver() streamDriver { return nil }
