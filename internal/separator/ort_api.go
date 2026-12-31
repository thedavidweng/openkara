//go:build !js

package separator

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/thedavidweng/openkara/internal/model"
)

// ortAPIVersion is the C API that this file uses. A newer ONNX Runtime still
// provides it, and an older one refuses it instead of returning a shorter table.
const ortAPIVersion = 24

// Indexes into struct OrtApi. TestShippedEngine compares them with the header
// of the engine that OpenKara installs.
const (
	ortSlotGetErrorMessage           = 2
	ortSlotCreateEnv                 = 3
	ortSlotCreateSession             = 7
	ortSlotRun                       = 9
	ortSlotCreateSessionOptions      = 10
	ortSlotSetGraphOptimization      = 23
	ortSlotSetIntraOpThreads         = 24
	ortSlotSetInterOpThreads         = 25
	ortSlotSessionGetInputCount      = 30
	ortSlotSessionGetOutputCount     = 31
	ortSlotSessionGetInputTypeInfo   = 33
	ortSlotSessionGetOutputTypeInfo  = 34
	ortSlotSessionGetInputName       = 36
	ortSlotSessionGetOutputName      = 37
	ortSlotCreateRunOptions          = 39
	ortSlotCreateTensorWithData      = 49
	ortSlotGetTensorMutableData      = 51
	ortSlotCastTypeInfoToTensorInfo  = 55
	ortSlotGetTensorElementType      = 60
	ortSlotGetDimensionsCount        = 61
	ortSlotGetDimensions             = 62
	ortSlotGetTensorTypeAndShape     = 65
	ortSlotCreateCPUMemoryInfo       = 69
	ortSlotAllocatorFree             = 76
	ortSlotGetAllocatorDefault       = 78
	ortSlotReleaseEnv                = 92
	ortSlotReleaseStatus             = 93
	ortSlotReleaseMemoryInfo         = 94
	ortSlotReleaseSession            = 95
	ortSlotReleaseValue              = 96
	ortSlotReleaseRunOptions         = 97
	ortSlotReleaseTypeInfo           = 98
	ortSlotReleaseTensorTypeAndShape = 99
	ortSlotReleaseSessionOptions     = 100
	ortSlotSessionOptionsAppendEP    = 216
	ortSlotRegisterExecutionProvider = 301
	ortSlotGetEPDevices              = 303
	ortSlotSessionOptionsAppendEPV2  = 304
	ortSlotSetEPSelectionPolicy      = 305
	ortSlotEPDeviceEPName            = 312
	ortSlotCopyTensors               = 386
)

const (
	ortTensorFloat32   = 1
	ortDeviceAllocator = 0
	ortMemTypeDefault  = 0
	ortEPPreferCPU     = 1
)

var ErrORTUnavailable = errors.New("ONNX Runtime shared library is unavailable")

type ortAPI struct{ table uintptr }

func ptrFromUintptr(v uintptr) unsafe.Pointer     { return *(*unsafe.Pointer)(unsafe.Pointer(&v)) }
func ptrAddUintptr(v, off uintptr) unsafe.Pointer { return unsafe.Add(ptrFromUintptr(v), off) }

func (a ortAPI) slot(i int) uintptr {
	return *(*uintptr)(ptrAddUintptr(a.table, uintptr(i)*unsafe.Sizeof(uintptr(0))))
}
func cString(ptr uintptr) string {
	if ptr == 0 {
		return ""
	}
	return string(unsafe.Slice((*byte)(ptrFromUintptr(ptr)), strlen(ptr)))
}
func strlen(ptr uintptr) int {
	n := 0
	for *(*byte)(ptrAddUintptr(ptr, uintptr(n))) != 0 {
		n++
	}
	return n
}
func cBytes(s string) *byte { return &append([]byte(s), 0)[0] }

func (a ortAPI) check(status uintptr) error {
	if status == 0 {
		return nil
	}
	msgptr, _, _ := purego.SyscallN(a.slot(ortSlotGetErrorMessage), status)
	msg := cString(msgptr)
	_, _, _ = purego.SyscallN(a.slot(ortSlotReleaseStatus), status)
	if msg == "" {
		msg = "unknown ONNX Runtime error"
	}
	return errors.New(msg)
}

// call runs a function that returns an OrtStatus. The directive moves whatever
// the arguments point to onto the heap and keeps it alive during the call, so
// a pointer has to be converted to uintptr in the argument list itself.
//
//go:uintptrescapes
func (a ortAPI) call(slot int, args ...uintptr) error {
	st, _, _ := purego.SyscallN(a.slot(slot), args...)
	return a.check(st)
}
func (a ortAPI) release(slot int, ptr uintptr) {
	if ptr != 0 {
		_, _, _ = purego.SyscallN(a.slot(slot), ptr)
	}
}

type ortRuntime struct {
	library uintptr
	api     ortAPI
	env     uintptr
	version string
}

func loadORTRuntime(path string) (*ortRuntime, error) {
	h, err := openNativeLibrary(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrORTUnavailable, err)
	}
	sym, err := nativeLibrarySymbol(h, "OrtGetApiBase")
	if err != nil {
		_ = closeNativeLibrary(h)
		return nil, err
	}
	base, _, _ := purego.SyscallN(sym)
	if base == 0 {
		_ = closeNativeLibrary(h)
		return nil, ErrORTUnavailable
	}
	getAPI := *(*uintptr)(ptrFromUintptr(base))
	getVersion := *(*uintptr)(ptrAddUintptr(base, unsafe.Sizeof(uintptr(0))))
	verptr, _, _ := purego.SyscallN(getVersion)
	version := cString(verptr)
	table, _, _ := purego.SyscallN(getAPI, ortAPIVersion)
	if table == 0 {
		_ = closeNativeLibrary(h)
		return nil, fmt.Errorf("ONNX Runtime %s does not provide C API %d", version, ortAPIVersion)
	}
	rt := &ortRuntime{library: h, api: ortAPI{table: table}, version: version}
	if err := rt.api.call(ortSlotCreateEnv, 3, uintptr(unsafe.Pointer(cBytes("openkara"))), uintptr(unsafe.Pointer(&rt.env))); err != nil {
		_ = closeNativeLibrary(h)
		return nil, err
	}
	return rt, nil
}
func (r *ortRuntime) registerEP(name, path string) error {
	return r.api.call(ortSlotRegisterExecutionProvider, r.env, uintptr(unsafe.Pointer(cBytes(name))), uintptr(ortPathPointer(path)))
}

type TensorSpec struct {
	Name string
	Dims []int64
}
type InferenceBackend interface {
	TensorSpecs() (inputs, outputs []TensorSpec)
	Run(ctx context.Context, inputs, outputs map[string][]float32) error
	Close() error
}

type ORTBackend struct {
	rt                                      *ortRuntime
	session, options, memoryInfo, allocator uintptr
	inputs, outputs                         []TensorSpec
	mu                                      sync.Mutex
	provider                                model.ExecutionProvider
	fallback                                string
}

func (b *ORTBackend) Provider() (active model.ExecutionProvider, fallback string) {
	return b.provider, b.fallback
}

func newORTBackend(rt *ortRuntime, modelPath string, provider model.ExecutionProvider) (*ORTBackend, error) {
	b := &ORTBackend{rt: rt, provider: provider}
	fail := func(err error) (*ORTBackend, error) {
		_ = b.Close()
		return nil, err
	}
	if err := rt.api.call(ortSlotCreateSessionOptions, uintptr(unsafe.Pointer(&b.options))); err != nil {
		return fail(err)
	}
	if err := rt.api.call(ortSlotSetEPSelectionPolicy, b.options, ortEPPreferCPU); err != nil {
		return fail(err)
	}
	threads := ortIntraOpThreads()
	_ = rt.api.call(ortSlotSetIntraOpThreads, b.options, uintptr(threads))
	_ = rt.api.call(ortSlotSetInterOpThreads, b.options, 1)
	optimized, metaErr := onnxOptimizedByONNXRuntime(modelPath)
	if metaErr != nil {
		return fail(metaErr)
	}
	_ = rt.api.call(ortSlotSetGraphOptimization, b.options, uintptr(ortGraphOptimizationLevel(optimized)))
	var err error
	if provider == model.ExecutionProviderXNNPACK {
		err = appendXNNPACK(rt, b.options, threads)
	} else if provider == model.ExecutionProviderWebGPU {
		err = appendWebGPU(rt, b.options)
	}
	if err != nil {
		return fail(err)
	}
	if err := rt.api.call(ortSlotCreateSession, rt.env, uintptr(ortPathPointer(modelPath)), b.options, uintptr(unsafe.Pointer(&b.session))); err != nil {
		return fail(err)
	}
	if err := rt.api.call(ortSlotGetAllocatorDefault, uintptr(unsafe.Pointer(&b.allocator))); err != nil {
		return fail(err)
	}
	if err := rt.api.call(ortSlotCreateCPUMemoryInfo, ortDeviceAllocator, ortMemTypeDefault, uintptr(unsafe.Pointer(&b.memoryInfo))); err != nil {
		return fail(err)
	}
	if b.inputs, err = b.ioSpecs(true); err != nil {
		return fail(err)
	}
	if b.outputs, err = b.ioSpecs(false); err != nil {
		return fail(err)
	}
	return b, nil
}

func appendXNNPACK(rt *ortRuntime, opts uintptr, threads int) error {
	keys := []*byte{cBytes("XnnpackExecutionProvider.num_threads")}
	vals := []*byte{cBytes(fmt.Sprint(threads))}
	return rt.api.call(ortSlotSessionOptionsAppendEP, opts, uintptr(unsafe.Pointer(cBytes("XNNPACK"))), uintptr(unsafe.Pointer(&keys[0])), uintptr(unsafe.Pointer(&vals[0])), 1)
}
func appendWebGPU(rt *ortRuntime, opts uintptr) error {
	var devices uintptr
	var count uintptr
	if err := rt.api.call(ortSlotGetEPDevices, rt.env, uintptr(unsafe.Pointer(&devices)), uintptr(unsafe.Pointer(&count))); err != nil {
		return err
	}
	var chosen uintptr
	for i := uintptr(0); i < count; i++ {
		dev := *(*uintptr)(ptrAddUintptr(devices, i*unsafe.Sizeof(uintptr(0))))
		// EpDevice_EpName returns const char* directly rather than an OrtStatus.
		nameptr, _, _ := purego.SyscallN(rt.api.slot(ortSlotEPDeviceEPName), dev)
		if cString(nameptr) == "WebGpuExecutionProvider" {
			chosen = dev
			break
		}
	}
	if chosen == 0 {
		return errors.New("WebGPU execution provider device unavailable")
	}
	keys := []*byte{cBytes("powerPreference"), cBytes("preserveDevice")}
	vals := []*byte{cBytes("high-performance"), cBytes("1")}
	if runtime.GOOS == "windows" {
		keys = append(keys, cBytes("dawnBackendType"))
		vals = append(vals, cBytes("D3D12"))
	}
	return rt.api.call(ortSlotSessionOptionsAppendEPV2, opts, rt.env, uintptr(unsafe.Pointer(&chosen)), 1, uintptr(unsafe.Pointer(&keys[0])), uintptr(unsafe.Pointer(&vals[0])), uintptr(len(keys)))
}

func (b *ORTBackend) ioSpecs(input bool) ([]TensorSpec, error) {
	var count uintptr
	countSlot, nameSlot, typeSlot := ortSlotSessionGetOutputCount, ortSlotSessionGetOutputName, ortSlotSessionGetOutputTypeInfo
	if input {
		countSlot, nameSlot, typeSlot = ortSlotSessionGetInputCount, ortSlotSessionGetInputName, ortSlotSessionGetInputTypeInfo
	}
	if err := b.rt.api.call(countSlot, b.session, uintptr(unsafe.Pointer(&count))); err != nil {
		return nil, err
	}
	out := make([]TensorSpec, 0, count)
	for i := uintptr(0); i < count; i++ {
		var nameptr uintptr
		if err := b.rt.api.call(nameSlot, b.session, i, b.allocator, uintptr(unsafe.Pointer(&nameptr))); err != nil {
			return nil, err
		}
		name := cString(nameptr)
		_, _, _ = purego.SyscallN(b.rt.api.slot(ortSlotAllocatorFree), b.allocator, nameptr)
		var typeinfo uintptr
		if err := b.rt.api.call(typeSlot, b.session, i, uintptr(unsafe.Pointer(&typeinfo))); err != nil {
			return nil, err
		}
		var tensorinfo uintptr
		err := b.rt.api.call(ortSlotCastTypeInfoToTensorInfo, typeinfo, uintptr(unsafe.Pointer(&tensorinfo)))
		if err == nil {
			var elem int32
			if er := b.rt.api.call(ortSlotGetTensorElementType, tensorinfo, uintptr(unsafe.Pointer(&elem))); er != nil {
				err = er
			}
			if elem != ortTensorFloat32 {
				err = fmt.Errorf("tensor %s is not float32", name)
			}
		}
		var dims []int64
		if err == nil {
			var nd uintptr
			if er := b.rt.api.call(ortSlotGetDimensionsCount, tensorinfo, uintptr(unsafe.Pointer(&nd))); er != nil {
				err = er
			} else {
				dims = make([]int64, nd)
				if nd > 0 {
					if er := b.rt.api.call(ortSlotGetDimensions, tensorinfo, uintptr(unsafe.Pointer(&dims[0])), nd); er != nil {
						err = er
					}
				}
			}
		}
		b.rt.api.release(ortSlotReleaseTypeInfo, typeinfo)
		if err != nil {
			return nil, err
		}
		out = append(out, TensorSpec{Name: name, Dims: dims})
	}
	return out, nil
}
func (b *ORTBackend) TensorSpecs() (inputs, outputs []TensorSpec) {
	return cloneSpecs(b.inputs), cloneSpecs(b.outputs)
}
func cloneSpecs(in []TensorSpec) []TensorSpec {
	out := make([]TensorSpec, len(in))
	for i, s := range in {
		out[i] = TensorSpec{Name: s.Name, Dims: append([]int64(nil), s.Dims...)}
	}
	return out
}

func dimsCount(dims []int64) int {
	n := 1
	for _, d := range dims {
		if d <= 0 {
			return 0
		}
		n *= int(d)
	}
	return n
}
func (b *ORTBackend) createTensor(data []float32, dims []int64) (uintptr, *runtime.Pinner, error) {
	if len(data) != dimsCount(dims) {
		return 0, nil, fmt.Errorf("tensor data length %d does not match shape element count %d", len(data), dimsCount(dims))
	}
	if len(data) == 0 {
		return 0, nil, errors.New("empty tensor data")
	}
	// The tensor uses this memory after the call returns, so it stays pinned
	// until the caller releases the tensor.
	pin := new(runtime.Pinner)
	pin.Pin(&data[0])
	var value uintptr
	err := b.rt.api.call(ortSlotCreateTensorWithData, b.memoryInfo, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)*4), uintptr(unsafe.Pointer(&dims[0])), uintptr(len(dims)), ortTensorFloat32, uintptr(unsafe.Pointer(&value)))
	if err != nil {
		pin.Unpin()
		return 0, nil, err
	}
	return value, pin, nil
}

// execute runs the model and passes on its outputs, which are released after
// use. dims gives the shape of an input with the given number of values.
func (b *ORTBackend) execute(ctx context.Context, inputData map[string][]float32, dims func(TensorSpec, int) []int64, use func(outputs []uintptr) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	values := make([]uintptr, len(b.inputs))
	pins := make([]*runtime.Pinner, len(b.inputs))
	defer func() {
		for i, v := range values {
			if v != 0 {
				b.rt.api.release(ortSlotReleaseValue, v)
			}
			if pins[i] != nil {
				pins[i].Unpin()
			}
		}
	}()
	namePtrs := make([]*byte, len(b.inputs))
	for i, spec := range b.inputs {
		data, ok := inputData[spec.Name]
		if !ok {
			return fmt.Errorf("missing model input %s", spec.Name)
		}
		v, p, e := b.createTensor(data, dims(spec, len(data)))
		if e != nil {
			return e
		}
		values[i] = v
		pins[i] = p
		namePtrs[i] = cBytes(spec.Name)
	}
	outNames := make([]*byte, len(b.outputs))
	for i, s := range b.outputs {
		outNames[i] = cBytes(s.Name)
	}
	outValues := make([]uintptr, len(b.outputs))
	var runopts uintptr
	if err := b.rt.api.call(ortSlotCreateRunOptions, uintptr(unsafe.Pointer(&runopts))); err != nil {
		return err
	}
	defer b.rt.api.release(ortSlotReleaseRunOptions, runopts)
	if err := b.rt.api.call(ortSlotRun, b.session, runopts, uintptr(unsafe.Pointer(&namePtrs[0])), uintptr(unsafe.Pointer(&values[0])), uintptr(len(values)), uintptr(unsafe.Pointer(&outNames[0])), uintptr(len(outNames)), uintptr(unsafe.Pointer(&outValues[0]))); err != nil {
		return err
	}
	defer func() {
		for _, v := range outValues {
			if v != 0 {
				b.rt.api.release(ortSlotReleaseValue, v)
			}
		}
	}()
	return use(outValues)
}

func (b *ORTBackend) Run(ctx context.Context, inputData, outputData map[string][]float32) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	fixed := func(spec TensorSpec, _ int) []int64 { return spec.Dims }
	if err := b.execute(ctx, inputData, fixed, func(outputs []uintptr) error { return b.copyOutputs(outputs, outputData) }); err != nil {
		return err
	}
	return ctx.Err()
}

// RunSequence runs a model whose inputs are single sequences of any length. It
// returns the first output with the shape that this run gave it.
func (b *ORTBackend) RunSequence(ctx context.Context, inputs map[string][]float32) (data []float32, dims []int64, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	sequence := func(_ TensorSpec, n int) []int64 { return []int64{1, int64(n)} }
	err = b.execute(ctx, inputs, sequence, func(outputs []uintptr) error {
		var info, count, ptr uintptr
		if err := b.rt.api.call(ortSlotGetTensorTypeAndShape, outputs[0], uintptr(unsafe.Pointer(&info))); err != nil {
			return err
		}
		defer b.rt.api.release(ortSlotReleaseTensorTypeAndShape, info)
		if err := b.rt.api.call(ortSlotGetDimensionsCount, info, uintptr(unsafe.Pointer(&count))); err != nil {
			return err
		}
		if count == 0 {
			return errors.New("model output has no dimensions")
		}
		dims = make([]int64, count)
		if err := b.rt.api.call(ortSlotGetDimensions, info, uintptr(unsafe.Pointer(&dims[0])), count); err != nil {
			return err
		}
		n := dimsCount(dims)
		if n == 0 {
			return errors.New("model output is empty")
		}
		if err := b.rt.api.call(ortSlotGetTensorMutableData, outputs[0], uintptr(unsafe.Pointer(&ptr))); err != nil {
			return err
		}
		data = append([]float32(nil), unsafe.Slice((*float32)(ptrFromUintptr(ptr)), n)...)
		return nil
	})
	return data, dims, err
}

func (b *ORTBackend) copyOutputs(outValues []uintptr, outputData map[string][]float32) error {
	for i, spec := range b.outputs {
		n := dimsCount(spec.Dims)
		if n <= 0 {
			return fmt.Errorf("model output %s has invalid tensor storage", spec.Name)
		}
		dst := outputData[spec.Name]
		if cap(dst) < n {
			dst = make([]float32, n)
		} else {
			dst = dst[:n]
		}
		var ptr uintptr
		directErr := b.rt.api.call(ortSlotGetTensorMutableData, outValues[i], uintptr(unsafe.Pointer(&ptr)))
		if directErr == nil && ptr != 0 {
			copy(dst, unsafe.Slice((*float32)(ptrFromUintptr(ptr)), n))
			outputData[spec.Name] = dst
			continue
		}
		cpuValue, pin, err := b.createTensor(dst, spec.Dims)
		if err != nil {
			return err
		}
		copyErr := b.rt.api.call(ortSlotCopyTensors, b.rt.env, uintptr(unsafe.Pointer(&outValues[i])), uintptr(unsafe.Pointer(&cpuValue)), 0, 1)
		b.rt.api.release(ortSlotReleaseValue, cpuValue)
		pin.Unpin()
		if copyErr != nil {
			if directErr != nil {
				return errors.Join(directErr, copyErr)
			}
			return copyErr
		}
		outputData[spec.Name] = dst
	}
	return nil
}

func (b *ORTBackend) Close() error {
	if b == nil {
		return nil
	}
	b.rt.api.release(ortSlotReleaseSession, b.session)
	b.session = 0
	b.rt.api.release(ortSlotReleaseMemoryInfo, b.memoryInfo)
	b.memoryInfo = 0
	b.rt.api.release(ortSlotReleaseSessionOptions, b.options)
	b.options = 0
	return nil
}

func providerAllowed(provider model.ExecutionProvider) bool {
	if provider == model.ExecutionProviderCPU || provider == model.ExecutionProviderXNNPACK {
		return true
	}
	return provider == model.ExecutionProviderWebGPU && (runtime.GOOS == "windows" && runtime.GOARCH == "amd64" || runtime.GOOS == "darwin" && runtime.GOARCH == "arm64")
}
func EffectiveProvider(provider model.ExecutionProvider) model.ExecutionProvider {
	if providerAllowed(provider) {
		return provider
	}
	return model.ExecutionProviderCPU
}

// ONNX Runtime initialization is process-final in the same way as the Rust
// implementation: after one library has been committed, loading a different
// path in-process is rejected. Activation of a replacement therefore happens
// across process restart.
var ortProcessState struct {
	sync.Mutex
	committedPath string
	runtime       *ortRuntime
	webgpuPath    string // the registered plugin
	webgpuErr     error  // why the last registration failed
}

// loadedGPUFiles returns the engine and the WebGPU plugin that this process uses.
func loadedGPUFiles() (runtimePath, pluginPath string) {
	ortProcessState.Lock()
	defer ortProcessState.Unlock()
	return ortProcessState.committedPath, ortProcessState.webgpuPath
}

func webgpuRegistrationError() error {
	ortProcessState.Lock()
	defer ortProcessState.Unlock()
	return ortProcessState.webgpuErr
}

func committedRuntimePath() string {
	ortProcessState.Lock()
	defer ortProcessState.Unlock()
	return ortProcessState.committedPath
}

type BackendFactory func(ctx context.Context, modelPath string, provider model.ExecutionProvider) (InferenceBackend, error)

func commitORTRuntime(path string, provider model.ExecutionProvider, webgpuPath string) (*ortRuntime, error) {
	ortProcessState.Lock()
	defer ortProcessState.Unlock()
	if ortProcessState.runtime != nil {
		if ortProcessState.committedPath != path {
			return nil, fmt.Errorf("ONNX Runtime is process-committed to %s; restart required for %s", ortProcessState.committedPath, path)
		}
		registerWebGPU(provider, webgpuPath)
		return ortProcessState.runtime, nil
	}
	rt, err := loadORTRuntime(path)
	if err != nil {
		return nil, err
	}
	ortProcessState.committedPath = path
	ortProcessState.runtime = rt
	registerWebGPU(provider, webgpuPath)
	return rt, nil
}

// registerWebGPU makes WebGPU available to new sessions, also when it is chosen
// after the engine loaded. The caller holds ortProcessState.
func registerWebGPU(provider model.ExecutionProvider, path string) {
	if provider != model.ExecutionProviderWebGPU || ortProcessState.webgpuPath != "" {
		return
	}
	if path == "" {
		ortProcessState.webgpuErr = errors.New("WebGPU plugin is not installed")
		return
	}
	if err := ortProcessState.runtime.registerEP("WebGPU", path); err != nil {
		ortProcessState.webgpuErr = fmt.Errorf("load WebGPU plugin: %w", err)
		return
	}
	ortProcessState.webgpuPath, ortProcessState.webgpuErr = path, nil
}

var ErrNoRuntime = errors.New("ONNX Runtime is not installed")

func defaultBackendFactory(appDataDir string) BackendFactory {
	return func(ctx context.Context, modelPath string, provider model.ExecutionProvider) (InferenceBackend, error) {
		active := readActiveRuntime(appDataDir)
		path, webgpuPath := "", ""
		if active != nil {
			path, webgpuPath = active.libraryPath(appDataDir), active.webgpuPath(appDataDir)
		}
		if committed := committedRuntimePath(); committed != "" {
			path = committed
		}
		if path == "" {
			return nil, ErrNoRuntime
		}
		effective := EffectiveProvider(provider)
		rt, err := commitORTRuntime(path, effective, webgpuPath)
		if err != nil {
			return nil, err
		}
		if effective != model.ExecutionProviderWebGPU {
			return newInferenceBackend(rt, modelPath, effective, "")
		}
		if err = webgpuRegistrationError(); err == nil {
			var b InferenceBackend
			if b, err = newInferenceBackend(rt, modelPath, effective, ""); err == nil {
				return b, nil
			}
		}
		reason := err.Error()
		if b, err := newInferenceBackend(rt, modelPath, model.ExecutionProviderXNNPACK, reason); err == nil {
			return b, nil
		}
		return newInferenceBackend(rt, modelPath, model.ExecutionProviderCPU, reason)
	}
}

func newInferenceBackend(rt *ortRuntime, modelPath string, provider model.ExecutionProvider, fallback string) (InferenceBackend, error) {
	b, err := newORTBackend(rt, modelPath, provider)
	if err != nil {
		return nil, err
	}
	b.fallback = fallback
	return b, nil
}
