package separator

import (
	"os"
	"path/filepath"
	"testing"
)

func appendProtoVarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v&0x7f)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

func appendProtoBytes(dst []byte, field uint64, payload []byte) []byte {
	dst = appendProtoVarint(dst, field<<3|2)
	dst = appendProtoVarint(dst, uint64(len(payload)))
	return append(dst, payload...)
}

func metadataEntry(key, value string) []byte {
	var entry []byte
	entry = appendProtoBytes(entry, 1, []byte(key))
	entry = appendProtoBytes(entry, 2, []byte(value))
	return entry
}

func writeMetadataModel(t *testing.T, payload []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "model.onnx")
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestONNXRuntimeOptimizedMetadataIsDetected(t *testing.T) {
	var modelBytes []byte
	modelBytes = appendProtoBytes(modelBytes, 7, make([]byte, 128*1024))
	modelBytes = appendProtoBytes(modelBytes, 14, metadataEntry("openkara.optimized_by", "onnxruntime"))
	optimized, err := onnxOptimizedByONNXRuntime(writeMetadataModel(t, modelBytes))
	if err != nil {
		t.Fatal(err)
	}
	if !optimized {
		t.Fatal("openkara.optimized_by=onnxruntime was not detected")
	}
}

func TestONNXRuntimeOptimizedMetadataDefaultsOff(t *testing.T) {
	var modelBytes []byte
	modelBytes = appendProtoBytes(modelBytes, 14, metadataEntry("openkara.optimized_by", "other"))
	optimized, err := onnxOptimizedByONNXRuntime(writeMetadataModel(t, modelBytes))
	if err != nil {
		t.Fatal(err)
	}
	if optimized {
		t.Fatal("unrelated optimized_by metadata enabled contract mode")
	}
}

func TestContractGraphOptimizationLevel(t *testing.T) {
	if got := ortGraphOptimizationLevel(true); got != 0 {
		t.Fatalf("optimized artifact graph optimization level = %d, want disabled", got)
	}
	if got := ortGraphOptimizationLevel(false); got != 3 {
		t.Fatalf("unoptimized artifact graph optimization level = %d, want level 3", got)
	}
}
