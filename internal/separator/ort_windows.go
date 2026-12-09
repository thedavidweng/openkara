//go:build windows

package separator

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

func openNativeLibrary(path string) (uintptr, error) {
	h, err := windows.LoadLibrary(path)
	return uintptr(h), err
}
func nativeLibrarySymbol(handle uintptr, name string) (uintptr, error) {
	return windows.GetProcAddress(windows.Handle(handle), name)
}
func closeNativeLibrary(handle uintptr) error { return windows.FreeLibrary(windows.Handle(handle)) }
func ortPathPointer(path string) (unsafe.Pointer, any) {
	u, err := windows.UTF16FromString(path)
	if err != nil || len(u) == 0 {
		return nil, u
	}
	return unsafe.Pointer(&u[0]), u
}

func ortIntraOpThreads() int { return max(1, min(8, runtime.NumCPU())) }
