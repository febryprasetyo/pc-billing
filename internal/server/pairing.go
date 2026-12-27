package server

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/skip2/go-qrcode"

	"pc-billing/internal/auth"
)

const (
	pairCookie      = "pc_billing_pair"
	settingsCookie  = "pc_billing_settings"
	maxPairBodySize = 4 << 10
)

// localOnly allows a page only from a browser on this PC. The Host check blocks DNS rebinding,
// and the Origin check blocks forms submitted by other websites.
func localOnly(method string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		if !auth.IsLocalhost(r.RemoteAddr) || !isLocalHostHeader(r.Host) {
			http.Error(w, "hanya dapat dibuka dari PC ini", http.StatusForbidden)
			return
		}
		if r.Method != method {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if method == http.MethodPost {
			if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			if s := r.Header.Get("Sec-Fetch-Site"); s != "" && s != "same-origin" {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxPairBodySize)
		}
		next(w, r)
	}
}

func isLocalHostHeader(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	return host == "127.0.0.1" || host == "localhost" || host == "::1" || host == "[::1]"
}

func (s *Server) hasPairSession(r *http.Request) bool {
	c, err := r.Cookie(pairCookie)
	return err == nil && s.auth.ValidPairSession(c.Value)
}

// setSessionCookie stores a login cookie for one local page; an empty value removes it.
func setSessionCookie(w http.ResponseWriter, name, path, value string, ttl time.Duration) {
	c := &http.Cookie{Name: name, Value: value, Path: path, MaxAge: int(ttl.Seconds()), HttpOnly: true, SameSite: http.SameSiteStrictMode}
	if value == "" {
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}

// pageBase holds the fields shared by the pages that open only on this PC.
type pageBase struct {
	Nonce    string
	Error    string
	Notice   string
	MinChars int
}

func (b *pageBase) base() *pageBase { return b }

func renderLocal(w http.ResponseWriter, code int, t *template.Template, page interface{ base() *pageBase }) {
	nonceBytes := make([]byte, 16)
	if _, err := rand.Read(nonceBytes); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	b := page.base()
	b.Nonce = base64.RawURLEncoding.EncodeToString(nonceBytes)
	b.MinChars = auth.MinPasswordChars
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'self'; font-src 'self'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'; script-src 'nonce-"+b.Nonce+"'")
	w.WriteHeader(code)
	if err := t.Execute(w, page); err != nil {
		log.Printf("render halaman lokal: %v", err)
	}
}

type pairPage struct {
	pageBase
	NeedSetup bool
	QRActive  bool
	ExpiresIn int
	ImageID   int64
}

func (s *Server) renderPairPage(w http.ResponseWriter, r *http.Request, code int, errMsg, notice string) {
	p := &pairPage{
		pageBase:  pageBase{Error: errMsg, Notice: notice},
		NeedSetup: !s.auth.HasMasterPassword(),
		ImageID:   time.Now().UnixNano(),
	}
	if s.hasPairSession(r) {
		var left time.Duration
		_, left, p.QRActive = s.auth.ActiveQR()
		p.ExpiresIn = int(left.Seconds())
	}
	renderLocal(w, code, pairTemplate, p)
}

func (s *Server) handlePairView(w http.ResponseWriter, r *http.Request) {
	notice := ""
	switch r.URL.Query().Get("ok") {
	case "setup":
		notice = "Password Master tersimpan. Masukkan lagi untuk membuka QR Code."
	case "closed":
		notice = "Sesi QR ditutup."
	case "done":
		notice = "Sesi QR selesai: sudah dipakai atau kedaluwarsa."
	}
	s.renderPairPage(w, r, http.StatusOK, "", notice)
}

func (s *Server) handlePairSetup(w http.ResponseWriter, r *http.Request) {
	password := r.PostFormValue("password")
	if password != r.PostFormValue("confirm") {
		s.renderPairPage(w, r, http.StatusBadRequest, "Konfirmasi password tidak sama.", "")
		return
	}
	if err := s.auth.SetupMasterPassword(password); err != nil {
		s.renderPairPage(w, r, pairErrorCode(err), err.Error(), "")
		return
	}
	http.Redirect(w, r, "/pair-view?ok=setup", http.StatusSeeOther)
}

func (s *Server) handlePairOpen(w http.ResponseWriter, r *http.Request) {
	session, err := s.auth.OpenPairing(r.PostFormValue("password"))
	if err != nil {
		s.renderPairPage(w, r, pairErrorCode(err), err.Error(), "")
		return
	}
	setSessionCookie(w, pairCookie, "/", session, auth.QRTokenTTL)
	http.Redirect(w, r, "/pair-view", http.StatusSeeOther)
}

func (s *Server) handlePairCancel(w http.ResponseWriter, r *http.Request) {
	if s.hasPairSession(r) {
		s.auth.ClosePairing()
	}
	setSessionCookie(w, pairCookie, "/", "", 0)
	http.Redirect(w, r, "/pair-view?ok=closed", http.StatusSeeOther)
}

// handlePairStatus lets the open page notice that the QR was used, burned or expired.
func (s *Server) handlePairStatus(w http.ResponseWriter, r *http.Request) {
	_, _, active := s.auth.ActiveQR()
	writeJSON(w, http.StatusOK, map[string]bool{"active": active && s.hasPairSession(r)})
}

func (s *Server) handlePairQR(w http.ResponseWriter, r *http.Request) {
	token, _, ok := s.auth.ActiveQR()
	if !ok || !s.hasPairSession(r) {
		http.Error(w, "tidak ada sesi QR aktif", http.StatusForbidden)
		return
	}
	png, err := qrcode.Encode(s.pairURL(token), qrcode.Medium, 320)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(png)
}

// handlePairCheck tells the phone whether its QR token can still be used, and nothing else.
func (s *Server) handlePairCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]bool{"valid": s.auth.CheckQR(r.URL.Query().Get("qr"))})
}

func (s *Server) handlePair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var req struct {
		QRToken        string `json:"qr_token"`
		MasterPassword string `json:"master_password"`
		DeviceName     string `json:"device_name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxPairBodySize)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "format tidak valid")
		return
	}
	tok, err := s.auth.Pair(req.QRToken, req.MasterPassword, req.DeviceName)
	if err != nil {
		if !errors.Is(err, auth.ErrInvalidQR) {
			log.Printf("pairing ditolak: nama=%q: %v", shortName(req.DeviceName), err)
		}
		writeError(w, pairErrorCode(err), err.Error())
		return
	}
	dev, _ := s.auth.Device(tok)
	log.Printf("HP dipasangkan: nama=%q id=%s", dev.Name, dev.ID)
	writeJSON(w, http.StatusOK, map[string]string{"token": tok})
}

// shortName keeps untrusted names from flooding the log.
func shortName(name string) string {
	if r := []rune(name); len(r) > 40 {
		return string(r[:40])
	}
	return name
}

func pairErrorCode(err error) int {
	var limited *auth.RateLimitError
	switch {
	case errors.As(err, &limited):
		return http.StatusTooManyRequests
	case errors.Is(err, auth.ErrInvalidQR):
		return http.StatusForbidden
	case errors.Is(err, auth.ErrWrongPassword):
		return http.StatusUnauthorized
	case errors.Is(err, auth.ErrPasswordNotSet), errors.Is(err, auth.ErrPasswordSet):
		return http.StatusConflict
	case errors.Is(err, auth.ErrPasswordTooShort), errors.Is(err, auth.ErrPasswordTooLong), errors.Is(err, auth.ErrNameRequired):
		return http.StatusBadRequest
	case errors.Is(err, auth.ErrDeviceNotFound):
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

func (s *Server) pairURL(qrToken string) string {
	base := strings.TrimRight(strings.TrimSpace(s.store.PublicBaseURL()), "/")
	if base == "" {
		base = fmt.Sprintf("http://%s:%d", LocalLANIP(), s.store.Port())
	}
	return base + "/?qr=" + url.QueryEscape(qrToken)
}

// localHead links the same theme as the phone app, so both stay in one style.
const localHead = `<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="color-scheme" content="dark">
<link rel="icon" href="/icons/icon-192.png" type="image/png"><link rel="stylesheet" href="/style.css?v=11"><link rel="stylesheet" href="/desktop.css?v=11">`

const localMessages = `{{with .Error}}<div class="msg err" role="alert">{{.}}</div>{{end}}
{{with .Notice}}<div class="msg ok" role="status">{{.}}</div>{{end}}`

var pairTemplate = template.Must(template.New("pair").Parse(`<!doctype html><html lang="id"><head><title>Pasangkan HP</title>
` + localHead + `</head><body><div class="aurora" aria-hidden="true"></div><main class="desk">
` + localMessages + `
<div class="split"><div class="intro"><img class="logo" src="/icons/icon-192.png" alt=""><h1>Pasangkan HP</h1>
{{if .NeedSetup}}
<p>Buat Password Master dulu. Password ini diperlukan setiap kali memasangkan HP baru atau membuka Pengaturan.</p></div>
<form class="glass panel" method="post" action="/pair-setup">
<label>Password Master (minimal {{.MinChars}} karakter)<input type="password" name="password" minlength="{{.MinChars}}" autocomplete="new-password" required autofocus></label>
<label>Ulangi password<input type="password" name="confirm" minlength="{{.MinChars}}" autocomplete="new-password" required></label>
<button class="btn solid">Buat Password Master</button></form>
{{else if .QRActive}}
<ol><li>Scan QR Code dengan kamera HP.</li><li>Isi nama HP dan Password Master di HP.</li><li>Halaman ini tertutup sendiri setelah HP terpasang.</li></ol></div>
<div class="glass panel qr"><img src="/pair-qr.png?t={{.ImageID}}" width="300" height="300" alt="QR Code untuk memasangkan HP">
<p class="muted">Sekali pakai. Berlaku <span id="left" data-seconds="{{.ExpiresIn}}">{{.ExpiresIn}} detik</span> lagi.</p>
<form method="post" action="/pair-cancel"><button class="btn">Batalkan / Tutup Sesi QR</button></form></div>
{{else}}
<p>Masukkan Password Master untuk menampilkan QR Code, lalu scan dengan kamera HP.</p></div>
<form class="glass panel" method="post" action="/pair-open">
<label>Password Master<input type="password" name="password" autocomplete="off" required autofocus></label>
<button class="btn solid">Tampilkan QR Code</button></form>
{{end}}
</div></main>
<script nonce="{{.Nonce}}">
var left = document.getElementById("left");
if (left) {
  var end = Date.now() + Number(left.dataset.seconds) * 1000;
  setInterval(function () { left.textContent = Math.max(0, Math.ceil((end - Date.now()) / 1000)) + " detik"; }, 1000);
  setInterval(function () {
    fetch("/pair-status").then(function (r) { return r.json(); })
      .then(function (s) { if (!s.active) location.replace("/pair-view?ok=done"); }).catch(function () {});
  }, 2000);
}
</script></body></html>`))
