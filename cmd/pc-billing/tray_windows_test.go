package main

import (
	"runtime"
	"syscall"
	"testing"
	"unsafe"
)

func TestTrayIconIsTheAppIcon(t *testing.T) {
	plain, _, _ := procLoadIconW.Call(0, uintptr(idiApplication))
	if icon := trayIcon(); icon == 0 || icon == plain {
		t.Fatalf("app icon not loaded: %d (plain %d)", icon, plain)
	}
}

// The icon must come back after the taskbar lost it. It shows briefly in the real taskbar.
func TestTrayIconComesBack(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	class, _ := syscall.UTF16PtrFromString("Static")
	hwnd, _, err := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(class)), 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
	if hwnd == 0 {
		t.Fatal(err)
	}
	defer procDestroyWindow.Call(hwnd)
	nid := notifyIconDataW{cbSize: uint32(unsafe.Sizeof(notifyIconDataW{})), hWnd: hwnd, uID: 7, uFlags: nifIcon, hIcon: trayIcon()}
	call := func(op uintptr) bool {
		ok, _, _ := procShellNotifyIconW.Call(op, uintptr(unsafe.Pointer(&nid)))
		return ok != 0
	}
	if call(nimModify) {
		t.Fatal("icon exists before it was added")
	}
	for i := 0; i < 2; i++ {
		ensureTrayIcon(&nid)
		if !call(nimModify) {
			t.Fatalf("round %d: icon missing", i)
		}
		if !call(nimDelete) {
			t.Fatalf("round %d: icon could not be removed", i)
		}
	}
}
