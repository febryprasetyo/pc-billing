//go:build windows

package win

import (
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

const (
	wsPopup         = 0x80000000
	wsVisible       = 0x10000000
	wsExTopmost     = 0x00000008
	wsExToolWindow  = 0x00000080
	smCxScreen      = 0
	smCyScreen      = 1
	wmDestroy       = 0x0002
	wmPaint         = 0x000F
	wmClose         = 0x0010
	wmAppClose      = 0x8001
	dtCenter        = 0x00000001
	dtSingleLine    = 0x00000020
	dtNoPrefix      = 0x00000800
	srcCopy         = 0x00CC0020
	transparentMode = 1
)

var (
	modGdi32             = syscall.NewLazyDLL("gdi32.dll")
	procRegisterClassExW = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW  = modUser32.NewProc("CreateWindowExW")
	procDestroyWindow    = modUser32.NewProc("DestroyWindow")
	procPostMessageW     = modUser32.NewProc("PostMessageW")
	procGetMessageW      = modUser32.NewProc("GetMessageW")
	procTranslateMessage = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW = modUser32.NewProc("DispatchMessageW")
	procDefWindowProcW   = modUser32.NewProc("DefWindowProcW")
	procPostQuitMessage  = modUser32.NewProc("PostQuitMessage")
	procGetSystemMetrics = modUser32.NewProc("GetSystemMetrics")
	procBeginPaint       = modUser32.NewProc("BeginPaint")
	procEndPaint         = modUser32.NewProc("EndPaint")
	procDrawTextW        = modUser32.NewProc("DrawTextW")
	procGetModuleHandleW = modKernel32.NewProc("GetModuleHandleW")
	procCreateSolidBrush = modGdi32.NewProc("CreateSolidBrush")
	procCreateFontW      = modGdi32.NewProc("CreateFontW")
	procSelectObject     = modGdi32.NewProc("SelectObject")
	procDeleteObject     = modGdi32.NewProc("DeleteObject")
	procSetTextColor     = modGdi32.NewProc("SetTextColor")
	procStretchDIBits    = modGdi32.NewProc("StretchDIBits")
	procSetBkMode        = modGdi32.NewProc("SetBkMode")
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type rect struct {
	left, top, right, bottom int32
}

type paintStruct struct {
	hdc         uintptr
	fErase      int32
	rcPaint     rect
	fRestore    int32
	fIncUpdate  int32
	rgbReserved [32]byte
}

type msgStruct struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      struct{ x, y int32 }
}

type bitmapInfoHeader struct {
	size          uint32
	width         int32
	height        int32
	planes        uint16
	bitCount      uint16
	compression   uint32
	sizeImage     uint32
	xPelsPerMeter int32
	yPelsPerMeter int32
	clrUsed       uint32
	clrImportant  uint32
	colors        [4]byte
}

// paintLockScreen draws the whole lock screen: the picture first, then its text.
func paintLockScreen(hdc uintptr, s *lockScreen) {
	bi := bitmapInfoHeader{size: 40, width: int32(s.w), height: -int32(s.h), planes: 1, bitCount: 32}
	procStretchDIBits.Call(hdc, 0, 0, uintptr(s.w), uintptr(s.h), 0, 0, uintptr(s.w), uintptr(s.h),
		uintptr(unsafe.Pointer(&s.bgra[0])), uintptr(unsafe.Pointer(&bi)), 0, srcCopy)
	procSetBkMode.Call(hdc, transparentMode)
	procSetTextColor.Call(hdc, 0x00FFFFFF)
	for _, t := range s.lines {
		face, _ := syscall.UTF16PtrFromString(t.face)
		font, _, _ := procCreateFontW.Call(uintptr(uint32(-int32(t.size))), 0, 0, 0, 400, 0, 0, 0, 0, 0, 0, 4, 0,
			uintptr(unsafe.Pointer(face)))
		old, _, _ := procSelectObject.Call(hdc, font)
		txt, _ := syscall.UTF16PtrFromString(t.text)
		box := rect{0, int32(t.top), int32(s.w), int32(t.top + 2*t.size)}
		procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(txt)), ^uintptr(0), uintptr(unsafe.Pointer(&box)), dtCenter|dtSingleLine|dtNoPrefix)
		procSelectObject.Call(hdc, old)
		procDeleteObject.Call(font)
	}
}

type overlayManager struct {
	mu     sync.Mutex
	hwnd   uintptr
	locked bool
}

func newOverlayManager() *overlayManager {
	return &overlayManager{}
}

func (o *overlayManager) IsLocked() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.locked
}

func (o *overlayManager) Show() error {
	o.mu.Lock()
	if o.locked {
		o.mu.Unlock()
		return nil
	}
	o.locked = true
	o.mu.Unlock()

	ready := make(chan error, 1)
	go o.runWindow(ready)
	return <-ready
}

func (o *overlayManager) Hide() error {
	o.mu.Lock()
	hwnd := o.hwnd
	o.locked = false
	o.hwnd = 0
	o.mu.Unlock()

	if hwnd != 0 {
		procPostMessageW.Call(hwnd, wmAppClose, 0, 0)
	}
	return nil
}

func (o *overlayManager) runWindow(ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hInst, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString("PCBillingLockOverlay")
	title, _ := syscall.UTF16PtrFromString("PC Terkunci")
	bgBrush, _, _ := procCreateSolidBrush.Call(0x005C2809) // dark aurora blue, BGR
	defer procDeleteObject.Call(bgBrush)

	w, _, _ := procGetSystemMetrics.Call(smCxScreen)
	h, _, _ := procGetSystemMetrics.Call(smCyScreen)
	screen := newLockScreen(int(w), int(h))

	wndProc := syscall.NewCallback(func(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
		switch msg {
		case wmClose:
			// Ignore Alt+F4 while locked; only unlock from HP closes it.
			return 0
		case wmAppClose:
			procDestroyWindow.Call(hwnd)
			return 0
		case wmPaint:
			var ps paintStruct
			hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
			paintLockScreen(hdc, screen)
			procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
			return 0
		case wmDestroy:
			procPostQuitMessage.Call(0)
			return 0
		}
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	})

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   wndProc,
		hInstance:     hInst,
		hbrBackground: bgBrush,
		lpszClassName: className,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, err := procCreateWindowExW.Call(
		wsExTopmost|wsExToolWindow,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		wsPopup|wsVisible,
		0, 0, w, h,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		o.mu.Lock()
		o.locked = false
		o.mu.Unlock()
		ready <- fmt.Errorf("CreateWindowExW gagal: %w", err)
		return
	}

	o.mu.Lock()
	o.hwnd = hwnd
	o.mu.Unlock()
	ready <- nil

	var m msgStruct
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}
