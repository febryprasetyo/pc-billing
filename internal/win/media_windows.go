//go:build windows

package win

import (
	"fmt"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	inputKeyboard    = 1
	keyeventfKeyUp   = 0x0002
	vkMediaPlayPause = 0xB3
	vkF              = 0x46
	swRestore        = 9
)

var (
	procEnumWindows              = modUser32.NewProc("EnumWindows")
	procIsWindowVisible          = modUser32.NewProc("IsWindowVisible")
	procGetWindowTextW           = modUser32.NewProc("GetWindowTextW")
	procSetForegroundWindow      = modUser32.NewProc("SetForegroundWindow")
	procShowWindow               = modUser32.NewProc("ShowWindow")
	procGetForegroundWindow      = modUser32.NewProc("GetForegroundWindow")
	procGetWindowThreadProcessId = modUser32.NewProc("GetWindowThreadProcessId")
	procAttachThreadInput        = modUser32.NewProc("AttachThreadInput")
	procSendInput                = modUser32.NewProc("SendInput")
	modKernel32                  = syscall.NewLazyDLL("kernel32.dll")
	procGetCurrentThreadId       = modKernel32.NewProc("GetCurrentThreadId")
)

type keybdInput struct {
	wVk         uint16
	wScan       uint16
	dwFlags     uint32
	time        uint32
	dwExtraInfo uintptr
}

type inputStruct struct {
	typ uint32
	ki  keybdInput
	pad [8]byte // matches C sizeof(INPUT) on amd64 (40 bytes)
}

func sendKeyTap(vk uint16) error {
	inputs := [2]inputStruct{
		{
			typ: inputKeyboard,
			ki:  keybdInput{wVk: vk},
		},
		{
			typ: inputKeyboard,
			ki:  keybdInput{wVk: vk, dwFlags: keyeventfKeyUp},
		},
	}
	ret, _, err := procSendInput.Call(
		uintptr(len(inputs)),
		uintptr(unsafe.Pointer(&inputs[0])),
		unsafe.Sizeof(inputs[0]),
	)
	if ret == 0 {
		return fmt.Errorf("SendInput gagal: %w", err)
	}
	return nil
}

// PlayPauseMedia sends the global media play/pause key.
func (w *WindowsController) PlayPauseMedia() error {
	return sendKeyTap(vkMediaPlayPause)
}

// IsYouTubeOpen reports whether any visible window title contains "YouTube".
func (w *WindowsController) IsYouTubeOpen() bool {
	return len(findYouTubeWindows()) > 0
}

// CloseYouTubeWindows sends WM_CLOSE to all visible windows whose title contains "YouTube".
func (w *WindowsController) CloseYouTubeWindows() error {
	hwnds := findYouTubeWindows()
	for _, hwnd := range hwnds {
		procPostMessageW.Call(hwnd, wmClose, 0, 0)
	}
	if len(hwnds) > 0 {
		time.Sleep(250 * time.Millisecond)
	}
	return nil
}

// ToggleYouTubeFullscreen brings the YouTube window to the foreground and presses F.
func (w *WindowsController) ToggleYouTubeFullscreen() error {
	hwnds := findYouTubeWindows()
	if len(hwnds) == 0 {
		return ErrYouTubeNotOpen
	}
	hwnd := hwnds[0]

	fg, _, _ := procGetForegroundWindow.Call()
	var fgTID uintptr
	if fg != 0 {
		fgTID, _, _ = procGetWindowThreadProcessId.Call(fg, 0)
	}
	curTID, _, _ := procGetCurrentThreadId.Call()

	if fgTID != 0 && fgTID != curTID {
		procAttachThreadInput.Call(curTID, fgTID, 1)
		defer procAttachThreadInput.Call(curTID, fgTID, 0)
	}

	procShowWindow.Call(hwnd, swRestore)
	procSetForegroundWindow.Call(hwnd)
	time.Sleep(120 * time.Millisecond)

	return sendKeyTap(vkF)
}

var (
	youTubeScanMu sync.Mutex
	youTubeFound  []uintptr
	// Go never frees a Windows callback and allows about 2000 per process, and this scan
	// runs every 1.5 seconds, so all scans must share one callback.
	youTubeScanCallback = sync.OnceValue(func() uintptr {
		return syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
			if vis, _, _ := procIsWindowVisible.Call(hwnd); vis == 0 {
				return 1
			}
			buf := make([]uint16, 256)
			n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
			if n != 0 && strings.Contains(strings.ToLower(syscall.UTF16ToString(buf[:n])), "youtube") {
				youTubeFound = append(youTubeFound, hwnd)
			}
			return 1
		})
	})
)

func findYouTubeWindows() []uintptr {
	youTubeScanMu.Lock()
	defer youTubeScanMu.Unlock()
	youTubeFound = nil
	procEnumWindows.Call(youTubeScanCallback(), 0)
	return youTubeFound
}
