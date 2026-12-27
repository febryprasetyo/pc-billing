package server

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"pc-billing/internal/auth"
	"pc-billing/internal/config"
	"pc-billing/internal/win"
)

// pcBrowser mimics a browser on the PC that keeps the pairing cookie.
type pcBrowser struct {
	t       *testing.T
	h       http.Handler
	cookies map[string]*http.Cookie
}

func (b *pcBrowser) do(method, path string, form url.Values, edit func(*http.Request)) *httptest.ResponseRecorder {
	b.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	req.RemoteAddr = "127.0.0.1:5000"
	req.Host = "127.0.0.1:8765"
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "http://127.0.0.1:8765")
	}
	for _, c := range b.cookies {
		if strings.HasPrefix(path, c.Path) {
			req.AddCookie(c)
		}
	}
	if edit != nil {
		edit(req)
	}
	rec := httptest.NewRecorder()
	b.h.ServeHTTP(rec, req)
	for _, c := range rec.Result().Cookies() {
		if b.cookies == nil {
			b.cookies = map[string]*http.Cookie{}
		}
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c
		}
	}
	return rec
}

func (b *pcBrowser) open() {
	b.t.Helper()
	if rec := b.do("POST", "/pair-open", url.Values{"password": {testPassword}}, nil); rec.Code != http.StatusSeeOther {
		b.t.Fatalf("pair-open: %d", rec.Code)
	}
}

func (b *pcBrowser) openSettings() {
	b.t.Helper()
	if rec := b.do("POST", "/settings/login", url.Values{"password": {testPassword}}, nil); rec.Code != http.StatusSeeOther {
		b.t.Fatalf("settings login: %d", rec.Code)
	}
}

func phonePair(h http.Handler, qr, password string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"qr_token": qr, "master_password": password, "device_name": "HP Ayah"})
	req := httptest.NewRequest("POST", "/api/pair", strings.NewReader(string(body)))
	req.RemoteAddr = "192.168.1.110:4000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func checkQR(t *testing.T, h http.Handler, qr string) bool {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/pair/check?qr="+url.QueryEscape(qr), nil))
	body := strings.TrimSpace(rec.Body.String())
	if rec.Code != 200 || (body != `{"valid":true}` && body != `{"valid":false}`) {
		t.Fatalf("check must only return valid: %d %s", rec.Code, body)
	}
	return body == `{"valid":true}`
}

func TestPairPagesAreLocalOnly(t *testing.T) {
	srv, _, _ := setupTestServer(t)
	b := &pcBrowser{t: t, h: srv.Handler()}
	form := url.Values{"password": {testPassword}}
	remote := func(r *http.Request) { r.RemoteAddr = "192.168.1.50:1234" }
	for _, p := range []string{"/pair-view", "/pair-qr.png", "/pair-status", "/settings"} {
		if rec := b.do("GET", p, nil, remote); rec.Code != 403 {
			t.Errorf("remote GET %s: %d", p, rec.Code)
		}
	}
	for _, p := range []string{"/pair-setup", "/pair-open", "/pair-cancel", "/settings/login", "/settings/logout", "/settings/revoke", "/settings/gateway", "/settings/youtube-key", "/settings/password"} {
		if rec := b.do("POST", p, form, remote); rec.Code != 403 {
			t.Errorf("remote POST %s: %d", p, rec.Code)
		}
		if rec := b.do("GET", p, nil, nil); rec.Code != 405 {
			t.Errorf("GET %s: %d", p, rec.Code)
		}
	}
	if rec := b.do("GET", "/pair-view", nil, func(r *http.Request) { r.Host = "jahat.example:8765" }); rec.Code != 403 {
		t.Errorf("DNS rebinding: %d", rec.Code)
	}
	for _, origin := range []string{"https://jahat.example", "null", "http://127.0.0.1:9999"} {
		if rec := b.do("POST", "/pair-open", form, func(r *http.Request) { r.Header.Set("Origin", origin) }); rec.Code != 403 {
			t.Errorf("origin %s: %d", origin, rec.Code)
		}
	}
	if rec := b.do("GET", "/pair-view", nil, nil); rec.Code != 200 {
		t.Errorf("local pair-view: %d", rec.Code)
	}
}

func TestFirstRunRequiresMasterPassword(t *testing.T) {
	store, err := config.NewStore(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	b := &pcBrowser{t: t, h: New(store, auth.NewManager(store), win.NewMockController()).Handler()}
	if body := b.do("GET", "/pair-view", nil, nil).Body.String(); !strings.Contains(body, "/pair-setup") || strings.Contains(body, "/pair-open") {
		t.Fatal("setup form expected")
	}
	if rec := b.do("POST", "/pair-open", url.Values{"password": {""}}, nil); rec.Code != 409 {
		t.Fatalf("open before setup: %d", rec.Code)
	}
	for _, f := range []url.Values{{"password": {"12345"}, "confirm": {"12345"}}, {"password": {"123456"}, "confirm": {"654321"}}} {
		if rec := b.do("POST", "/pair-setup", f, nil); rec.Code != 400 || store.MasterPasswordHash() != "" {
			t.Fatalf("bad setup accepted: %d", rec.Code)
		}
	}
	good := url.Values{"password": {testPassword}, "confirm": {testPassword}}
	if rec := b.do("POST", "/pair-setup", good, nil); rec.Code != 303 {
		t.Fatalf("setup: %d", rec.Code)
	}
	if h := store.MasterPasswordHash(); !strings.HasPrefix(h, "$2a$12$") {
		t.Fatalf("expected bcrypt hash, got %q", h)
	}
	if rec := b.do("POST", "/pair-setup", url.Values{"password": {"penyusup"}, "confirm": {"penyusup"}}, nil); rec.Code != 409 {
		t.Fatalf("second setup: %d", rec.Code)
	}
	b.open()
}

func TestQRNeedsMasterPasswordSession(t *testing.T) {
	srv, _, _ := setupTestServer(t)
	h := srv.Handler()
	b := &pcBrowser{t: t, h: h}
	page := b.do("GET", "/pair-view", nil, nil).Body.String()
	if strings.Contains(page, "pair-qr.png") || strings.Contains(page, "Test HP") {
		t.Fatal("locked page must not show the QR or devices")
	}
	if _, _, ok := srv.auth.ActiveQR(); ok {
		t.Fatal("opening the page must not create a token")
	}
	if rec := b.do("GET", "/pair-qr.png", nil, nil); rec.Code != 403 {
		t.Fatalf("QR before password: %d", rec.Code)
	}
	if rec := b.do("POST", "/pair-open", url.Values{"password": {"salah-terus"}}, nil); rec.Code != 401 || len(b.cookies) != 0 {
		t.Fatalf("wrong password: %d", rec.Code)
	}
	b.open()
	qr, _, _ := srv.auth.ActiveQR()
	page = b.do("GET", "/pair-view", nil, nil).Body.String()
	if !strings.Contains(page, "pair-qr.png") || strings.Contains(page, qr) {
		t.Fatal("page must show the QR, but never the token as text")
	}
	for _, private := range []string{"Test HP", "Cabut", "Gateway", "API Key", "old_password"} {
		if strings.Contains(page, private) {
			t.Fatalf("pair page leaks settings: %q", private)
		}
	}
	if page := b.do("GET", "/settings", nil, nil).Body.String(); strings.Contains(page, "Test HP") {
		t.Fatal("the QR session must not open settings")
	}
	if rec := b.do("GET", "/pair-qr.png", nil, nil); rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("QR: %d", rec.Code)
	}
	if rec := (&pcBrowser{t: t, h: h}).do("GET", "/pair-qr.png", nil, nil); rec.Code != 403 {
		t.Fatalf("QR in another browser: %d", rec.Code)
	}
	if !checkQR(t, h, qr) || checkQR(t, h, "salah") || checkQR(t, h, "") {
		t.Fatal("check is wrong")
	}
	b.do("POST", "/pair-cancel", nil, nil)
	if checkQR(t, h, qr) {
		t.Fatal("cancel must burn the QR")
	}
	if rec := b.do("GET", "/pair-qr.png", nil, nil); rec.Code != 403 {
		t.Fatalf("QR after cancel: %d", rec.Code)
	}
}

func TestPhonePairingEndToEnd(t *testing.T) {
	srv, _, oldTok := setupTestServer(t)
	h := srv.Handler()
	b := &pcBrowser{t: t, h: h}

	// Tanpa sesi QR, password benar maupun salah selalu 403.
	for i := 0; i < 8; i++ {
		if rec := phonePair(h, "salah", testPassword); rec.Code != 403 {
			t.Fatalf("no QR: %d", rec.Code)
		}
	}
	b.open()
	qr, _, _ := srv.auth.ActiveQR()
	if rec := phonePair(h, qr, "salah-terus"); rec.Code != 401 {
		t.Fatalf("wrong password: %d", rec.Code)
	}
	rec := phonePair(h, qr, testPassword)
	var res struct{ Token string }
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if rec.Code != 200 || !srv.auth.ValidateToken(res.Token) || !srv.auth.ValidateToken(oldTok) {
		t.Fatalf("pair: %d", rec.Code)
	}
	if rec := phonePair(h, qr, testPassword); rec.Code != 403 {
		t.Fatalf("reuse: %d", rec.Code)
	}

	b.open()
	qr, _, _ = srv.auth.ActiveQR()
	for i := 1; i <= auth.MaxAttempts; i++ {
		want := 401
		if i == auth.MaxAttempts {
			want = 429
		}
		if rec := phonePair(h, qr, "salah-terus"); rec.Code != want {
			t.Fatalf("attempt %d: %d", i, rec.Code)
		}
	}
	if rec := phonePair(h, qr, testPassword); rec.Code != 403 {
		t.Fatalf("burned QR: %d", rec.Code)
	}
}

func TestPhoneMustGiveName(t *testing.T) {
	srv, _, _ := setupTestServer(t)
	h := srv.Handler()
	(&pcBrowser{t: t, h: h}).open()
	qr, _, _ := srv.auth.ActiveQR()
	body := `{"qr_token":"` + qr + `","master_password":"` + testPassword + `","device_name":" "}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/pair", strings.NewReader(body)))
	if rec.Code != 400 || !checkQR(t, h, qr) {
		t.Fatalf("empty name: %d", rec.Code)
	}
}

func TestLogRecordsPhoneNames(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	srv, _, _ := setupTestServer(t)
	h := srv.Handler()
	b := &pcBrowser{t: t, h: h}
	b.open()
	qr, _, _ := srv.auth.ActiveQR()
	var res struct{ Token string }
	_ = json.Unmarshal(phonePair(h, qr, testPassword).Body.Bytes(), &res)
	req := httptest.NewRequest("POST", "/api/timer/stop", nil)
	req.Header.Set("Authorization", "Bearer "+res.Token)
	h.ServeHTTP(httptest.NewRecorder(), req)
	dev, _ := srv.auth.Device(res.Token)
	b.openSettings()
	b.do("POST", "/settings/revoke", url.Values{"id": {dev.ID}}, nil)
	out := buf.String()
	for _, want := range []string{`HP dipasangkan: nama="HP Ayah"`, `perintah: nama="HP Ayah"`, "/api/timer/stop", `akses dicabut: nama="HP Ayah"`} {
		if !strings.Contains(out, want) {
			t.Errorf("log misses %q in:\n%s", want, out)
		}
	}
	for _, secret := range []string{res.Token, qr, testPassword} {
		if strings.Contains(out, secret) {
			t.Error("log contains a secret")
		}
	}
}

func TestSettingsChanges(t *testing.T) {
	srv, _, _ := setupTestServer(t)
	b := &pcBrowser{t: t, h: srv.Handler()}
	gateway := url.Values{"public_base_url": {"http://192.168.1.110:8765/"}}
	key := url.Values{"youtube_api_key": {"kunci-baru"}}
	b.open()
	b.do("POST", "/settings/gateway", gateway, nil)
	b.do("POST", "/settings/youtube-key", key, nil)
	if srv.store.PublicBaseURL() != "" || srv.store.HasYouTubeAPIKey() {
		t.Fatal("settings must not change without their own session")
	}
	b.openSettings()
	b.do("POST", "/settings/gateway", gateway, nil)
	b.do("POST", "/settings/youtube-key", key, nil)
	if got := srv.pairURL("tok"); got != "http://192.168.1.110:8765/?qr=tok" {
		t.Fatalf("pairURL: %s", got)
	}
	page := b.do("GET", "/settings", nil, nil).Body.String()
	if srv.store.YouTubeAPIKey() != "kunci-baru" || strings.Contains(page, "kunci-baru") || !strings.Contains(page, "Test HP") {
		t.Fatal("API key must be saved but never shown")
	}
	if rec := b.do("POST", "/settings/gateway", url.Values{"public_base_url": {"javascript:alert(1)"}}, nil); rec.Code != 400 {
		t.Fatalf("bad gateway: %d", rec.Code)
	}
	if rec := b.do("POST", "/settings/youtube-key", url.Values{}, nil); rec.Code != 400 || srv.store.YouTubeAPIKey() != "kunci-baru" {
		t.Fatalf("empty key: %d", rec.Code)
	}
	b.do("POST", "/settings/logout", nil, nil)
	if page := b.do("GET", "/settings", nil, nil).Body.String(); strings.Contains(page, "Test HP") {
		t.Fatal("logout must hide the settings")
	}
}

func TestRevokeNeedsSessionAndDisconnectsPhone(t *testing.T) {
	srv, _, tok := setupTestServer(t)
	h := srv.Handler()
	live := httptest.NewServer(h)
	defer live.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(live.URL, "http")+"/ws?token="+tok, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, _, err := conn.ReadMessage(); err != nil {
		t.Fatal(err)
	}

	// Gateway diberi tahu saat itu juga, dengan hash dan bukan token.
	forgotten := make(chan string, 1)
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TokenHash string `json:"token_hash"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		forgotten <- r.URL.Path + " " + req.TokenHash
		w.WriteHeader(http.StatusNoContent)
	}))
	defer gw.Close()
	if err := srv.store.SetPublicBaseURL(gw.URL); err != nil {
		t.Fatal(err)
	}
	wantForget := "/api/gateway/forget " + srv.store.PairedDevices()[0].TokenHash

	b := &pcBrowser{t: t, h: h}
	form := url.Values{"id": {srv.store.PairedDevices()[0].ID}}
	b.do("POST", "/settings/revoke", form, nil)
	if !srv.auth.ValidateToken(tok) {
		t.Fatal("revoke must need a session")
	}
	b.openSettings()
	b.do("POST", "/settings/revoke", form, nil)
	if srv.auth.ValidateToken(tok) {
		t.Fatal("token still valid after revoke")
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for err == nil {
		_, _, err = conn.ReadMessage()
	}
	if !websocket.IsCloseError(err, wsCloseRevoked) {
		t.Fatalf("expected close %d, got %v", wsCloseRevoked, err)
	}
	select {
	case got := <-forgotten:
		if got != wantForget {
			t.Fatalf("forget: %s", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("gateway was not told")
	}
}
