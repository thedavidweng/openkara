//go:build !js

package separator

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

var ortSlotNames = map[string]int{
	"GetErrorMessage":                          ortSlotGetErrorMessage,
	"CreateEnv":                                ortSlotCreateEnv,
	"CreateSession":                            ortSlotCreateSession,
	"Run":                                      ortSlotRun,
	"CreateSessionOptions":                     ortSlotCreateSessionOptions,
	"SetSessionGraphOptimizationLevel":         ortSlotSetGraphOptimization,
	"SetIntraOpNumThreads":                     ortSlotSetIntraOpThreads,
	"SetInterOpNumThreads":                     ortSlotSetInterOpThreads,
	"SessionGetInputCount":                     ortSlotSessionGetInputCount,
	"SessionGetOutputCount":                    ortSlotSessionGetOutputCount,
	"SessionGetInputTypeInfo":                  ortSlotSessionGetInputTypeInfo,
	"SessionGetOutputTypeInfo":                 ortSlotSessionGetOutputTypeInfo,
	"SessionGetInputName":                      ortSlotSessionGetInputName,
	"SessionGetOutputName":                     ortSlotSessionGetOutputName,
	"CreateRunOptions":                         ortSlotCreateRunOptions,
	"CreateTensorWithDataAsOrtValue":           ortSlotCreateTensorWithData,
	"GetTensorMutableData":                     ortSlotGetTensorMutableData,
	"CastTypeInfoToTensorInfo":                 ortSlotCastTypeInfoToTensorInfo,
	"GetTensorElementType":                     ortSlotGetTensorElementType,
	"GetDimensionsCount":                       ortSlotGetDimensionsCount,
	"GetDimensions":                            ortSlotGetDimensions,
	"GetTensorTypeAndShape":                    ortSlotGetTensorTypeAndShape,
	"CreateCpuMemoryInfo":                      ortSlotCreateCPUMemoryInfo,
	"AllocatorFree":                            ortSlotAllocatorFree,
	"GetAllocatorWithDefaultOptions":           ortSlotGetAllocatorDefault,
	"ReleaseEnv":                               ortSlotReleaseEnv,
	"ReleaseStatus":                            ortSlotReleaseStatus,
	"ReleaseMemoryInfo":                        ortSlotReleaseMemoryInfo,
	"ReleaseSession":                           ortSlotReleaseSession,
	"ReleaseValue":                             ortSlotReleaseValue,
	"ReleaseRunOptions":                        ortSlotReleaseRunOptions,
	"ReleaseTypeInfo":                          ortSlotReleaseTypeInfo,
	"ReleaseTensorTypeAndShapeInfo":            ortSlotReleaseTensorTypeAndShape,
	"ReleaseSessionOptions":                    ortSlotReleaseSessionOptions,
	"SessionOptionsAppendExecutionProvider":    ortSlotSessionOptionsAppendEP,
	"RegisterExecutionProviderLibrary":         ortSlotRegisterExecutionProvider,
	"GetEpDevices":                             ortSlotGetEPDevices,
	"SessionOptionsAppendExecutionProvider_V2": ortSlotSessionOptionsAppendEPV2,
	"SessionOptionsSetEpSelectionPolicy":       ortSlotSetEPSelectionPolicy,
	"EpDevice_EpName":                          ortSlotEPDeviceEPName,
	"CopyTensors":                              ortSlotCopyTensors,
}

var (
	headerComments = regexp.MustCompile(`(?s)/\*.*?\*/|//[^\n]*`)
	headerStruct   = regexp.MustCompile(`(?s)\bstruct OrtApi \{(.*?)\n\};`)
	headerMember   = regexp.MustCompile(`^(?:ORT_API2_STATUS\(\s*(\w+)|ORT_API_T\([^,]+,\s*(\w+)|ORT_CLASS_RELEASE\(\s*(\w+)\)|.*?\(\s*ORT_API_CALL\s*\*\s*(\w+)\s*\))`)
)

// ortAPIMembers lists the members of struct OrtApi in table order. A member it
// cannot read is an error, because it would shift every later index.
func ortAPIMembers(header string) ([]string, error) {
	body := headerStruct.FindStringSubmatch(headerComments.ReplaceAllString(header, ""))
	if body == nil {
		return nil, fmt.Errorf("struct OrtApi is not in the header")
	}
	var names []string
	for _, member := range strings.Split(body[1], ";") {
		member = strings.Join(strings.Fields(member), " ")
		if member == "" {
			continue
		}
		m := headerMember.FindStringSubmatch(member)
		if m == nil {
			return nil, fmt.Errorf("unknown member %d: %s", len(names), member)
		}
		name := m[1] + m[2] + m[4]
		if m[3] != "" {
			name = "Release" + m[3]
		}
		names = append(names, name)
	}
	return names, nil
}

func TestORTAPIMembers(t *testing.T) {
	const header = `
struct OrtApi {
  /** \brief a; b */
  OrtStatus*(ORT_API_CALL* CreateStatus)(OrtErrorCode code, _In_ const char* msg)NO_EXCEPTION;
  // ORT_API2_STATUS(Removed);
  ORT_API2_STATUS(CreateEnv, OrtLoggingLevel level,
                  _Outptr_ OrtEnv** out);
  ORT_CLASS_RELEASE(Env);
  ORT_API_T(const char*, GetRunConfigEntry, _In_ const OrtRunOptions* options);
};
`
	got, err := ortAPIMembers(header)
	if want := []string{"CreateStatus", "CreateEnv", "ReleaseEnv", "GetRunConfigEntry"}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("members = %v, %v; want %v", got, err, want)
	}
	if _, err := ortAPIMembers("struct OrtApi {\n  NEW_MACRO(Name);\n};"); err == nil {
		t.Fatal("an unknown member was skipped")
	}
}

// addModel is an ONNX model that adds two float tensors of shape [1, n].
func addModel(t *testing.T, n uint64) string {
	t.Helper()
	varint := func(dst []byte, field, v uint64) []byte {
		return appendProtoVarint(appendProtoVarint(dst, field<<3), v)
	}
	value := func(name string) []byte {
		var shape []byte
		for _, d := range []uint64{1, n} {
			shape = appendProtoBytes(shape, 1, varint(nil, 1, d))
		}
		tensor := appendProtoBytes(varint(nil, 1, ortTensorFloat32), 2, shape)
		return appendProtoBytes(appendProtoBytes(nil, 1, []byte(name)), 2, appendProtoBytes(nil, 1, tensor))
	}
	var node []byte
	node = appendProtoBytes(node, 1, []byte("a"))
	node = appendProtoBytes(node, 1, []byte("b"))
	node = appendProtoBytes(node, 2, []byte("sum"))
	node = appendProtoBytes(node, 4, []byte("Add"))
	graph := appendProtoBytes(nil, 1, node)
	graph = appendProtoBytes(graph, 2, []byte("add"))
	graph = appendProtoBytes(graph, 11, value("a"))
	graph = appendProtoBytes(graph, 11, value("b"))
	graph = appendProtoBytes(graph, 12, value("sum"))
	onnx := varint(nil, 1, 8)
	onnx = appendProtoBytes(onnx, 7, graph)
	onnx = appendProtoBytes(onnx, 8, varint(nil, 2, 17))
	path := filepath.Join(t.TempDir(), "add.onnx")
	if err := os.WriteFile(path, onnx, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestShippedEngine runs against the engine from the embedded catalog. Set
// OPENKARA_TEST_ENGINE to a directory that keeps the download between runs.
func TestShippedEngine(t *testing.T) {
	dir := os.Getenv("OPENKARA_TEST_ENGINE")
	if dir == "" {
		t.Skip("OPENKARA_TEST_ENGINE is not set")
	}
	ctx := context.Background()
	catalog, err := EmbeddedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	engine, err := ResolveRuntime(&catalog.Manifest, CurrentTargetTriple())
	if err != nil {
		t.Fatal(err)
	}
	plugin := ResolveWebGPUPlugin(&catalog.Manifest, CurrentTargetTriple())
	if _, err := installRuntime(ctx, http.DefaultClient, dir, engine, plugin, nil); err != nil {
		t.Fatal(err)
	}
	if readCandidateRuntime(dir) != nil {
		if _, err := activateCandidateRuntime(dir); err != nil {
			t.Fatal(err)
		}
	}

	var headers []string
	err = filepath.WalkDir(runtimeDir(dir, engine.ArtifactID), func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Name() == "onnxruntime_c_api.h" {
			headers = append(headers, path)
		}
		return err
	})
	if err != nil || len(headers) != 1 {
		t.Fatalf("engine headers = %v, %v", headers, err)
	}
	header, err := os.ReadFile(headers[0])
	if err != nil {
		t.Fatal(err)
	}
	members, err := ortAPIMembers(string(header))
	if err != nil {
		t.Fatal(err)
	}
	for name, slot := range ortSlotNames {
		if got := slices.Index(members, name); got != slot {
			t.Errorf("%s is at %d in the header and %d here", name, got, slot)
		}
	}
	if t.Failed() {
		t.FailNow() // a wrong index calls a wrong function
	}

	const n = 1024
	a, b, want := make([]float32, n), make([]float32, n), make([]float32, n)
	for i := range a {
		a[i], b[i] = float32(i), 0.5
		want[i] = a[i] + b[i]
	}
	inputs := map[string][]float32{"a": a, "b": b}
	modelPath := addModel(t, n)
	providers := []model.ExecutionProvider{model.ExecutionProviderCPU}
	if plugin != nil {
		providers = append(providers, model.ExecutionProviderWebGPU)
	}
	for _, provider := range providers {
		t.Run(string(provider), func(t *testing.T) {
			backend, err := defaultBackendFactory(dir)(ctx, modelPath, provider)
			if err != nil {
				t.Fatal(err)
			}
			defer backend.Close()
			if active, reason := backend.(providerReporter).Provider(); active != provider {
				if err := webgpuRegistrationError(); err != nil {
					t.Fatal(err)
				}
				t.Skipf("this machine uses %s: %s", active, reason)
			}
			out := map[string][]float32{}
			if err := backend.Run(ctx, inputs, out); err != nil || !slices.Equal(out["sum"], want) {
				t.Fatalf("Run returned wrong values, error %v", err)
			}
			data, dims, err := backend.(SequenceModel).RunSequence(ctx, inputs)
			if provider == model.ExecutionProviderCPU && (err != nil || !slices.Equal(dims, []int64{1, n}) || !slices.Equal(data, want)) {
				t.Fatalf("RunSequence returned dims %v, error %v", dims, err)
			}
		})
	}
	if _, err := newORTBackend(ortProcessState.runtime, filepath.Join(dir, "missing.onnx"), model.ExecutionProviderCPU); err == nil || !strings.Contains(err.Error(), "missing.onnx") {
		t.Fatalf("missing model error = %v", err)
	}
}
