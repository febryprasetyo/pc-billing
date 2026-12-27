package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	DefaultPort         = 8765
	DefaultChromePath   = `C:\Program Files\Google\Chrome\Application\chrome_proxy.exe`
	DefaultYouTubeAppID = "agimnkijcaahngcdmfeangaknmldooml"
)

// PairedDevice represents a smartphone authorized to control the PC.
type PairedDevice struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	TokenHash string    `json:"token_hash"`
	CreatedAt time.Time `json:"created_at"`
}

// Config holds persisted local configuration on the PC.
type Config struct {
	Port          int    `json:"port"`
	PublicBaseURL string `json:"public_base_url,omitempty"`
	YouTubeAPIKey string `json:"youtube_api_key"`
	ChromePath    string `json:"chrome_path"`
	YouTubeAppID  string `json:"youtube_app_id"`
	// MasterPasswordHash is a bcrypt hash; empty until first-time setup on the PC.
	MasterPasswordHash string         `json:"master_password_hash"`
	PairedDevices      []PairedDevice `json:"paired_devices"`
}

// Store manages thread-safe loading and saving of Config.
type Store struct {
	mu   sync.RWMutex
	path string
	cfg  Config
}

// DefaultConfigPath returns the OS-specific config file path.
func DefaultConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "pc-billing", "config.json"), nil
}

// NewStore loads config from path, creating defaults if the file does not exist.
func NewStore(path string) (*Store, error) {
	s := &Store{
		path: path,
		cfg: Config{
			Port:         DefaultPort,
			ChromePath:   DefaultChromePath,
			YouTubeAppID: DefaultYouTubeAppID,
		},
	}
	if err := s.Load(); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if saveErr := s.Save(); saveErr != nil {
				return nil, saveErr
			}
			return s, nil
		}
		return nil, err
	}
	return s, nil
}

// Load reads configuration from disk.
func (s *Store) Load() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	var loaded Config
	if err := json.Unmarshal(data, &loaded); err != nil {
		return err
	}
	if loaded.Port <= 0 || loaded.Port > 65535 {
		loaded.Port = DefaultPort
	}
	if loaded.ChromePath == "" {
		loaded.ChromePath = DefaultChromePath
	}
	if loaded.YouTubeAppID == "" {
		loaded.YouTubeAppID = DefaultYouTubeAppID
	}
	s.cfg = loaded
	return nil
}

// Save writes configuration to disk atomically via a temp file.
func (s *Store) Save() error {
	s.mu.RLock()
	data, err := json.MarshalIndent(s.cfg, "", "  ")
	path := s.path
	s.mu.RUnlock()
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Path returns the config file path on disk.
func (s *Store) Path() string {
	return s.path
}

// Port returns the configured HTTP port.
func (s *Store) Port() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.Port
}

// PublicBaseURL returns an optional external/gateway base URL for QR pairing links.
func (s *Store) PublicBaseURL() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.PublicBaseURL
}

// SetPublicBaseURL updates and persists the optional gateway base URL.
func (s *Store) SetPublicBaseURL(u string) error {
	s.mu.Lock()
	s.cfg.PublicBaseURL = u
	s.mu.Unlock()
	return s.Save()
}

// YouTubeAPIKey returns the YouTube Data API v3 key (never exposed to clients).
func (s *Store) YouTubeAPIKey() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.YouTubeAPIKey
}

// SetYouTubeAPIKey updates and persists the YouTube Data API v3 key.
func (s *Store) SetYouTubeAPIKey(key string) error {
	s.mu.Lock()
	s.cfg.YouTubeAPIKey = key
	s.mu.Unlock()
	return s.Save()
}

// HasYouTubeAPIKey reports whether an API key is configured.
func (s *Store) HasYouTubeAPIKey() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.YouTubeAPIKey != ""
}

// ChromeConfig returns the Chrome executable path and YouTube PWA app ID.
func (s *Store) ChromeConfig() (string, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.ChromePath, s.cfg.YouTubeAppID
}

// AddPairedDevice appends a paired device and persists the config.
func (s *Store) AddPairedDevice(dev PairedDevice) error {
	s.mu.Lock()
	s.cfg.PairedDevices = append(s.cfg.PairedDevices, dev)
	s.mu.Unlock()
	return s.Save()
}

// PairedDevices returns a copy of all paired devices.
func (s *Store) PairedDevices() []PairedDevice {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]PairedDevice, len(s.cfg.PairedDevices))
	copy(out, s.cfg.PairedDevices)
	return out
}

// MasterPasswordHash returns the bcrypt hash of the master password, or "" before setup.
func (s *Store) MasterPasswordHash() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.MasterPasswordHash
}

// SetMasterPasswordHash persists the bcrypt hash of the master password.
func (s *Store) SetMasterPasswordHash(hash string) error {
	s.mu.Lock()
	s.cfg.MasterPasswordHash = hash
	s.mu.Unlock()
	return s.Save()
}

// RemovePairedDevice deletes the device with the given ID and persists the config.
func (s *Store) RemovePairedDevice(id string) (PairedDevice, bool, error) {
	var removed PairedDevice
	s.mu.Lock()
	kept := make([]PairedDevice, 0, len(s.cfg.PairedDevices))
	for _, d := range s.cfg.PairedDevices {
		if d.ID == id {
			removed = d
		} else {
			kept = append(kept, d)
		}
	}
	found := len(kept) != len(s.cfg.PairedDevices)
	s.cfg.PairedDevices = kept
	s.mu.Unlock()
	if !found {
		return removed, false, nil
	}
	return removed, true, s.Save()
}
