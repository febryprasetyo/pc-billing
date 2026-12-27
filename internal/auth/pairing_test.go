package auth

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"pc-billing/internal/config"
)

const testPassword = "rahasia-ortu"

func init() { defaultBcryptCost = bcrypt.MinCost }

func newTestManager(t *testing.T) (*Manager, *time.Time) {
	t.Helper()
	store, err := config.NewStore(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	m := NewManager(store)
	m.now = func() time.Time { return now }
	if err := m.SetupMasterPassword(testPassword); err != nil {
		t.Fatalf("SetupMasterPassword: %v", err)
	}
	return m, &now
}

func openQR(t *testing.T, m *Manager) (qr, session string) {
	t.Helper()
	session, err := m.OpenPairing(testPassword)
	if err != nil {
		t.Fatalf("OpenPairing: %v", err)
	}
	qr, _, ok := m.ActiveQR()
	if !ok {
		t.Fatal("expected an active QR")
	}
	return qr, session
}

func isLimited(err error) bool {
	var e *RateLimitError
	return errors.As(err, &e)
}

func TestPairIsOneTimeAndSupportsManyDevices(t *testing.T) {
	m, _ := newTestManager(t)
	qr1, _ := openQR(t, m)
	if len(qr1) != 43 {
		t.Fatalf("expected 256-bit base64url token, got %d chars", len(qr1))
	}
	tok1, err := m.Pair(qr1, testPassword, "HP Ibu")
	if err != nil {
		t.Fatalf("Pair: %v", err)
	}
	if _, err := m.Pair(qr1, testPassword, "HP Lain"); err != ErrInvalidQR {
		t.Fatalf("reuse: expected ErrInvalidQR, got %v", err)
	}
	qr2, _ := openQR(t, m)
	tok2, err := m.Pair(qr2, testPassword, "HP")
	if err != nil {
		t.Fatalf("Pair 2: %v", err)
	}
	if !m.ValidateToken(tok1) || !m.ValidateToken(tok2) || m.ValidateToken("salah") || m.ValidateToken("") {
		t.Fatal("token validation is wrong")
	}
}

func TestQRExpiresAndCanBeCancelled(t *testing.T) {
	m, now := newTestManager(t)
	qr, _ := openQR(t, m)
	*now = now.Add(QRTokenTTL - time.Second)
	if !m.CheckQR(qr) {
		t.Fatal("QR should still be valid")
	}
	*now = now.Add(time.Second)
	if m.CheckQR(qr) {
		t.Fatal("QR should have expired")
	}
	if _, err := m.Pair(qr, testPassword, "HP"); err != ErrInvalidQR {
		t.Fatalf("expected ErrInvalidQR, got %v", err)
	}
	qr, session := openQR(t, m)
	m.ClosePairing()
	if m.CheckQR(qr) || m.ValidPairSession(session) {
		t.Fatal("cancel must burn the QR and the session")
	}
}

func TestPasswordIsNotCheckedWithoutValidQR(t *testing.T) {
	m, _ := newTestManager(t)
	for i := 0; i < MaxAttempts*3; i++ {
		if _, err := m.Pair("salah", "tebakan", "HP"); err != ErrInvalidQR {
			t.Fatalf("expected ErrInvalidQR, got %v", err)
		}
	}
	qr, _ := openQR(t, m)
	if _, err := m.Pair("salah", testPassword, "HP"); err != ErrInvalidQR {
		t.Fatalf("expected ErrInvalidQR, got %v", err)
	}
	if _, err := m.Pair(qr, testPassword, "HP"); err != nil {
		t.Fatalf("bad QR guesses must not lock pairing: %v", err)
	}
}

func TestFiveWrongPasswordsBurnQRAndLock(t *testing.T) {
	m, now := newTestManager(t)
	qr, _ := openQR(t, m)
	for i := 1; i < MaxAttempts; i++ {
		if _, err := m.Pair(qr, "salah-terus", "HP"); err != ErrWrongPassword {
			t.Fatalf("attempt %d: got %v", i, err)
		}
	}
	if _, err := m.Pair(qr, "salah-terus", "HP"); !isLimited(err) {
		t.Fatalf("expected rate limit, got %v", err)
	}
	if m.CheckQR(qr) {
		t.Fatal("QR must be burned")
	}
	// QR baru tidak membuka blokir.
	qr, _ = openQR(t, m)
	if _, err := m.Pair(qr, testPassword, "HP"); !isLimited(err) {
		t.Fatalf("expected rate limit with a new QR, got %v", err)
	}
	*now = now.Add(LockoutDuration)
	qr, _ = openQR(t, m)
	if _, err := m.Pair(qr, testPassword, "HP"); err != nil {
		t.Fatalf("after lockout: %v", err)
	}
}

func TestWrongAttemptsAccumulateAcrossQRs(t *testing.T) {
	m, _ := newTestManager(t)
	var err error
	for i := 0; i < MaxAttempts; i++ {
		qr, _ := openQR(t, m)
		_, err = m.Pair(qr, "salah-terus", "HP")
	}
	if !isLimited(err) {
		t.Fatalf("a new QR must not reset the counter, got %v", err)
	}
}

func TestParallelGuessesCannotExceedLimit(t *testing.T) {
	m, _ := newTestManager(t)
	qr, _ := openQR(t, m)
	var wg sync.WaitGroup
	var mu sync.Mutex
	checked := 0
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := m.Pair(qr, "salah-terus", "HP")
			if err == ErrWrongPassword || isLimited(err) {
				mu.Lock()
				checked++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if checked != MaxAttempts {
		t.Fatalf("expected %d checked guesses, got %d", MaxAttempts, checked)
	}
}

func TestLocalPasswordIsRateLimited(t *testing.T) {
	m, _ := newTestManager(t)
	for i := 1; i < MaxAttempts; i++ {
		if _, err := m.OpenPairing("salah-terus"); err != ErrWrongPassword {
			t.Fatalf("attempt %d: got %v", i, err)
		}
	}
	if err := m.ChangeMasterPassword("salah-terus", "password-baru"); !isLimited(err) {
		t.Fatalf("change password must share the limit, got %v", err)
	}
	if _, err := m.OpenPairing(testPassword); !isLimited(err) {
		t.Fatalf("expected rate limit, got %v", err)
	}
	if _, _, ok := m.ActiveQR(); ok {
		t.Fatal("no QR may exist")
	}
}

func TestSetupAndChangePassword(t *testing.T) {
	m, _ := newTestManager(t)
	if err := m.SetupMasterPassword("yang-lain"); err != ErrPasswordSet {
		t.Fatalf("setup must not replace a password, got %v", err)
	}
	if err := m.ChangeMasterPassword(testPassword, "12345"); err != ErrPasswordTooShort {
		t.Fatalf("got %v", err)
	}
	if err := m.ChangeMasterPassword(testPassword, strings.Repeat("a", 73)); err != ErrPasswordTooLong {
		t.Fatalf("got %v", err)
	}
	qr, session := openQR(t, m)
	if err := m.ChangeMasterPassword(testPassword, "password-baru"); err != nil {
		t.Fatalf("ChangeMasterPassword: %v", err)
	}
	if m.CheckQR(qr) || m.ValidPairSession(session) {
		t.Fatal("changing the password must end open sessions")
	}
	if _, err := m.OpenPairing(testPassword); err != ErrWrongPassword {
		t.Fatalf("old password: got %v", err)
	}
	if _, err := m.OpenPairing("password-baru"); err != nil {
		t.Fatalf("new password: %v", err)
	}
}

func TestNoPairingBeforeSetup(t *testing.T) {
	store, err := config.NewStore(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(store)
	if _, err := m.OpenPairing(""); err != ErrPasswordNotSet {
		t.Fatalf("got %v", err)
	}
	if _, err := m.Pair("", "", ""); err != ErrInvalidQR {
		t.Fatalf("got %v", err)
	}
}

func TestNameIsRequiredButDoesNotBurnQR(t *testing.T) {
	m, _ := newTestManager(t)
	qr, _ := openQR(t, m)
	for i := 0; i < MaxAttempts*2; i++ {
		if _, err := m.Pair(qr, "salah-terus", "  "); err != ErrNameRequired {
			t.Fatalf("got %v", err)
		}
	}
	if _, err := m.Pair("salah", testPassword, ""); err != ErrInvalidQR {
		t.Fatalf("QR must be checked before the name, got %v", err)
	}
	tok, err := m.Pair(qr, testPassword, " "+strings.Repeat("x", 100))
	if err != nil {
		t.Fatal(err)
	}
	if dev, _ := m.Device(tok); dev.Name != strings.Repeat("x", 40) {
		t.Fatalf("name: %q", dev.Name)
	}
}

func TestPairAndSettingsSessionsAreSeparate(t *testing.T) {
	m, now := newTestManager(t)
	_, pair := openQR(t, m)
	settings, err := m.OpenSettings(testPassword)
	if err != nil {
		t.Fatal(err)
	}
	if !m.ValidPairSession(pair) || !m.ValidSettingsSession(settings) {
		t.Fatal("both sessions should be valid")
	}
	if m.ValidSettingsSession(pair) || m.ValidPairSession(settings) || m.ValidSettingsSession("") {
		t.Fatal("a session must not open the other page")
	}
	m.ClosePairing()
	if m.ValidPairSession(pair) || !m.ValidSettingsSession(settings) {
		t.Fatal("closing the QR must only end the pairing session")
	}
	*now = now.Add(SettingsSessionTTL)
	if m.ValidSettingsSession(settings) {
		t.Fatal("settings session should have expired")
	}
	settings, _ = m.OpenSettings(testPassword)
	m.CloseSettings()
	if m.ValidSettingsSession(settings) {
		t.Fatal("logout must end the session")
	}
	settings, _ = m.OpenSettings(testPassword)
	if err := m.ChangeMasterPassword(testPassword, "password-baru"); err != nil {
		t.Fatal(err)
	}
	if m.ValidSettingsSession(settings) {
		t.Fatal("changing the password must end the settings session")
	}
}

func TestRevoke(t *testing.T) {
	m, _ := newTestManager(t)
	qr, _ := openQR(t, m)
	tok, err := m.Pair(qr, testPassword, "A55")
	if err != nil {
		t.Fatal(err)
	}
	dev, _ := m.Device(tok)
	if got, err := m.Revoke(dev.ID); err != nil || got.Name != "A55" || got.TokenHash != dev.TokenHash {
		t.Fatalf("revoke: %+v %v", got, err)
	}
	if m.ValidateToken(tok) {
		t.Fatal("revoked token must stop working")
	}
	if _, err := m.Revoke(dev.ID); err != ErrDeviceNotFound {
		t.Fatalf("got %v", err)
	}
}
