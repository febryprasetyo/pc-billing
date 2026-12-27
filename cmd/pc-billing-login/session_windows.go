//go:build windows

package main

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	stateLogin  = "login"  // nobody is signed in on the console
	stateLocked = "locked" // someone is signed in, but Windows is locked
	stateActive = "active" // the desktop is in use
)

var procWTSQuerySessionInformation = windows.NewLazySystemDLL("wtsapi32.dll").NewProc("WTSQuerySessionInformationW")

// wtsInfoEx mirrors WTSINFOEXW up to the fields used here.
type wtsInfoEx struct {
	Level          uint32
	_              uint32
	SessionID      uint32
	SessionState   uint32
	SessionFlags   int32
	WinStationName [33]uint16
	UserName       [21]uint16
}

// consoleState tells what the screen of this PC is showing right now.
func consoleState() (string, error) {
	const (
		wtsSessionInfoEx = 25
		flagLocked       = 0
		flagUnlocked     = 1
	)
	id := windows.WTSGetActiveConsoleSessionId()
	if id == 0xFFFFFFFF {
		return "", errors.New("belum ada sesi layar")
	}
	var buf *wtsInfoEx
	var size uint32
	r, _, err := procWTSQuerySessionInformation.Call(0, uintptr(id), wtsSessionInfoEx,
		uintptr(unsafe.Pointer(&buf)), uintptr(unsafe.Pointer(&size)))
	if r == 0 {
		return "", fmt.Errorf("baca status sesi: %w", err)
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(buf)))
	if uintptr(size) < unsafe.Sizeof(*buf) || buf.Level != 1 {
		return "", errors.New("status sesi tidak dikenal")
	}
	switch {
	case buf.UserName[0] == 0:
		return stateLogin, nil
	case buf.SessionFlags == flagLocked:
		return stateLocked, nil
	case buf.SessionFlags == flagUnlocked:
		return stateActive, nil
	}
	return "", fmt.Errorf("status kunci tidak dikenal (%d)", buf.SessionFlags)
}
