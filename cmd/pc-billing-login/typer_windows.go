//go:build windows

package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"runtime"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

const typeArg = "-type"

var (
	modUser32                    = windows.NewLazySystemDLL("user32.dll")
	procOpenInputDesktop         = modUser32.NewProc("OpenInputDesktop")
	procSetThreadDesktop         = modUser32.NewProc("SetThreadDesktop")
	procCloseDesktop             = modUser32.NewProc("CloseDesktop")
	procGetUserObjectInformation = modUser32.NewProc("GetUserObjectInformationW")
	procSendInput                = modUser32.NewProc("SendInput")

	errNotLogon = errors.New("layar login tidak sedang tampil")
)

// runTyper starts this program again on the secure desktop of the console session and
// hands it the secret through a pipe, so it never shows up in a command line.
// Only SYSTEM may do this.
func runTyper(secret []byte) error {
	st, err := consoleState()
	if err != nil {
		return err
	}
	// UAC prompts use the same desktop, so the desktop name alone is not enough.
	if st != stateLogin && st != stateLocked {
		return errNotLogon
	}
	session := windows.WTSGetActiveConsoleSessionId()

	var own, token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE, &own); err != nil {
		return fmt.Errorf("buka token: %w", err)
	}
	defer own.Close()
	if err := windows.DuplicateTokenEx(own, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenPrimary, &token); err != nil {
		return fmt.Errorf("salin token: %w", err)
	}
	defer token.Close()
	if err := windows.SetTokenInformation(token, windows.TokenSessionId, (*byte)(unsafe.Pointer(&session)), 4); err != nil {
		return fmt.Errorf("pindah sesi: %w", err)
	}

	sa := windows.SecurityAttributes{InheritHandle: 1}
	sa.Length = uint32(unsafe.Sizeof(sa))
	var rd, wr windows.Handle
	if err := windows.CreatePipe(&rd, &wr, &sa, 0); err != nil {
		return fmt.Errorf("buat pipe: %w", err)
	}
	defer windows.CloseHandle(rd)
	closeWr := func() {
		if wr != 0 {
			windows.CloseHandle(wr)
			wr = 0
		}
	}
	defer closeWr()
	if err := windows.SetHandleInformation(wr, windows.HANDLE_FLAG_INHERIT, 0); err != nil {
		return err
	}

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe16, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	cmd16, _ := windows.UTF16PtrFromString(windows.EscapeArg(exe) + " " + typeArg)
	desk16, _ := windows.UTF16PtrFromString(`winsta0\winlogon`)
	si := windows.StartupInfo{Desktop: desk16, Flags: windows.STARTF_USESTDHANDLES, StdInput: rd}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	if err := windows.CreateProcessAsUser(token, exe16, cmd16, nil, nil, true, windows.CREATE_NO_WINDOW, nil, nil, &si, &pi); err != nil {
		return fmt.Errorf("jalankan pembantu: %w", err)
	}
	defer windows.CloseHandle(pi.Process)
	windows.CloseHandle(pi.Thread)

	var n uint32
	werr := windows.WriteFile(wr, secret, &n, nil)
	closeWr()
	if werr != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		return fmt.Errorf("kirim ke pembantu: %w", werr)
	}
	if ev, _ := windows.WaitForSingleObject(pi.Process, 20000); ev != windows.WAIT_OBJECT_0 {
		_ = windows.TerminateProcess(pi.Process, 1)
		return errors.New("pembantu terlalu lama")
	}
	var code uint32
	if err := windows.GetExitCodeProcess(pi.Process, &code); err != nil {
		return err
	}
	switch code {
	case 0:
		return nil
	case exitNotLogon:
		return errNotLogon
	}
	return fmt.Errorf("pembantu gagal (kode %d)", code)
}

const exitNotLogon = 3

// inputDesktop binds this thread to the desktop that receives input and returns its name.
func inputDesktop() (string, error) {
	const access = 0x0001 | 0x0002 | 0x0080 | 0x0100 // read, create window, write, switch
	h, _, err := procOpenInputDesktop.Call(0, 0, access)
	if h == 0 {
		return "", fmt.Errorf("buka desktop input: %w", err)
	}
	name := desktopName(h)
	if r, _, err := procSetThreadDesktop.Call(h); r == 0 {
		procCloseDesktop.Call(h)
		return "", fmt.Errorf("pindah desktop: %w", err)
	}
	if boundDesktop != 0 {
		procCloseDesktop.Call(boundDesktop)
	}
	boundDesktop = h
	return name, nil
}

var boundDesktop uintptr // only touched by the locked typing thread

// enterLogonDesktop succeeds only while the secure desktop receives input.
func enterLogonDesktop() error {
	name, err := inputDesktop()
	if err != nil {
		return fmt.Errorf("%w: %v", errNotLogon, err)
	}
	if name != "Winlogon" {
		return errNotLogon
	}
	return nil
}

// liftCurtain gets from the lock picture to the sign-in box. Windows 11 shows that picture
// on the normal desktop, so only harmless keys go there and only while Windows is locked.
func liftCurtain() error {
	tries := []struct {
		name string
		do   func() error
	}{
		{"spasi", func() error { return tap(vkSpace) }},
		{"enter", func() error { return tap(vkReturn) }},
		{"klik", click},
	}
	for _, t := range tries {
		st, err := consoleState()
		if err != nil {
			return err
		}
		name, err := inputDesktop()
		log.Printf("status=%s desktop=%q err=%v", st, name, err)
		if err != nil {
			return err
		}
		if name == "Winlogon" {
			return nil
		}
		if st != stateLocked && st != stateLogin {
			return errNotLogon
		}
		if err := tap(vkShift); err != nil {
			return err
		}
		time.Sleep(500 * time.Millisecond)
		if err := t.do(); err != nil {
			return err
		}
		for range 10 {
			time.Sleep(200 * time.Millisecond)
			if enterLogonDesktop() == nil {
				log.Printf("gambar layar kunci terbuka dengan %s", t.name)
				return nil
			}
		}
	}
	return errNotLogon
}

func click() error {
	const down, up = 0x2, 0x4
	in := [2]mouseInput{{flags: down}, {flags: up}}
	n, _, err := procSendInput.Call(2, uintptr(unsafe.Pointer(&in[0])), unsafe.Sizeof(in[0]))
	if n != 2 {
		return fmt.Errorf("SendInput: %w", err)
	}
	return nil
}

type mouseInput struct {
	kind  uint32 // 0 is a mouse event
	_     uint32
	x, y  int32
	data  uint32
	flags uint32
	time  uint32
	extra uintptr
}

func desktopName(h uintptr) string {
	const uoiName = 2
	var name [64]uint16
	var need uint32
	procGetUserObjectInformation.Call(h, uoiName, uintptr(unsafe.Pointer(&name[0])), unsafe.Sizeof(name), uintptr(unsafe.Pointer(&need)))
	return windows.UTF16ToString(name[:])
}

type keyInput struct {
	kind  uint32
	_     uint32
	vk    uint16
	scan  uint16
	flags uint32
	time  uint32
	extra uintptr
	_     [8]byte
}

const (
	keyUp      = 0x2
	keyUnicode = 0x4

	vkBack    = 0x08
	vkReturn  = 0x0D
	vkShift   = 0x10
	vkControl = 0x11
	vkSpace   = 0x20
	vkA       = 0x41
)

func send(keys ...keyInput) error {
	for i := range keys {
		keys[i].kind = 1
	}
	n, _, err := procSendInput.Call(uintptr(len(keys)), uintptr(unsafe.Pointer(&keys[0])), unsafe.Sizeof(keys[0]))
	if int(n) != len(keys) {
		return fmt.Errorf("SendInput: %w", err)
	}
	return nil
}

func tap(vk uint16) error { return send(keyInput{vk: vk}, keyInput{vk: vk, flags: keyUp}) }

// typeOnLogon enters the secret in the sign-in box. Must run on the console session.
func typeOnLogon(secret []byte) error {
	runtime.LockOSThread()
	if len(secret) == 0 || !utf8.Valid(secret) {
		return errors.New("isi tidak valid")
	}
	if err := liftCurtain(); err != nil {
		return err
	}
	time.Sleep(1200 * time.Millisecond)
	if err := enterLogonDesktop(); err != nil {
		return err
	}
	// Space presses OK on an earlier "PIN salah" message; in the box the clearing below removes it.
	if err := tap(vkSpace); err != nil {
		return err
	}
	time.Sleep(800 * time.Millisecond)
	if err := send(keyInput{vk: vkControl}, keyInput{vk: vkA}, keyInput{vk: vkA, flags: keyUp}, keyInput{vk: vkControl, flags: keyUp}); err != nil {
		return err
	}
	if err := tap(vkBack); err != nil {
		return err
	}
	units := utf16.Encode([]rune(string(secret)))
	defer clear(units)
	for _, u := range units {
		// A PIN can sign in by itself on the last digit; never type into the desktop behind it.
		if err := enterLogonDesktop(); err != nil {
			return err
		}
		if err := send(keyInput{scan: u, flags: keyUnicode}, keyInput{scan: u, flags: keyUnicode | keyUp}); err != nil {
			return err
		}
		time.Sleep(25 * time.Millisecond)
	}
	time.Sleep(150 * time.Millisecond)
	if err := enterLogonDesktop(); err != nil {
		return nil // already signed in
	}
	return tap(vkReturn)
}
