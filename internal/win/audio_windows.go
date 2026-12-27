//go:build windows

package win

import (
	"fmt"
	"math"
	"runtime"
	"syscall"
	"unsafe"

	"github.com/go-ole/go-ole"
)

var (
	clsidMMDeviceEnumerator = ole.NewGUID("{BCDE0395-E52F-467C-8E3D-C4579291692E}")
	iidIMMDeviceEnumerator  = ole.NewGUID("{A95664D2-9614-4F35-A746-DE8DB63617E6}")
	iidIAudioEndpointVolume = ole.NewGUID("{5CDF2C82-841E-4546-9722-0CF74078229A}")
)

type audioReq struct {
	fn func(ep *iAudioEndpointVolume) error
	ch chan error
}

type audioManager struct {
	reqCh chan audioReq
}

func newAudioManager() *audioManager {
	m := &audioManager{
		reqCh: make(chan audioReq, 16),
	}
	go m.loop()
	return m
}

func (m *audioManager) loop() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	_ = ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED)
	defer ole.CoUninitialize()

	for req := range m.reqCh {
		ep, cleanup, err := getDefaultEndpointVolume()
		if err != nil {
			req.ch <- err
			continue
		}
		err = req.fn(ep)
		cleanup()
		req.ch <- err
	}
}

func (m *audioManager) do(fn func(ep *iAudioEndpointVolume) error) error {
	ch := make(chan error, 1)
	m.reqCh <- audioReq{fn: fn, ch: ch}
	return <-ch
}

func (m *audioManager) Get() (AudioState, error) {
	var state AudioState
	err := m.do(func(ep *iAudioEndpointVolume) error {
		lvl, err := ep.getMasterVolumeScalar()
		if err != nil {
			return err
		}
		muted, err := ep.getMute()
		if err != nil {
			return err
		}
		state.Volume = int(math.Round(float64(lvl) * 100))
		state.Muted = muted
		return nil
	})
	return state, err
}

func (m *audioManager) SetVolume(level int) error {
	if level < 0 {
		level = 0
	}
	if level > 100 {
		level = 100
	}
	scalar := float32(level) / 100.0
	return m.do(func(ep *iAudioEndpointVolume) error {
		return ep.setMasterVolumeScalar(scalar)
	})
}

func (m *audioManager) SetMute(muted bool) error {
	return m.do(func(ep *iAudioEndpointVolume) error {
		return ep.setMute(muted)
	})
}

type comObject struct {
	vtbl *comVtbl
}

type comVtbl struct {
	QueryInterface uintptr
	AddRef         uintptr
	Release        uintptr
	methods        [24]uintptr
}

func (o *comObject) release() {
	if o != nil {
		_, _, _ = syscall.SyscallN(o.vtbl.Release, uintptr(unsafe.Pointer(o)))
	}
}

type iAudioEndpointVolume struct {
	obj *comObject
}

func (ep *iAudioEndpointVolume) setMasterVolumeScalar(level float32) error {
	// IAudioEndpointVolume::SetMasterVolumeLevelScalar is vtable index 7 (methods[4])
	hr, _, _ := syscall.SyscallN(
		ep.obj.vtbl.methods[4],
		uintptr(unsafe.Pointer(ep.obj)),
		uintptr(math.Float32bits(level)),
		0,
	)
	if int32(hr) < 0 {
		return fmt.Errorf("SetMasterVolumeLevelScalar HRESULT 0x%08x", uint32(hr))
	}
	return nil
}

func (ep *iAudioEndpointVolume) getMasterVolumeScalar() (float32, error) {
	// IAudioEndpointVolume::GetMasterVolumeLevelScalar is vtable index 9 (methods[6])
	var level float32
	hr, _, _ := syscall.SyscallN(
		ep.obj.vtbl.methods[6],
		uintptr(unsafe.Pointer(ep.obj)),
		uintptr(unsafe.Pointer(&level)),
	)
	if int32(hr) < 0 {
		return 0, fmt.Errorf("GetMasterVolumeLevelScalar HRESULT 0x%08x", uint32(hr))
	}
	return level, nil
}

func (ep *iAudioEndpointVolume) setMute(muted bool) error {
	// IAudioEndpointVolume::SetMute is vtable index 14 (methods[11])
	var b int32
	if muted {
		b = 1
	}
	hr, _, _ := syscall.SyscallN(
		ep.obj.vtbl.methods[11],
		uintptr(unsafe.Pointer(ep.obj)),
		uintptr(b),
		0,
	)
	if int32(hr) < 0 {
		return fmt.Errorf("SetMute HRESULT 0x%08x", uint32(hr))
	}
	return nil
}

func (ep *iAudioEndpointVolume) getMute() (bool, error) {
	// IAudioEndpointVolume::GetMute is vtable index 15 (methods[12])
	var b int32
	hr, _, _ := syscall.SyscallN(
		ep.obj.vtbl.methods[12],
		uintptr(unsafe.Pointer(ep.obj)),
		uintptr(unsafe.Pointer(&b)),
	)
	if int32(hr) < 0 {
		return false, fmt.Errorf("GetMute HRESULT 0x%08x", uint32(hr))
	}
	return b != 0, nil
}

func getDefaultEndpointVolume() (*iAudioEndpointVolume, func(), error) {
	unk, err := ole.CreateInstance(clsidMMDeviceEnumerator, iidIMMDeviceEnumerator)
	if err != nil {
		return nil, nil, fmt.Errorf("CoCreateInstance MMDeviceEnumerator: %w", err)
	}
	enumObj := (*comObject)(unsafe.Pointer(unk))

	// IMMDeviceEnumerator::GetDefaultAudioEndpoint is vtable index 4 (methods[1])
	var devObj *comObject
	hr, _, _ := syscall.SyscallN(
		enumObj.vtbl.methods[1],
		uintptr(unsafe.Pointer(enumObj)),
		0, // eRender
		0, // eConsole
		uintptr(unsafe.Pointer(&devObj)),
	)
	if int32(hr) < 0 || devObj == nil {
		enumObj.release()
		return nil, nil, fmt.Errorf("GetDefaultAudioEndpoint HRESULT 0x%08x", uint32(hr))
	}

	// IMMDevice::Activate is vtable index 3 (methods[0])
	var epObj *comObject
	hr, _, _ = syscall.SyscallN(
		devObj.vtbl.methods[0],
		uintptr(unsafe.Pointer(devObj)),
		uintptr(unsafe.Pointer(iidIAudioEndpointVolume)),
		23, // CLSCTX_ALL
		0,
		uintptr(unsafe.Pointer(&epObj)),
	)
	if int32(hr) < 0 || epObj == nil {
		devObj.release()
		enumObj.release()
		return nil, nil, fmt.Errorf("IMMDevice::Activate HRESULT 0x%08x", uint32(hr))
	}

	cleanup := func() {
		epObj.release()
		devObj.release()
		enumObj.release()
	}
	return &iAudioEndpointVolume{obj: epObj}, cleanup, nil
}
