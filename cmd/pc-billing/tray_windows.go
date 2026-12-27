//go:build windows

package main

import (
	"fmt"
	"os/exec"
	"runtime"
	"syscall"
	"unsafe"

	"pc-billing/internal/config"
	"pc-billing/internal/server"
	"pc-billing/internal/win"
	"pc-billing/web"
)

const (
	wmUser          = 0x0400
	wmTrayCallback  = wmUser + 1
	wmCommand       = 0x0111
	wmDestroy       = 0x0002
	wmTimer         = 0x0113
	trayCheckMs     = 3000
	wmRButtonUp     = 0x0205
	wmLButtonDblClk = 0x0203

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002
	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString     = 0x00000000
	tpmBottomAlign = 0x0020
	tpmLeftAlign   = 0x0000

	idiApplication = 32512

	menuPairID   = 1001
	menuSettingsID = 1002
	menuExitID   = 1003
)

var (
	modShell32            = syscall.NewLazyDLL("shell32.dll")
	modUser32             = syscall.NewLazyDLL("user32.dll")
	modKernel32           = syscall.NewLazyDLL("kernel32.dll")
	procShellNotifyIconW  = modShell32.NewProc("Shell_NotifyIconW")
	procRegisterClassExW  = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW   = modUser32.NewProc("CreateWindowExW")
	procDestroyWindow     = modUser32.NewProc("DestroyWindow")
	procDefWindowProcW    = modUser32.NewProc("DefWindowProcW")
	procGetMessageW       = modUser32.NewProc("GetMessageW")
	procTranslateMessage  = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW  = modUser32.NewProc("DispatchMessageW")
	procPostQuitMessage   = modUser32.NewProc("PostQuitMessage")
	procCreatePopupMenu   = modUser32.NewProc("CreatePopupMenu")
	procAppendMenuW       = modUser32.NewProc("AppendMenuW")
	procTrackPopupMenu    = modUser32.NewProc("TrackPopupMenu")
	procDestroyMenu       = modUser32.NewProc("DestroyMenu")
	procSetTimer          = modUser32.NewProc("SetTimer")
	procGetCursorPos      = modUser32.NewProc("GetCursorPos")
	procSetForegroundWindow = modUser32.NewProc("SetForegroundWindow")
	procCreateIconFromResourceEx = modUser32.NewProc("CreateIconFromResourceEx")
	procGetSystemMetrics  = modUser32.NewProc("GetSystemMetrics")
	procLoadIconW         = modUser32.NewProc("LoadIconW")
	procGetModuleHandleW  = modKernel32.NewProc("GetModuleHandleW")
)

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         [16]byte
	hBalloonIcon     uintptr
}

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

type point struct{ x, y int32 }

type msgStruct struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

func newOSController() win.OSController {
	return win.NewWindowsController()
}

func openLocalPage(port int, path string) {
	url := fmt.Sprintf("http://127.0.0.1:%d%s", port, path)
	_ = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url).Start()
}

// trayIcon is the app icon, or the plain Windows one if it cannot be loaded.
func trayIcon() uintptr {
	const smCxSmIcon, iconVersion = 49, 0x00030000
	if png, err := web.Assets.ReadFile("icons/tray-32.png"); err == nil {
		size, _, _ := procGetSystemMetrics.Call(smCxSmIcon)
		icon, _, _ := procCreateIconFromResourceEx.Call(uintptr(unsafe.Pointer(&png[0])), uintptr(len(png)), 1, iconVersion, size, size, 0)
		if icon != 0 {
			return icon
		}
	}
	icon, _, _ := procLoadIconW.Call(0, uintptr(idiApplication))
	return icon
}

// ensureTrayIcon puts the icon back when the taskbar does not have it: at logon this
// program can start before the taskbar is ready, and Explorer forgets all icons when it restarts.
func ensureTrayIcon(nid *notifyIconDataW) {
	if ok, _, _ := procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(nid))); ok == 0 {
		procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(nid)))
	}
}

func runTray(store *config.Store, _ *server.Server, quit chan struct{}) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hInst, _, _ := procGetModuleHandleW.Call(0)
	icon := trayIcon()
	className, _ := syscall.UTF16PtrFromString("PCBillingTrayClass")

	var hwnd uintptr
	var nid notifyIconDataW
	wndProc := syscall.NewCallback(func(h uintptr, msg uint32, wParam, lParam uintptr) uintptr {
		switch msg {
		case wmTrayCallback:
			if lParam == wmLButtonDblClk {
				openLocalPage(store.Port(), "/pair-view")
				return 0
			}
			if lParam == wmRButtonUp {
				menu, _, _ := procCreatePopupMenu.Call()
				lblPair, _ := syscall.UTF16PtrFromString("Pasangkan HP (QR Code)")
				lblSettings, _ := syscall.UTF16PtrFromString("Pengaturan")
				lblExit, _ := syscall.UTF16PtrFromString("Keluar")
				procAppendMenuW.Call(menu, mfString, menuPairID, uintptr(unsafe.Pointer(lblPair)))
				procAppendMenuW.Call(menu, mfString, menuSettingsID, uintptr(unsafe.Pointer(lblSettings)))
				procAppendMenuW.Call(menu, mfString, menuExitID, uintptr(unsafe.Pointer(lblExit)))

				var pt point
				procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
				procSetForegroundWindow.Call(h)
				procTrackPopupMenu.Call(menu, tpmBottomAlign|tpmLeftAlign, uintptr(pt.x), uintptr(pt.y), 0, h, 0)
				procDestroyMenu.Call(menu)
				return 0
			}
		case wmCommand:
			switch wParam & 0xffff {
			case menuPairID:
				openLocalPage(store.Port(), "/pair-view")
			case menuSettingsID:
				openLocalPage(store.Port(), "/settings")
			case menuExitID:
				procDestroyWindow.Call(h)
			}
			return 0
		case wmTimer:
			ensureTrayIcon(&nid)
			return 0
		case wmDestroy:
			procPostQuitMessage.Call(0)
			return 0
		}
		ret, _, _ := procDefWindowProcW.Call(h, uintptr(msg), wParam, lParam)
		return ret
	})

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   wndProc,
		hInstance:     hInst,
		lpszClassName: className,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	title, _ := syscall.UTF16PtrFromString("PC Billing Tray")
	hwnd, _, _ = procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(title)), 0, 0, 0, 0, 0, 0, 0, hInst, 0)

	nid = notifyIconDataW{
		cbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:             hwnd,
		uID:              1,
		uFlags:           nifMessage | nifIcon | nifTip,
		uCallbackMessage: wmTrayCallback,
		hIcon:            icon,
	}
	tip, _ := syscall.UTF16FromString("Kontrol PC (Klik kanan untuk menu)")
	copy(nid.szTip[:], tip)
	ensureTrayIcon(&nid)
	procSetTimer.Call(hwnd, 1, trayCheckMs, 0)
	defer procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))

	go func() {
		<-quit
		if hwnd != 0 {
			procDestroyWindow.Call(hwnd)
		}
	}()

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
