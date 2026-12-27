//go:build windows

package win

import (
	"fmt"
	"os/exec"
	"syscall"
	"time"
)

var (
	modPowrProf = syscall.NewLazyDLL("powrprof.dll")
	modUser32   = syscall.NewLazyDLL("user32.dll")

	procSetSuspendState = modPowrProf.NewProc("SetSuspendState")
	procLockWorkStation = modUser32.NewProc("LockWorkStation")
)

// WindowsController implements OSController using Win32 APIs.
type WindowsController struct {
	audio   *audioManager
	overlay *overlayManager
}

// NewWindowsController initializes the Windows OS controller.
func NewWindowsController() *WindowsController {
	return &WindowsController{
		audio:   newAudioManager(),
		overlay: newOverlayManager(),
	}
}

// Sleep puts the Windows PC into S3 suspend without requiring a login password on wake,
// then restores the password-on-wake policy 5s after waking so manual sleep stays protected.
func (w *WindowsController) Sleep() error {
	setConsoleLock(false)
	ret, _, err := procSetSuspendState.Call(0, 0, 0)
	if ret == 0 {
		setConsoleLock(true)
		return fmt.Errorf("SetSuspendState gagal: %w", err)
	}
	go func() {
		time.Sleep(5 * time.Second)
		setConsoleLock(true)
	}()
	return nil
}

func setConsoleLock(requireLock bool) {
	val := "1"
	if !requireLock {
		val = "0"
	}
	_ = exec.Command("powercfg.exe", "/SETACVALUEINDEX", "SCHEME_CURRENT", "SUB_NONE", "CONSOLELOCK", val).Run()
	_ = exec.Command("powercfg.exe", "/SETDCVALUEINDEX", "SCHEME_CURRENT", "SUB_NONE", "CONSOLELOCK", val).Run()
	_ = exec.Command("powercfg.exe", "/SETACTIVE", "SCHEME_CURRENT").Run()
}

// Shutdown initiates a non-forced Windows shutdown so unsaved apps are respected.
func (w *WindowsController) Shutdown() error {
	cmd := exec.Command("shutdown.exe", "/s", "/t", "0")
	return cmd.Run()
}

// LockWindows locks the current Windows session (Win+L).
func (w *WindowsController) LockWindows() error {
	ret, _, err := procLockWorkStation.Call()
	if ret == 0 {
		return fmt.Errorf("LockWorkStation gagal: %w", err)
	}
	return nil
}

func (w *WindowsController) ShowLockOverlay() error {
	return w.overlay.Show()
}

func (w *WindowsController) HideLockOverlay() error {
	return w.overlay.Hide()
}

func (w *WindowsController) IsOverlayLocked() bool {
	return w.overlay.IsLocked()
}

func (w *WindowsController) GetAudio() (AudioState, error) {
	return w.audio.Get()
}

func (w *WindowsController) SetVolume(level int) error {
	return w.audio.SetVolume(level)
}

func (w *WindowsController) SetMute(muted bool) error {
	return w.audio.SetMute(muted)
}

func (w *WindowsController) OpenProcess(exe string, args ...string) (int, error) {
	cmd := exec.Command(exe, args...)
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

func (w *WindowsController) KillPID(pid int) error {
	if pid <= 0 {
		return nil
	}
	return exec.Command("taskkill.exe", "/PID", fmt.Sprintf("%d", pid), "/T", "/F").Run()
}
