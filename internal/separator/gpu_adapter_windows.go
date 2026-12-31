//go:build windows

package separator

import (
	"errors"
	"fmt"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procCreateDXGIFactory2 = windows.NewLazySystemDLL("dxgi.dll").NewProc("CreateDXGIFactory2")
	iidDXGIFactory6        = windows.GUID{Data1: 0xc1b6694f, Data2: 0xff09, Data3: 0x44a9, Data4: [8]byte{0xb0, 0x3c, 0x77, 0x90, 0x0a, 0x0a, 0x1d, 0x17}}
	iidDXGIAdapter1        = windows.GUID{Data1: 0x29038f61, Data2: 0x3839, Data3: 0x4626, Data4: [8]byte{0x91, 0xfd, 0x08, 0x68, 0x79, 0x01, 0x1a, 0x05}}
	iidDXGIDevice          = windows.GUID{Data1: 0x54ec77fa, Data2: 0x1377, Data3: 0x44e6, Data4: [8]byte{0x8c, 0x32, 0x88, 0xfd, 0x5f, 0x44, 0xc8, 0x4c}}
)

// Method indexes from the COM interfaces in dxgi1_6.h.
const (
	comRelease                      = 2
	dxgiAdapterCheckInterface       = 9
	dxgiAdapterGetDesc1             = 10
	dxgiFactoryEnumAdapterByGPUPref = 29

	dxgiPreferHighPerformance = 2
	dxgiAdapterSoftware       = 2
	dxgiErrorNotFound         = 0x887A0002
)

type dxgiAdapterDesc1 struct {
	Description                                   [128]uint16
	VendorID, DeviceID, SubSysID, Revision        uint32
	DedicatedVideo, DedicatedSystem, SharedSystem uintptr
	LUID                                          windows.LUID
	Flags                                         uint32
}

type comObject struct{ vtable *[32]uintptr }

//go:uintptrescapes
func (o *comObject) call(method int, args ...uintptr) error {
	hr, _, _ := syscall.SyscallN(o.vtable[method], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	if int32(hr) < 0 {
		return syscall.Errno(uint32(hr))
	}
	return nil
}

// release ignores the result, which is a count and not an HRESULT.
func (o *comObject) release() { _ = o.call(comRelease) }

type dxgiAdapter struct {
	name     string
	software bool
}

// dxgiAdapters lists the adapters that are present, in the high-performance
// order that WebGPU chooses from.
func dxgiAdapters() ([]dxgiAdapter, error) {
	if err := procCreateDXGIFactory2.Find(); err != nil {
		return nil, err
	}
	var factory *comObject
	if hr, _, _ := procCreateDXGIFactory2.Call(0, uintptr(unsafe.Pointer(&iidDXGIFactory6)), uintptr(unsafe.Pointer(&factory))); int32(hr) < 0 {
		return nil, syscall.Errno(uint32(hr))
	}
	defer factory.release()
	var adapters []dxgiAdapter
	for i := uintptr(0); ; i++ {
		var adapter *comObject
		err := factory.call(dxgiFactoryEnumAdapterByGPUPref, i, dxgiPreferHighPerformance, uintptr(unsafe.Pointer(&iidDXGIAdapter1)), uintptr(unsafe.Pointer(&adapter)))
		if errors.Is(err, syscall.Errno(dxgiErrorNotFound)) {
			return adapters, nil
		}
		if err != nil {
			return nil, err
		}
		described, err := describeDXGIAdapter(adapter)
		adapter.release()
		if err != nil {
			return nil, err
		}
		adapters = append(adapters, described)
	}
}

func describeDXGIAdapter(adapter *comObject) (dxgiAdapter, error) {
	var desc dxgiAdapterDesc1
	if err := adapter.call(dxgiAdapterGetDesc1, uintptr(unsafe.Pointer(&desc))); err != nil {
		return dxgiAdapter{}, err
	}
	software := desc.Flags&dxgiAdapterSoftware != 0
	var driver int64
	if err := adapter.call(dxgiAdapterCheckInterface, uintptr(unsafe.Pointer(&iidDXGIDevice)), uintptr(unsafe.Pointer(&driver))); err != nil && !software {
		return dxgiAdapter{}, err
	}
	return dxgiAdapter{
		name:     fmt.Sprintf("%s [%04x:%04x] %d.%d.%d.%d", windows.UTF16ToString(desc.Description[:]), desc.VendorID, desc.DeviceID, driver>>48&0xffff, driver>>32&0xffff, driver>>16&0xffff, driver&0xffff),
		software: software,
	}, nil
}

// gpuAdapter names every GPU with its driver, in order. Which of them WebGPU
// uses can only change together with this list.
func gpuAdapter() (string, error) {
	adapters, err := dxgiAdapters()
	if err != nil {
		return "", err
	}
	var names []string
	for _, adapter := range adapters {
		if !adapter.software {
			names = append(names, adapter.name)
		}
	}
	if len(names) == 0 {
		return "", errors.New("no hardware adapter")
	}
	return strings.Join(names, " / "), nil
}
