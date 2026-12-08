//go:build !darwin

package airplay

import "errors"

func platformBridge() NativeBridge { return noopNativeBridge{} }

func LoadNativeBridgeLibrary(string) error {
	return errors.New("airplay native bridge is only supported on darwin")
}
