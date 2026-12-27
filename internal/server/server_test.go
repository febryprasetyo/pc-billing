package server

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"pc-billing/internal/auth"
	"pc-billing/internal/config"
	"pc-billing/internal/win"
)

const testPassword = "rahasia-ortu"

func setupTestServer(t *testing.T) (*Server, *win.MockController, string) {
	t.Helper()
	store, err := config.NewStore(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	authMgr := auth.NewManager(store)
	mockOS := win.NewMockController()
	srv := New(store, authMgr, mockOS)

	hash, err := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetMasterPasswordHash(string(hash)); err != nil {
		t.Fatal(err)
	}
	if _, err := authMgr.OpenPairing(testPassword); err != nil {
		t.Fatalf("OpenPairing: %v", err)
	}
	qr, _, _ := authMgr.ActiveQR()
	tok, err := authMgr.Pair(qr, testPassword, "Test HP")
	if err != nil {
		t.Fatalf("Pair: %v", err)
	}
	authMgr.ClosePairing()
	return srv, mockOS, tok
}

func TestUnauthorizedBlockedAndAuthorizedWorks(t *testing.T) {
	srv, mockOS, tok := setupTestServer(t)
	h := srv.Handler()

	// Unauthenticated request must fail with 401
	req := httptest.NewRequest(http.MethodPost, "/api/volume", bytes.NewBufferString(`{"volume":75}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}

	// Authenticated volume change
	req = httptest.NewRequest(http.MethodPost, "/api/volume", bytes.NewBufferString(`{"volume":75}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	audio, _ := mockOS.GetAudio()
	if audio.Volume != 75 {
		t.Fatalf("expected volume 75, got %d", audio.Volume)
	}

	// Lock overlay & unlock
	req = httptest.NewRequest(http.MethodPost, "/api/lock/overlay", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !mockOS.IsOverlayLocked() {
		t.Fatalf("expected overlay locked, code=%d locked=%v", rec.Code, mockOS.IsOverlayLocked())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/lock/unlock", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || mockOS.IsOverlayLocked() {
		t.Fatalf("expected overlay unlocked, code=%d locked=%v", rec.Code, mockOS.IsOverlayLocked())
	}
}

func TestTimerExpireSleepsEvenIfPauseFails(t *testing.T) {
	srv, mockOS, _ := setupTestServer(t)
	mockOS.PauseErr = errors.New("no media")
	srv.onTimerExpire()
	if mockOS.SleepCount != 1 {
		t.Fatalf("expected SleepCount=1 even when pause fails, got %d", mockOS.SleepCount)
	}
}
