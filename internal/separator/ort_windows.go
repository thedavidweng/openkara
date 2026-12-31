//go:build windows

package separator

import (
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

func openNativeLibrary(path string) (uintptr, error) {
	// This search needs an absolute path.
	path, err := filepath.Abs(path)
	if err != nil {
		return 0, err
	}
	// Only the engine's own folder, the application's and System32 may provide
	// its dependencies, never PATH, where other software leaves its own copies.
	h, err := windows.LoadLibraryEx(path, 0, windows.LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|windows.LOAD_LIBRARY_SEARCH_DEFAULT_DIRS)
	return uintptr(h), err
}
func nativeLibrarySymbol(handle uintptr, name string) (uintptr, error) {
	return windows.GetProcAddress(windows.Handle(handle), name)
}
func closeNativeLibrary(handle uintptr) error { return windows.FreeLibrary(windows.Handle(handle)) }
func ortPathPointer(path string) unsafe.Pointer {
	u, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil
	}
	return unsafe.Pointer(u)
}

func ortIntraOpThreads() int { return max(1, min(8, runtime.NumCPU())) }
