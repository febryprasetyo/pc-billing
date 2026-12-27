package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"pc-billing/internal/auth"
	"pc-billing/internal/config"
)

type settingsPage struct {
	pageBase
	LoggedIn  bool
	Devices   []config.PairedDevice
	Gateway   string
	HasAPIKey bool
}

func (s *Server) hasSettingsSession(r *http.Request) bool {
	c, err := r.Cookie(settingsCookie)
	return err == nil && s.auth.ValidSettingsSession(c.Value)
}

// needSettings sends the browser back to the password form when the session has ended.
func (s *Server) needSettings(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.hasSettingsSession(r) {
			http.Redirect(w, r, "/settings?ok=expired", http.StatusSeeOther)
			return
		}
		next(w, r)
	}
}

func (s *Server) renderSettings(w http.ResponseWriter, r *http.Request, code int, errMsg, notice string) {
	p := &settingsPage{pageBase: pageBase{Error: errMsg, Notice: notice}, LoggedIn: s.hasSettingsSession(r)}
	if p.LoggedIn {
		p.Devices = s.store.PairedDevices()
		p.Gateway = s.store.PublicBaseURL()
		p.HasAPIKey = s.store.HasYouTubeAPIKey()
	}
	renderLocal(w, code, settingsTemplate, p)
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	if !s.auth.HasMasterPassword() {
		http.Redirect(w, r, "/pair-view", http.StatusSeeOther)
		return
	}
	notice := map[string]string{
		"revoked":  "Akses HP dicabut.",
		"gateway":  "Gateway URL disimpan.",
		"youtube":  "YouTube API Key disimpan.",
		"password": "Password Master sudah diubah. Masuk lagi dengan password baru.",
		"closed":   "Pengaturan dikunci.",
		"expired":  "Sesi berakhir. Masukkan Password Master lagi.",
	}[r.URL.Query().Get("ok")]
	s.renderSettings(w, r, http.StatusOK, "", notice)
}

func (s *Server) handleSettingsLogin(w http.ResponseWriter, r *http.Request) {
	session, err := s.auth.OpenSettings(r.PostFormValue("password"))
	if err != nil {
		s.renderSettings(w, r, pairErrorCode(err), err.Error(), "")
		return
	}
	setSessionCookie(w, settingsCookie, "/settings", session, auth.SettingsSessionTTL)
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

func (s *Server) handleSettingsLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.CloseSettings()
	setSessionCookie(w, settingsCookie, "/settings", "", 0)
	http.Redirect(w, r, "/settings?ok=closed", http.StatusSeeOther)
}

func (s *Server) handleSettingsRevoke(w http.ResponseWriter, r *http.Request) {
	dev, err := s.auth.Revoke(r.PostFormValue("id"))
	if err != nil {
		s.renderSettings(w, r, pairErrorCode(err), err.Error(), "")
		return
	}
	log.Printf("akses dicabut: nama=%q id=%s", dev.Name, dev.ID)
	s.disconnectDevice(dev.ID)
	go s.forgetOnGateway(dev.TokenHash)
	http.Redirect(w, r, "/settings?ok=revoked", http.StatusSeeOther)
}

// forgetOnGateway makes a revocation work at once, even if the PC sleeps before the phone reconnects.
// When it fails, the gateway still learns about it from the PC's next 401 answer.
func (s *Server) forgetOnGateway(tokenHash string) {
	base := strings.TrimRight(strings.TrimSpace(s.store.PublicBaseURL()), "/")
	if base == "" {
		return
	}
	body, _ := json.Marshal(map[string]string{"token_hash": tokenHash})
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Post(base+"/api/gateway/forget", "application/json", bytes.NewReader(body))
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			err = fmt.Errorf("status %d", resp.StatusCode)
		}
	}
	if err != nil {
		log.Printf("gateway belum diberi tahu soal pencabutan: %v", err)
	}
}

func (s *Server) handleSettingsGateway(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.PostFormValue("public_base_url"))
	if raw != "" {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			s.renderSettings(w, r, http.StatusBadRequest, "Gateway URL harus diawali http:// atau https://", "")
			return
		}
	}
	if err := s.store.SetPublicBaseURL(raw); err != nil {
		s.renderSettings(w, r, http.StatusInternalServerError, err.Error(), "")
		return
	}
	http.Redirect(w, r, "/settings?ok=gateway", http.StatusSeeOther)
}

func (s *Server) handleSettingsYouTubeKey(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.PostFormValue("youtube_api_key"))
	if key == "" {
		s.renderSettings(w, r, http.StatusBadRequest, "YouTube API Key belum diisi.", "")
		return
	}
	if err := s.store.SetYouTubeAPIKey(key); err != nil {
		s.renderSettings(w, r, http.StatusInternalServerError, err.Error(), "")
		return
	}
	http.Redirect(w, r, "/settings?ok=youtube", http.StatusSeeOther)
}

func (s *Server) handleSettingsPassword(w http.ResponseWriter, r *http.Request) {
	password := r.PostFormValue("new_password")
	if password != r.PostFormValue("confirm") {
		s.renderSettings(w, r, http.StatusBadRequest, "Konfirmasi password baru tidak sama.", "")
		return
	}
	if err := s.auth.ChangeMasterPassword(r.PostFormValue("old_password"), password); err != nil {
		s.renderSettings(w, r, pairErrorCode(err), err.Error(), "")
		return
	}
	log.Print("Password Master diubah")
	http.Redirect(w, r, "/settings?ok=password", http.StatusSeeOther)
}

var settingsTemplate = template.Must(template.New("settings").Funcs(template.FuncMap{
	"date": func(t time.Time) string { return t.Local().Format("02-01-2006 15:04") },
}).Parse(`<!doctype html><html lang="id"><head><title>Pengaturan PC Billing</title>
` + localHead + `</head><body><div class="aurora" aria-hidden="true"></div><main class="desk">
{{if not .LoggedIn}}
` + localMessages + `
<div class="split"><div class="intro"><img class="logo" src="/icons/icon-192.png" alt=""><h1>Pengaturan</h1>
<p>Masukkan Password Master untuk membuka Pengaturan.</p></div>
<form class="glass panel" method="post" action="/settings/login">
<label>Password Master<input type="password" name="password" autocomplete="off" required autofocus></label>
<button class="btn solid">Buka Pengaturan</button></form></div>
{{else}}
<div class="head"><img class="logo" src="/icons/icon-192.png" alt=""><h1>Pengaturan</h1>
<form method="post" action="/settings/logout"><button class="btn solid">Kunci Pengaturan</button></form></div>
` + localMessages + `
<div class="cards"><div>
<section class="glass panel"><h2>HP terpasang</h2>
{{if .Devices}}<ul class="devices">{{range .Devices}}<li><div><b>{{.Name}}</b><span class="muted">{{date .CreatedAt}}</span></div>
<form method="post" action="/settings/revoke" data-name="{{.Name}}"><input type="hidden" name="id" value="{{.ID}}"><button class="btn danger">Cabut Akses</button></form></li>{{end}}</ul>
{{else}}<p>Belum ada HP yang dipasangkan.</p>{{end}}</section>
<section class="glass panel"><h2>Gateway URL</h2><form method="post" action="/settings/gateway">
<label>Alamat gateway<input name="public_base_url" placeholder="http://192.168.1.110:8765" value="{{.Gateway}}"></label><button class="btn">Simpan Gateway</button></form></section>
</div><div>
<section class="glass panel"><h2>YouTube API Key</h2><form method="post" action="/settings/youtube-key">
<label>{{if .HasAPIKey}}Sudah diisi. Tempel key baru untuk mengganti{{else}}Belum diisi. Diperlukan untuk pencarian YouTube{{end}}<input type="password" name="youtube_api_key" autocomplete="off" required></label><button class="btn">Simpan API Key</button></form></section>
<section class="glass panel"><h2>Ubah Password Master</h2><form method="post" action="/settings/password">
<label>Password lama<input type="password" name="old_password" autocomplete="off" required></label>
<label>Password baru (minimal {{.MinChars}} karakter)<input type="password" name="new_password" minlength="{{.MinChars}}" autocomplete="new-password" required></label>
<label>Ulangi password baru<input type="password" name="confirm" minlength="{{.MinChars}}" autocomplete="new-password" required></label>
<button class="btn">Ubah Password Master</button></form></section>
</div></div>
<dialog id="revokeSheet" class="sheet center-sheet" aria-labelledby="revokeTitle"><form method="dialog">
<h2 id="revokeTitle"></h2><p>HP itu harus scan QR Code lagi untuk memakai aplikasi.</p>
<div class="pairbtn"><button class="btn plain" value="no" autofocus>Batal</button><button class="btn danger" value="yes">Cabut Akses</button></div></form></dialog>
{{end}}
</main>
<script nonce="{{.Nonce}}">
{{if .LoggedIn}}
var sheet = document.getElementById("revokeSheet"), pending;
document.querySelectorAll("form[data-name]").forEach(function (f) {
  f.addEventListener("submit", function (e) {
    e.preventDefault();
    pending = f;
    document.getElementById("revokeTitle").textContent = "Cabut akses " + f.dataset.name + "?";
    sheet.returnValue = "no";
    sheet.showModal();
  });
});
sheet.addEventListener("close", function () { if (sheet.returnValue === "yes") pending.submit(); });
setTimeout(function () { location.replace("/settings?ok=expired"); }, 5 * 60 * 1000);
{{end}}
</script></body></html>`))
