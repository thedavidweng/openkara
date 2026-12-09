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

// ORT vtable slot indexes for onnxruntime_c_api.h v1.32. ORT only appends
// entries, so these indexes are stable for API levels 24 through 32.
const (
	ortSlotGetErrorMessage             = 2
	ortSlotCreateEnv                   = 3
	ortSlotCreateSession               = 7
	ortSlotRun                         = 9
	ortSlotCreateSessionOptions        = 10
	ortSlotSetGraphOptimization        = 23
	ortSlotSetIntraOpThreads           = 24
	ortSlotSetInterOpThreads           = 25
	ortSlotSessionGetInputCount        = 30
	ortSlotSessionGetOutputCount       = 31
	ortSlotSessionGetInputTypeInfo     = 33
	ortSlotSessionGetOutputTypeInfo    = 34
	ortSlotSessionGetInputName         = 36
	ortSlotSessionGetOutputName        = 37
	ortSlotCreateRunOptions            = 39
	ortSlotCreateTensorWithData        = 49
	ortSlotGetTensorMutableData        = 51
	ortSlotCastTypeInfoToTensorInfo    = 55
	ortSlotGetTensorElementType        = 60
	ortSlotGetDimensionsCount          = 61
	ortSlotGetDimensions               = 62
	ortSlotCreateCPUMemoryInfo         = 69
	ortSlotAllocatorFree               = 76
	ortSlotGetAllocatorDefault         = 78
	ortSlotReleaseEnv                  = 92
	ortSlotReleaseStatus               = 93
	ortSlotReleaseMemoryInfo           = 94
	ortSlotReleaseSession              = 95
	ortSlotReleaseValue                = 96
	ortSlotReleaseRunOptions           = 97
	ortSlotReleaseTypeInfo             = 98
	ortSlotReleaseSessionOptions       = 100
	ortSlotAddSessionConfigEntry       = 130
	ortSlotSessionOptionsAppendEP      = 216
	ortSlotRegisterExecutionProvider   = 301
	ortSlotGetEPDevices                = 303
	ortSlotSessionOptionsAppendEPV2    = 304
	ortSlotSetEPSelectionPolicy        = 305
	ortSlotEPDeviceEPName              = 312
	ortSlotSessionGetEPAssignmentInfo  = 407
	ortSlotEPAssignedSubgraphGetEPName = 408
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
	return unsafe.String((*byte)(ptrFromUintptr(ptr)), strlen(ptr))
}
func strlen(ptr uintptr) int {
	n := 0
	for *(*byte)(ptrAddUintptr(ptr, uintptr(n))) != 0 {
		n++
	}
	return n
}
func cBytes(s string) ([]byte, *byte) {
	b := append([]byte(s), 0)
	return b, (*byte)(unsafe.Pointer(&b[0]))
}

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
	library    uintptr
	api        ortAPI
	env        uintptr
	version    string
	apiVersion uint32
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
	var table uintptr
	var used uint32
	for v := uint32(32); v >= 24; v-- {
		table, _, _ = purego.SyscallN(getAPI, uintptr(v))
		if table != 0 {
			used = v
			break
		}
	}
	if table == 0 {
		_ = closeNativeLibrary(h)
		return nil, fmt.Errorf("ONNX Runtime does not expose C API 24 or newer")
	}
	rt := &ortRuntime{library: h, api: ortAPI{table: table}, version: version, apiVersion: used}
	logbytes, logptr := cBytes("openkara")
	if err := rt.api.call(ortSlotCreateEnv, 1, uintptr(unsafe.Pointer(logptr)), uintptr(unsafe.Pointer(&rt.env))); err != nil {
		_ = closeNativeLibrary(h)
		return nil, err
	}
	runtime.KeepAlive(logbytes)
	return rt, nil
}
func (r *ortRuntime) registerEP(name, path string) error {
	nb, np := cBytes(name)
	pp, keep := ortPathPointer(path)
	err := r.api.call(ortSlotRegisterExecutionProvider, r.env, uintptr(unsafe.Pointer(np)), uintptr(pp))
	runtime.KeepAlive(nb)
	runtime.KeepAlive(keep)
	return err
}

type TensorSpec struct {
	Name string
	Dims []int64
}
type InferenceBackend interface {
	TensorSpecs() (inputs, outputs []TensorSpec)
	Run(ctx context.Context, inputs map[string][]float32) (map[string][]float32, error)
	Close() error
}

type ORTBackend struct {
	rt                                      *ortRuntime
	session, options, memoryInfo, allocator uintptr
	inputs, outputs                         []TensorSpec
	mu                                      sync.Mutex
	assigned                                []string
}

func (b *ORTBackend) AssignedProviders() []string { return append([]string(nil), b.assigned...) }

func newORTBackend(rt *ortRuntime, modelPath string, provider model.ExecutionProvider) (*ORTBackend, error) {
	b := &ORTBackend{rt: rt}
	var err error
	defer func() {
		if err != nil {
			_ = b.Close()
		}
	}()
	if er := rt.api.call(ortSlotCreateSessionOptions, uintptr(unsafe.Pointer(&b.options))); er != nil {
		err = er
		return nil, err
	}
	if er := rt.api.call(ortSlotSetEPSelectionPolicy, b.options, ortEPPreferCPU); er != nil {
		err = er
		return nil, err
	}
	threads := ortIntraOpThreads()
	_ = rt.api.call(ortSlotSetIntraOpThreads, b.options, uintptr(threads))
	_ = rt.api.call(ortSlotSetInterOpThreads, b.options, 1)
	_ = rt.api.call(ortSlotSetGraphOptimization, b.options, 3)
	if er := addConfigEntry(rt, b.options, "session.record_ep_graph_assignment_info", "1"); er != nil {
		err = er
		return nil, err
	}
	if provider == model.ExecutionProviderXNNPACK {
		if er := appendXNNPACK(rt, b.options, threads); er != nil {
			err = er
			return nil, err
		}
	} else if provider == model.ExecutionProviderWebGPU {
		if er := appendWebGPU(rt, b.options); er != nil {
			err = er
			return nil, err
		}
	}
	mp, keep := ortPathPointer(modelPath)
	if er := rt.api.call(ortSlotCreateSession, rt.env, uintptr(mp), b.options, uintptr(unsafe.Pointer(&b.session))); er != nil {
		runtime.KeepAlive(keep)
		err = er
		return nil, err
	}
	runtime.KeepAlive(keep)
	if er := rt.api.call(ortSlotGetAllocatorDefault, uintptr(unsafe.Pointer(&b.allocator))); er != nil {
		err = er
		return nil, err
	}
	if er := rt.api.call(ortSlotCreateCPUMemoryInfo, ortDeviceAllocator, ortMemTypeDefault, uintptr(unsafe.Pointer(&b.memoryInfo))); er != nil {
		err = er
		return nil, err
	}
	var ier error
	if b.inputs, ier = b.ioSpecs(true); ier != nil {
		err = ier
		return nil, err
	}
	if b.outputs, ier = b.ioSpecs(false); ier != nil {
		err = ier
		return nil, err
	}
	b.assigned = b.assignedProviders()
	return b, nil
}

func addConfigEntry(rt *ortRuntime, opts uintptr, k, v string) error {
	kb, kp := cBytes(k)
	vb, vp := cBytes(v)
	err := rt.api.call(ortSlotAddSessionConfigEntry, opts, uintptr(unsafe.Pointer(kp)), uintptr(unsafe.Pointer(vp)))
	runtime.KeepAlive(kb)
	runtime.KeepAlive(vb)
	return err
}
func appendXNNPACK(rt *ortRuntime, opts uintptr, threads int) error {
	nameb, name := cBytes("XNNPACK")
	kb, k0 := cBytes("XnnpackExecutionProvider.num_threads")
	vb, v0 := cBytes(fmt.Sprint(threads))
	keys := []*byte{k0}
	vals := []*byte{v0}
	err := rt.api.call(ortSlotSessionOptionsAppendEP, opts, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&keys[0])), uintptr(unsafe.Pointer(&vals[0])), 1)
	runtime.KeepAlive(nameb)
	runtime.KeepAlive(kb)
	runtime.KeepAlive(vb)
	runtime.KeepAlive(keys)
	runtime.KeepAlive(vals)
	return err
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
	arr := []uintptr{chosen}
	kb, k0 := cBytes("WebGpuExecutionProvider.powerPreference")
	vb, v0 := cBytes("high-performance")
	keys := []*byte{k0}
	vals := []*byte{v0}
	if runtime.GOOS == "windows" {
		kb2, k1 := cBytes("WebGpuExecutionProvider.dawnBackendType")
		vb2, v1 := cBytes("D3D12")
		keys = append(keys, k1)
		vals = append(vals, v1)
		defer runtime.KeepAlive(kb2)
		defer runtime.KeepAlive(vb2)
	}
	err := rt.api.call(ortSlotSessionOptionsAppendEPV2, opts, rt.env, uintptr(unsafe.Pointer(&arr[0])), 1, uintptr(unsafe.Pointer(&keys[0])), uintptr(unsafe.Pointer(&vals[0])), uintptr(len(keys)))
	runtime.KeepAlive(kb)
	runtime.KeepAlive(vb)
	runtime.KeepAlive(keys)
	runtime.KeepAlive(vals)
	runtime.KeepAlive(arr)
	return err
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
	pin := new(runtime.Pinner)
	pin.Pin(&data[0])
	pin.Pin(&dims[0])
	var value uintptr
	err := b.rt.api.call(ortSlotCreateTensorWithData, b.memoryInfo, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)*4), uintptr(unsafe.Pointer(&dims[0])), uintptr(len(dims)), ortTensorFloat32, uintptr(unsafe.Pointer(&value)))
	if err != nil {
		pin.Unpin()
		return 0, nil, err
	}
	return value, pin, nil
}

func (b *ORTBackend) Run(ctx context.Context, inputData map[string][]float32) (map[string][]float32, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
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
	nameBytes := make([][]byte, len(b.inputs))
	for i, spec := range b.inputs {
		data, ok := inputData[spec.Name]
		if !ok {
			return nil, fmt.Errorf("missing model input %s", spec.Name)
		}
		v, p, e := b.createTensor(data, spec.Dims)
		if e != nil {
			return nil, e
		}
		values[i] = v
		pins[i] = p
		nameBytes[i], namePtrs[i] = cBytes(spec.Name)
	}
	outNames := make([]*byte, len(b.outputs))
	outNameBytes := make([][]byte, len(b.outputs))
	for i, s := range b.outputs {
		outNameBytes[i], outNames[i] = cBytes(s.Name)
	}
	outValues := make([]uintptr, len(b.outputs))
	var runopts uintptr
	if err := b.rt.api.call(ortSlotCreateRunOptions, uintptr(unsafe.Pointer(&runopts))); err != nil {
		return nil, err
	}
	defer b.rt.api.release(ortSlotReleaseRunOptions, runopts)
	err := b.rt.api.call(ortSlotRun, b.session, runopts, uintptr(unsafe.Pointer(&namePtrs[0])), uintptr(unsafe.Pointer(&values[0])), uintptr(len(values)), uintptr(unsafe.Pointer(&outNames[0])), uintptr(len(outNames)), uintptr(unsafe.Pointer(&outValues[0])))
	runtime.KeepAlive(nameBytes)
	runtime.KeepAlive(outNameBytes)
	runtime.KeepAlive(namePtrs)
	runtime.KeepAlive(outNames)
	runtime.KeepAlive(values)
	runtime.KeepAlive(outValues)
	if err != nil {
		return nil, err
	}
	defer func() {
		for _, v := range outValues {
			if v != 0 {
				b.rt.api.release(ortSlotReleaseValue, v)
			}
		}
	}()
	result := make(map[string][]float32, len(b.outputs))
	for i, spec := range b.outputs {
		n := dimsCount(spec.Dims)
		var ptr uintptr
		if err := b.rt.api.call(ortSlotGetTensorMutableData, outValues[i], uintptr(unsafe.Pointer(&ptr))); err != nil {
			return nil, err
		}
		if ptr == 0 || n <= 0 {
			return nil, fmt.Errorf("model output %s has invalid tensor storage", spec.Name)
		}
		src := unsafe.Slice((*float32)(ptrFromUintptr(ptr)), n)
		dst := make([]float32, n)
		copy(dst, src)
		result[spec.Name] = dst
	}
	return result, ctx.Err()
}

func (b *ORTBackend) assignedProviders() []string {
	// API levels before the diagnostic addition do not expose these slots. CPU
	// fallback is valid regardless; XNNPACK/WebGPU creation itself has already
	// failed loudly when the provider was unavailable.
	if b.rt.api.slot(ortSlotSessionGetEPAssignmentInfo) == 0 || b.rt.api.slot(ortSlotEPAssignedSubgraphGetEPName) == 0 {
		return nil
	}
	var arr uintptr
	var count uintptr
	if b.rt.api.call(ortSlotSessionGetEPAssignmentInfo, b.session, uintptr(unsafe.Pointer(&arr)), uintptr(unsafe.Pointer(&count))) != nil {
		return nil
	}
	out := []string{}
	for i := uintptr(0); i < count; i++ {
		sub := *(*uintptr)(ptrAddUintptr(arr, i*unsafe.Sizeof(uintptr(0))))
		var p uintptr
		if b.rt.api.call(ortSlotEPAssignedSubgraphGetEPName, sub, uintptr(unsafe.Pointer(&p))) == nil {
			name := cString(p)
			found := false
			for _, x := range out {
				found = found || x == name
			}
			if !found {
				out = append(out, name)
			}
		}
	}
	return out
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
// across process restart, which is what slots.json models.
var ortProcessState struct {
	sync.Mutex
	committedPath  string
	runtime        *ortRuntime
	provider       model.ExecutionProvider
	backendFactory BackendFactory
}

type BackendFactory func(ctx context.Context, modelPath string, provider model.ExecutionProvider) (InferenceBackend, error)

func commitORTRuntime(path string, provider model.ExecutionProvider) (*ortRuntime, error) {
	ortProcessState.Lock()
	defer ortProcessState.Unlock()
	if ortProcessState.runtime != nil {
		if ortProcessState.committedPath != path {
			return nil, fmt.Errorf("ONNX Runtime is process-committed to %s; restart required for %s", ortProcessState.committedPath, path)
		}
		return ortProcessState.runtime, nil
	}
	rt, err := loadORTRuntime(path)
	if err != nil {
		return nil, err
	}
	if provider == model.ExecutionProviderWebGPU {
		if err := registerWebGPUPlugin(rt, path); err != nil {
			return nil, err
		}
	}
	ortProcessState.committedPath = path
	ortProcessState.runtime = rt
	ortProcessState.provider = provider
	return rt, nil
}
func defaultBackendFactory(appDataDir string) BackendFactory {
	return func(ctx context.Context, modelPath string, provider model.ExecutionProvider) (InferenceBackend, error) {
		plan, err := BeginStartup(appDataDir)
		if err != nil {
			return nil, err
		}
		if plan == nil {
			return nil, ErrNoRuntime
		}
		rt, err := commitORTRuntime(plan.LibraryPath, EffectiveProvider(provider))
		if err != nil {
			return nil, err
		}
		effective := EffectiveProvider(provider)
		b, err := newORTBackend(rt, modelPath, effective)
		if err == nil && effective == model.ExecutionProviderWebGPU && !assignedWebGPU(b) {
			_ = b.Close()
			err = fmt.Errorf("WebGPU execution provider was not assigned to the model graph")
		}
		if err != nil && effective == model.ExecutionProviderWebGPU {
			for _, fallback := range []model.ExecutionProvider{model.ExecutionProviderXNNPACK, model.ExecutionProviderCPU} {
				b, err = newORTBackend(rt, modelPath, fallback)
				if err == nil {
					break
				}
			}
		}
		if err != nil {
			return nil, err
		}
		if plan.ProvingCandidate {
			_ = FinishActivationSuccess(appDataDir)
		}
		return b, nil
	}
}
