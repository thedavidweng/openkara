package separator

import (
	"testing"
	"unsafe"
)

func TestCStringCopiesBeforeNativeMemoryIsReused(t *testing.T) {
	b := []byte("spectral\x00")
	got := cString(uintptr(unsafe.Pointer(&b[0])))
	copy(b, "mixxxxxxx")
	if got != "spectral" {
		t.Fatalf("cString changed with native memory: %q", got)
	}
}
