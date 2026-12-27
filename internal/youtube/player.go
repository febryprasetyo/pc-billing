package youtube

import (
	"errors"
	"fmt"
	"regexp"
	"sync"

	"pc-billing/internal/config"
	"pc-billing/internal/win"
)

var (
	ErrInvalidVideoID = errors.New("ID video YouTube tidak valid")
	videoIDRegex      = regexp.MustCompile(`^[a-zA-Z0-9_-]{11}$`)
)

// ValidateVideoID ensures only strict 11-character YouTube video IDs are accepted.
func ValidateVideoID(id string) bool {
	return videoIDRegex.MatchString(id)
}

// Player manages launching YouTube PWA and replacing previously opened videos.
type Player struct {
	mu      sync.Mutex
	store   *config.Store
	osCtrl  win.OSController
	lastPID int
}

// NewPlayer creates a Player backed by config and OSController.
func NewPlayer(store *config.Store, osCtrl win.OSController) *Player {
	return &Player{
		store:  store,
		osCtrl: osCtrl,
	}
}

// OpenApp opens the default YouTube Chrome PWA matching youtube.bat.
func (p *Player) OpenApp() error {
	chromePath, appID := p.store.ChromeConfig()
	p.mu.Lock()
	defer p.mu.Unlock()

	_ = p.osCtrl.CloseYouTubeWindows()

	pid, err := p.osCtrl.OpenProcess(
		chromePath,
		"--profile-directory=Default",
		fmt.Sprintf("--app-id=%s", appID),
	)
	if err != nil {
		return err
	}
	p.lastPID = pid
	return nil
}

// PlayVideo validates the video ID, closes any existing YouTube window, and plays the new one.
func (p *Player) PlayVideo(videoID string) error {
	if !ValidateVideoID(videoID) {
		return ErrInvalidVideoID
	}
	chromePath, _ := p.store.ChromeConfig()

	p.mu.Lock()
	defer p.mu.Unlock()

	_ = p.osCtrl.CloseYouTubeWindows()

	targetURL := fmt.Sprintf("https://www.youtube.com/watch?v=%s", videoID)
	pid, err := p.osCtrl.OpenProcess(
		chromePath,
		"--profile-directory=Default",
		fmt.Sprintf("--app=%s", targetURL),
	)
	if err != nil {
		return err
	}
	p.lastPID = pid
	return nil
}
