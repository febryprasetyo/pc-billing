package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"pc-billing/internal/config"
)

const (
	QRTokenTTL = 3 * time.Minute
	// Sesi Pengaturan terpisah dari sesi QR.
	SettingsSessionTTL = 5 * time.Minute
	MaxAttempts        = 5
	LockoutDuration    = 15 * time.Minute
	MinPasswordChars   = 6
	// bcrypt menolak password yang lebih panjang dari 72 byte.
	MaxPasswordBytes = 72
	maxDeviceName    = 40
)

var (
	ErrInvalidQR        = errors.New("QR Code tidak valid atau sudah kedaluwarsa")
	ErrWrongPassword    = errors.New("Password Master salah")
	ErrPasswordNotSet   = errors.New("Password Master belum dibuat")
	ErrPasswordSet      = errors.New("Password Master sudah dibuat")
	ErrPasswordTooShort = fmt.Errorf("Password Master minimal %d karakter", MinPasswordChars)
	ErrPasswordTooLong  = fmt.Errorf("Password Master maksimal %d byte", MaxPasswordBytes)
	ErrDeviceNotFound   = errors.New("HP tidak ditemukan")
	defaultBcryptCost   = 12
	ErrNameRequired     = errors.New("Nama HP wajib diisi")
)

// RateLimitError is returned while password attempts are blocked.
type RateLimitError struct{ RetryAfter time.Duration }

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("terlalu banyak percobaan salah, coba lagi dalam %d menit", int(math.Ceil(e.RetryAfter.Minutes())))
}

type limiter struct {
	fails       int
	lockedUntil time.Time
}

func (l *limiter) check(now time.Time) error {
	if now.Before(l.lockedUntil) {
		return &RateLimitError{RetryAfter: l.lockedUntil.Sub(now)}
	}
	return nil
}

// fail records a wrong password and returns a RateLimitError once the limit is reached.
func (l *limiter) fail(now time.Time) error {
	l.fails++
	if l.fails < MaxAttempts {
		return ErrWrongPassword
	}
	l.fails = 0
	l.lockedUntil = now.Add(LockoutDuration)
	return l.check(now)
}

// session is a short browser login on the PC. Only the hash of its cookie is kept.
type session struct {
	hash    string
	expires time.Time
}

func (s *session) open(now time.Time, ttl time.Duration) (string, error) {
	raw, err := randomToken()
	if err != nil {
		return "", err
	}
	s.hash, s.expires = hashToken(raw), now.Add(ttl)
	return raw, nil
}

func (s *session) valid(raw string, now time.Time) bool {
	return raw != "" && s.hash != "" && now.Before(s.expires) && equal(hashToken(raw), s.hash)
}

// Manager handles the master password, one-time QR pairing and device tokens.
//
// Password checks run while holding mu, so parallel guesses cannot slip past the limiters.
type Manager struct {
	mu    sync.Mutex
	store *config.Store
	now   func() time.Time

	qrToken   string
	qrExpires time.Time

	pairSession     session
	settingsSession session

	// Terpisah, supaya tebakan dari HP tidak mengunci pengguna di PC dan sebaliknya.
	phoneLimit limiter
	localLimit limiter
}

// NewManager creates an auth Manager backed by the config Store.
func NewManager(store *config.Store) *Manager {
	return &Manager{
		store: store,
		// Round(0) memakai jam dinding: jam monotonic dapat berhenti saat PC sleep.
		now: func() time.Time { return time.Now().Round(0) },
	}
}

// HasMasterPassword reports whether first-time setup has been completed.
func (m *Manager) HasMasterPassword() bool {
	return m.store.MasterPasswordHash() != ""
}

// SetupMasterPassword stores the first master password. It never replaces an existing one.
func (m *Manager) SetupMasterPassword(password string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.HasMasterPassword() {
		return ErrPasswordSet
	}
	return m.savePasswordLocked(password)
}

// ChangeMasterPassword replaces the master password and ends all open sessions.
func (m *Manager) ChangeMasterPassword(oldPassword, newPassword string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := validatePassword(newPassword); err != nil {
		return err
	}
	if err := m.verifyPasswordLocked(&m.localLimit, oldPassword); err != nil {
		return err
	}
	if err := m.savePasswordLocked(newPassword); err != nil {
		return err
	}
	m.closePairingLocked()
	m.settingsSession = session{}
	return nil
}

// OpenPairing verifies the master password, then creates a one-time QR token
// and the browser session that may show it.
func (m *Manager) OpenPairing(password string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.verifyPasswordLocked(&m.localLimit, password); err != nil {
		return "", err
	}
	qr, err := randomToken()
	if err != nil {
		return "", err
	}
	raw, err := m.pairSession.open(m.now(), QRTokenTTL)
	if err != nil {
		return "", err
	}
	m.qrToken, m.qrExpires = qr, m.now().Add(QRTokenTTL)
	return raw, nil
}

// ValidPairSession reports whether raw belongs to the browser that opened the current QR.
func (m *Manager) ValidPairSession(raw string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pairSession.valid(raw, m.now())
}

// ClosePairing burns the active QR token and its browser session.
func (m *Manager) ClosePairing() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closePairingLocked()
}

// OpenSettings verifies the master password and creates a session for /settings only.
func (m *Manager) OpenSettings(password string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.verifyPasswordLocked(&m.localLimit, password); err != nil {
		return "", err
	}
	return m.settingsSession.open(m.now(), SettingsSessionTTL)
}

// ValidSettingsSession reports whether raw is the active settings session.
func (m *Manager) ValidSettingsSession(raw string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.settingsSession.valid(raw, m.now())
}

// CloseSettings ends the settings session.
func (m *Manager) CloseSettings() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.settingsSession = session{}
}

// ActiveQR returns the current QR token, if any.
func (m *Manager) ActiveQR() (token string, remaining time.Duration, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if m.qrToken == "" || !now.Before(m.qrExpires) {
		return "", 0, false
	}
	return m.qrToken, m.qrExpires.Sub(now), true
}

// CheckQR reports whether token is the active, unexpired QR token.
func (m *Manager) CheckQR(token string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.checkQRLocked(token)
}

// Pair exchanges a valid QR token plus the master password for a permanent device token.
// The QR token is always checked first, so the password cannot be guessed without an open session.
func (m *Manager) Pair(qrToken, password, deviceName string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.checkQRLocked(qrToken) {
		return "", ErrInvalidQR
	}
	name := cleanDeviceName(deviceName)
	if name == "" {
		return "", ErrNameRequired
	}
	if err := m.verifyPasswordLocked(&m.phoneLimit, password); err != nil {
		var limited *RateLimitError
		if errors.As(err, &limited) {
			m.qrToken = ""
		}
		return "", err
	}
	m.qrToken = ""

	rawBytes := make([]byte, 32)
	if _, err := rand.Read(rawBytes); err != nil {
		return "", err
	}
	idBytes := make([]byte, 8)
	if _, err := rand.Read(idBytes); err != nil {
		return "", err
	}
	rawToken := hex.EncodeToString(rawBytes)
	err := m.store.AddPairedDevice(config.PairedDevice{
		ID:        hex.EncodeToString(idBytes),
		Name:      name,
		TokenHash: hashToken(rawToken),
		CreatedAt: m.now(),
	})
	if err != nil {
		return "", err
	}
	return rawToken, nil
}

// Revoke removes a paired device so its token stops working, and returns the removed device.
func (m *Manager) Revoke(deviceID string) (config.PairedDevice, error) {
	dev, found, err := m.store.RemovePairedDevice(deviceID)
	if err == nil && !found {
		err = ErrDeviceNotFound
	}
	return dev, err
}

// ValidateToken verifies a raw bearer token against stored paired devices.
func (m *Manager) ValidateToken(rawToken string) bool {
	_, ok := m.Device(rawToken)
	return ok
}

// Device returns the paired device that owns rawToken.
func (m *Manager) Device(rawToken string) (config.PairedDevice, bool) {
	if rawToken != "" {
		candidate := hashToken(rawToken)
		for _, dev := range m.store.PairedDevices() {
			if equal(candidate, dev.TokenHash) {
				return dev, true
			}
		}
	}
	return config.PairedDevice{}, false
}

// IsLocalhost checks whether a request RemoteAddr originates from loopback.
func IsLocalhost(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (m *Manager) checkQRLocked(token string) bool {
	return token != "" && m.qrToken != "" && m.now().Before(m.qrExpires) && equal(token, m.qrToken)
}

func (m *Manager) closePairingLocked() {
	m.qrToken = ""
	m.pairSession = session{}
}

func (m *Manager) verifyPasswordLocked(l *limiter, password string) error {
	hash := m.store.MasterPasswordHash()
	if hash == "" {
		return ErrPasswordNotSet
	}
	now := m.now()
	if err := l.check(now); err != nil {
		return err
	}
	err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
	if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
		return l.fail(now)
	}
	if err != nil {
		return fmt.Errorf("master_password_hash di config.json rusak: %w", err)
	}
	*l = limiter{}
	return nil
}

func (m *Manager) savePasswordLocked(password string) error {
	if err := validatePassword(password); err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), defaultBcryptCost)
	if err != nil {
		return err
	}
	return m.store.SetMasterPasswordHash(string(hash))
}

func validatePassword(password string) error {
	if utf8.RuneCountInString(password) < MinPasswordChars {
		return ErrPasswordTooShort
	}
	if len(password) > MaxPasswordBytes {
		return ErrPasswordTooLong
	}
	return nil
}

func cleanDeviceName(name string) string {
	name = strings.TrimSpace(name)
	if r := []rune(name); len(r) > maxDeviceName {
		name = string(r[:maxDeviceName])
	}
	return name
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func equal(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
