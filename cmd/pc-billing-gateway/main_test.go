package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestGatewayPairLearnsTokenAndWakeWorks(t *testing.T) {
	// Fake Windows pc-billing target
	winTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/pair" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"token":"secret-phone-token"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer winTarget.Close()

	store, err := loadGatewayStore(filepath.Join(t.TempDir(), "gateway.json"))
	if err != nil {
		t.Fatalf("loadGatewayStore: %v", err)
	}
	store.cfg.TargetURL = winTarget.URL
	store.cfg.TargetMAC = "AA:BB:CC:DD:EE:FF"

	var wokenMAC string
	h, err := newGatewayHandler(store, func(mac, bcast string) error {
		wokenMAC = mac
		return nil
	})
	if err != nil {
		t.Fatalf("newGatewayHandler: %v", err)
	}

	// Wake before pairing must fail 401
	req := httptest.NewRequest(http.MethodPost, "/api/wake", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 before pairing, got %d", rec.Code)
	}

	// Pair through gateway
	req = httptest.NewRequest(http.MethodPost, "/api/pair", bytes.NewBufferString(`{"qr_token":"x","master_password":"y"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on pair, got %d", rec.Code)
	}

	// Wake with learned token succeeds
	req = httptest.NewRequest(http.MethodPost, "/api/wake", nil)
	req.Header.Set("Authorization", "Bearer secret-phone-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || wokenMAC != "AA:BB:CC:DD:EE:FF" {
		t.Fatalf("expected wake 200 and MAC sent, got code=%d mac=%q", rec.Code, wokenMAC)
	}
}

func TestGatewayForwardsPairingAndForgetsRevokedPhone(t *testing.T) {
	revoked := false
	winTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/pair/check":
			writeJSON(w, http.StatusOK, map[string]bool{"valid": r.Method == http.MethodGet && r.URL.Query().Get("qr") == "abc_-1"})
		case "/api/pair":
			body, _ := io.ReadAll(r.Body)
			switch {
			case strings.Contains(string(body), "salah"):
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "x"})
			case string(body) != `{"qr_token":"abc_-1","master_password":"pw","device_name":"HP"}`:
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "x"})
			default:
				writeJSON(w, http.StatusOK, map[string]string{"token": "tok"})
			}
		default:
			if revoked {
				w.WriteHeader(http.StatusUnauthorized)
			}
		}
	}))
	defer winTarget.Close()
	store, err := loadGatewayStore(filepath.Join(t.TempDir(), "gateway.json"))
	if err != nil {
		t.Fatal(err)
	}
	store.cfg.TargetURL, store.cfg.TargetMAC = winTarget.URL, "AA:BB:CC:DD:EE:FF"
	h, err := newGatewayHandler(store, func(_, _ string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer tok")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if got := strings.TrimSpace(do("GET", "/api/pair/check?qr=abc_-1", "").Body.String()); got != `{"valid":true}` {
		t.Fatalf("check: %s", got)
	}
	for _, p := range []string{"/pair-view", "/pair-qr.png", "/pair-open"} {
		if rec := do("GET", p, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("%s must not be reachable through the gateway: %d", p, rec.Code)
		}
	}
	if rec := do("POST", "/api/pair", `{"qr_token":"abc_-1","master_password":"salah"}`); rec.Code != 401 {
		t.Fatalf("wrong password: %d", rec.Code)
	}
	if rec := do("POST", "/api/wake", ""); rec.Code != 401 {
		t.Fatalf("wake before pairing: %d", rec.Code)
	}
	if rec := do("POST", "/api/pair", `{"qr_token":"abc_-1","master_password":"pw","device_name":"HP"}`); rec.Code != 200 {
		t.Fatalf("pair: %d", rec.Code)
	}
	if rec := do("POST", "/api/wake", ""); rec.Code != 200 {
		t.Fatalf("wake: %d", rec.Code)
	}
	revoked = true
	do("GET", "/api/state", "")
	if rec := do("POST", "/api/wake", ""); rec.Code != 401 {
		t.Fatalf("wake after revoke: %d", rec.Code)
	}
}

// PC tidur: HP yang dicabut harus mendapat 401 (kembali ke mode scan), HP yang sah tetap 502.
func TestGatewayRejectsRevokedPhoneWhilePCSleeps(t *testing.T) {
	pc := httptest.NewServer(http.NotFoundHandler())
	pc.Close()
	store, err := loadGatewayStore(filepath.Join(t.TempDir(), "gateway.json"))
	if err != nil {
		t.Fatal(err)
	}
	store.cfg.TargetURL = pc.URL
	for _, tok := range []string{"sah", "dicabut"} {
		if err := store.addToken(tok); err != nil {
			t.Fatal(err)
		}
	}
	h, err := newGatewayHandler(store, func(_, _ string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, token, body string) int {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := do("GET", "/api/state", "dicabut", ""); code != http.StatusBadGateway {
		t.Fatalf("before revoke: %d", code)
	}
	sum := sha256.Sum256([]byte("dicabut"))
	if code := do("POST", "/api/gateway/forget", "", `{"token_hash":"`+hex.EncodeToString(sum[:])+`"}`); code != http.StatusNoContent {
		t.Fatalf("forget: %d", code)
	}
	if code := do("POST", "/api/gateway/forget", "", `{"token_hash":"tidak-ada"}`); code != http.StatusNoContent {
		t.Fatalf("forget unknown: %d", code)
	}
	if code := do("GET", "/api/state", "dicabut", ""); code != http.StatusUnauthorized {
		t.Fatalf("revoked phone: %d", code)
	}
	if code := do("GET", "/api/state", "sah", ""); code != http.StatusBadGateway {
		t.Fatalf("valid phone: %d", code)
	}
	if code := do("GET", "/api/pair/check?qr=x", "", ""); code != http.StatusBadGateway {
		t.Fatalf("no token: %d", code)
	}
}
