package win

import (
	"errors"
	"sync"
)

var (
	ErrYouTubeNotOpen = errors.New("YouTube sedang tidak terbuka di PC")
	ErrAlreadyLocked  = errors.New("layar sudah dalam keadaan terkunci")
)

// AudioState represents Windows master audio state.
type AudioState struct {
	Volume int  `json:"volume"`
	Muted  bool `json:"muted"`
}

// OSController abstracts Windows OS actions for testability.
type OSController interface {
	Sleep() error
	Shutdown() error
	LockWindows() error
	ShowLockOverlay() error
	HideLockOverlay() error
	IsOverlayLocked() bool
	GetAudio() (AudioState, error)
	SetVolume(level int) error
	SetMute(muted bool) error
	PlayPauseMedia() error
	ToggleYouTubeFullscreen() error
	IsYouTubeOpen() bool
	CloseYouTubeWindows() error
	OpenProcess(exe string, args ...string) (int, error)
	KillPID(pid int) error
}

// MockController is an in-memory OSController for unit tests and non-Windows dev.
type MockController struct {
	mu            sync.Mutex
	SleepCount    int
	ShutdownCount int
	WinLockCount  int
	OverlayLocked bool
	Audio         AudioState
	PlayPauseCnt  int
	FullscreenCnt int
	YouTubeOpen   bool
	PauseErr      error
}

func NewMockController() *MockController {
	return &MockController{
		Audio: AudioState{Volume: 50, Muted: false},
	}
}

func (m *MockController) Sleep() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.SleepCount++
	return nil
}

func (m *MockController) Shutdown() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ShutdownCount++
	return nil
}

func (m *MockController) LockWindows() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.WinLockCount++
	return nil
}

func (m *MockController) ShowLockOverlay() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.OverlayLocked = true
	return nil
}

func (m *MockController) HideLockOverlay() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.OverlayLocked = false
	return nil
}

func (m *MockController) IsOverlayLocked() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.OverlayLocked
}

func (m *MockController) GetAudio() (AudioState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Audio, nil
}

func (m *MockController) SetVolume(level int) error {
	if level < 0 {
		level = 0
	}
	if level > 100 {
		level = 100
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Audio.Volume = level
	return nil
}

func (m *MockController) SetMute(muted bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Audio.Muted = muted
	return nil
}

func (m *MockController) PlayPauseMedia() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.PauseErr != nil {
		return m.PauseErr
	}
	m.PlayPauseCnt++
	return nil
}

func (m *MockController) ToggleYouTubeFullscreen() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.YouTubeOpen {
		return ErrYouTubeNotOpen
	}
	m.FullscreenCnt++
	return nil
}

func (m *MockController) IsYouTubeOpen() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.YouTubeOpen
}

func (m *MockController) CloseYouTubeWindows() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.YouTubeOpen = false
	return nil
}

func (m *MockController) OpenProcess(exe string, args ...string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.YouTubeOpen = true
	return 9999, nil
}

func (m *MockController) KillPID(pid int) error {
	return nil
}
