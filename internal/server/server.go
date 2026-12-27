package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"pc-billing/internal/auth"
	"pc-billing/internal/config"
	"pc-billing/internal/timer"
	"pc-billing/internal/win"
	"pc-billing/internal/youtube"
	"pc-billing/web"
)

// wsCloseRevoked tells the phone that its access was removed.
const wsCloseRevoked = 4401

// StatePayload is pushed over WebSocket to connected phones.
type StatePayload struct {
	Timer            timer.Status   `json:"timer"`
	Audio            win.AudioState `json:"audio"`
	OverlayLocked    bool           `json:"overlay_locked"`
	YouTubeOpen      bool           `json:"youtube_open"`
	HasYouTubeAPIKey bool           `json:"has_youtube_api_key"`
}

// Server serves the embedded PWA, WebSocket state updates, and control APIs.
type Server struct {
	store    *config.Store
	auth     *auth.Manager
	timer    *timer.Engine
	osCtrl   win.OSController
	ytSearch *youtube.SearchClient
	ytPlayer *youtube.Player

	wsMu     sync.Mutex
	writeMu  sync.Mutex
	clients  map[*websocket.Conn]string // paired device ID
	upgrader websocket.Upgrader
}

// New creates and wires the HTTP/WebSocket Server.
func New(store *config.Store, authMgr *auth.Manager, osCtrl win.OSController) *Server {
	s := &Server{
		store:    store,
		auth:     authMgr,
		osCtrl:   osCtrl,
		ytSearch: youtube.NewSearchClient(),
		ytPlayer: youtube.NewPlayer(store, osCtrl),
		clients:  make(map[*websocket.Conn]string),
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool { return true },
		},
	}

	s.timer = timer.NewEngine(
		func(_ timer.Status) { s.BroadcastState() },
		func() { s.onTimerExpire() },
	)

	return s
}

// StartBackgroundSync polls PC audio & YouTube status so PC-side changes appear on the phone.
func (s *Server) StartBackgroundSync(stop <-chan struct{}) {
	go func() {
		ticker := time.NewTicker(1500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				s.BroadcastState()
			}
		}
	}()
}

// Handler builds the HTTP router.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Static embedded PWA assets
	staticFS, _ := fs.Sub(web.Assets, ".")
	fileServer := http.FileServer(http.FS(staticFS))
	mux.Handle("/", fileServer)

	// Localhost-only QR pairing
	mux.HandleFunc("/pair-view", localOnly(http.MethodGet, s.handlePairView))
	mux.HandleFunc("/pair-qr.png", localOnly(http.MethodGet, s.handlePairQR))
	mux.HandleFunc("/pair-status", localOnly(http.MethodGet, s.handlePairStatus))
	mux.HandleFunc("/pair-setup", localOnly(http.MethodPost, s.handlePairSetup))
	mux.HandleFunc("/pair-open", localOnly(http.MethodPost, s.handlePairOpen))
	mux.HandleFunc("/pair-cancel", localOnly(http.MethodPost, s.handlePairCancel))

	// Localhost-only settings with their own master password login
	mux.HandleFunc("/settings", localOnly(http.MethodGet, s.handleSettings))
	mux.HandleFunc("/settings/login", localOnly(http.MethodPost, s.handleSettingsLogin))
	mux.HandleFunc("/settings/logout", localOnly(http.MethodPost, s.needSettings(s.handleSettingsLogout)))
	mux.HandleFunc("/settings/revoke", localOnly(http.MethodPost, s.needSettings(s.handleSettingsRevoke)))
	mux.HandleFunc("/settings/gateway", localOnly(http.MethodPost, s.needSettings(s.handleSettingsGateway)))
	mux.HandleFunc("/settings/youtube-key", localOnly(http.MethodPost, s.needSettings(s.handleSettingsYouTubeKey)))
	mux.HandleFunc("/settings/password", localOnly(http.MethodPost, s.needSettings(s.handleSettingsPassword)))

	// Phone pairing: needs an active QR token, then the master password
	mux.HandleFunc("/api/pair/check", s.handlePairCheck)
	mux.HandleFunc("/api/pair", s.handlePair)

	// WebSocket endpoint
	mux.HandleFunc("/ws", s.handleWS)

	// Protected control endpoints
	mux.HandleFunc("/api/state", s.requireAuth(s.handleState))
	mux.HandleFunc("/api/timer/start", s.requireAuth(s.handleTimerStart))
	mux.HandleFunc("/api/timer/add", s.requireAuth(s.handleTimerAdd))
	mux.HandleFunc("/api/timer/pause", s.requireAuth(s.handleTimerPause))
	mux.HandleFunc("/api/timer/resume", s.requireAuth(s.handleTimerResume))
	mux.HandleFunc("/api/timer/stop", s.requireAuth(s.handleTimerStop))

	mux.HandleFunc("/api/volume", s.requireAuth(s.handleVolume))
	mux.HandleFunc("/api/mute", s.requireAuth(s.handleMute))

	mux.HandleFunc("/api/power/sleep", s.requireAuth(s.handleSleep))
	mux.HandleFunc("/api/power/shutdown", s.requireAuth(s.handleShutdown))

	mux.HandleFunc("/api/lock/overlay", s.requireAuth(s.handleLockOverlay))
	mux.HandleFunc("/api/lock/unlock", s.requireAuth(s.handleUnlockOverlay))
	mux.HandleFunc("/api/lock/windows", s.requireAuth(s.handleLockWindows))

	mux.HandleFunc("/api/youtube/open", s.requireAuth(s.handleYouTubeOpen))
	mux.HandleFunc("/api/youtube/search", s.requireAuth(s.handleYouTubeSearch))
	mux.HandleFunc("/api/youtube/play", s.requireAuth(s.handleYouTubePlay))
	mux.HandleFunc("/api/youtube/play-pause", s.requireAuth(s.handlePlayPause))
	mux.HandleFunc("/api/youtube/fullscreen", s.requireAuth(s.handleFullscreen))
	mux.HandleFunc("/api/system/update", s.requireAuth(s.handleSelfUpdate))

	return mux
}

func (s *Server) currentState() StatePayload {
	audio, err := s.osCtrl.GetAudio()
	if err != nil {
		audio = win.AudioState{Volume: 0, Muted: false}
	}
	return StatePayload{
		Timer:            s.timer.Status(),
		Audio:            audio,
		OverlayLocked:    s.osCtrl.IsOverlayLocked(),
		YouTubeOpen:      s.osCtrl.IsYouTubeOpen(),
		HasYouTubeAPIKey: s.store.HasYouTubeAPIKey(),
	}
}

// BroadcastState sends the current state to all connected WebSocket clients.
func (s *Server) BroadcastState() {
	payload, err := json.Marshal(s.currentState())
	if err != nil {
		return
	}
	s.wsMu.Lock()
	conns := make([]*websocket.Conn, 0, len(s.clients))
	for c := range s.clients {
		conns = append(conns, c)
	}
	s.wsMu.Unlock()

	for _, c := range conns {
		s.writeMu.Lock()
		err := c.WriteMessage(websocket.TextMessage, payload)
		s.writeMu.Unlock()
		if err != nil {
			s.wsMu.Lock()
			delete(s.clients, c)
			s.wsMu.Unlock()
			_ = c.Close()
		}
	}
}

// disconnectDevice closes the live connections of a revoked phone.
func (s *Server) disconnectDevice(deviceID string) {
	var conns []*websocket.Conn
	s.wsMu.Lock()
	for c, id := range s.clients {
		if id == deviceID {
			conns = append(conns, c)
			delete(s.clients, c)
		}
	}
	s.wsMu.Unlock()
	msg := websocket.FormatCloseMessage(wsCloseRevoked, "akses dicabut")
	for _, c := range conns {
		_ = c.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
		_ = c.Close()
	}
}

func (s *Server) onTimerExpire() {
	_ = s.osCtrl.PlayPauseMedia()
	_ = s.osCtrl.Sleep()
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		dev, ok := s.auth.Device(extractToken(r))
		if !ok {
			writeError(w, http.StatusUnauthorized, "perlu pemasangan HP terlebih dahulu")
			return
		}
		// Volume tidak dicatat: slider mengirim banyak permintaan.
		if r.Method == http.MethodPost && r.URL.Path != "/api/volume" {
			log.Printf("perintah: nama=%q id=%s %s", dev.Name, dev.ID, r.URL.Path)
		}
		next(w, r)
	}
}

func extractToken(r *http.Request) string {
	hdr := r.Header.Get("Authorization")
	if strings.HasPrefix(hdr, "Bearer ") {
		return strings.TrimPrefix(hdr, "Bearer ")
	}
	return r.URL.Query().Get("token")
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	token := extractToken(r)
	dev, ok := s.auth.Device(token)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	s.wsMu.Lock()
	s.clients[conn] = dev.ID
	s.wsMu.Unlock()

	// Akses bisa dicabut di antara pemeriksaan token dan pendaftaran koneksi.
	if !s.auth.ValidateToken(token) {
		s.disconnectDevice(dev.ID)
	}

	if initial, err := json.Marshal(s.currentState()); err == nil {
		s.writeMu.Lock()
		_ = conn.WriteMessage(websocket.TextMessage, initial)
		s.writeMu.Unlock()
	}

	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			break
		}
	}

	s.wsMu.Lock()
	delete(s.clients, conn)
	s.wsMu.Unlock()
	_ = conn.Close()
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.currentState())
}

func (s *Server) handleTimerStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Minutes int `json:"minutes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "format tidak valid")
		return
	}
	if err := s.timer.Start(req.Minutes); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.currentState())
}

func (s *Server) handleTimerAdd(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Minutes int `json:"minutes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "format tidak valid")
		return
	}
	if err := s.timer.AddMinutes(req.Minutes); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.currentState())
}

func (s *Server) handleTimerPause(w http.ResponseWriter, r *http.Request) {
	if err := s.timer.Pause(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.currentState())
}

func (s *Server) handleTimerResume(w http.ResponseWriter, r *http.Request) {
	if err := s.timer.Resume(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.currentState())
}

func (s *Server) handleTimerStop(w http.ResponseWriter, r *http.Request) {
	s.timer.Stop()
	writeJSON(w, http.StatusOK, s.currentState())
}

func (s *Server) handleVolume(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Volume int `json:"volume"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "format tidak valid")
		return
	}
	if err := s.osCtrl.SetVolume(req.Volume); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.BroadcastState()
	writeJSON(w, http.StatusOK, s.currentState())
}

func (s *Server) handleMute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Muted bool `json:"muted"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "format tidak valid")
		return
	}
	if err := s.osCtrl.SetMute(req.Muted); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.BroadcastState()
	writeJSON(w, http.StatusOK, s.currentState())
}

func (s *Server) handleSleep(w http.ResponseWriter, r *http.Request) {
	s.timer.Stop()
	_ = s.osCtrl.PlayPauseMedia()
	writeJSON(w, http.StatusOK, map[string]string{"status": "sleeping"})
	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = s.osCtrl.Sleep()
	}()
}

func (s *Server) handleShutdown(w http.ResponseWriter, r *http.Request) {
	s.timer.Stop()
	writeJSON(w, http.StatusOK, map[string]string{"status": "shutting_down"})
	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = s.osCtrl.Shutdown()
	}()
}

func (s *Server) handleLockOverlay(w http.ResponseWriter, r *http.Request) {
	if err := s.osCtrl.ShowLockOverlay(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.BroadcastState()
	writeJSON(w, http.StatusOK, s.currentState())
}

func (s *Server) handleUnlockOverlay(w http.ResponseWriter, r *http.Request) {
	if err := s.osCtrl.HideLockOverlay(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.BroadcastState()
	writeJSON(w, http.StatusOK, s.currentState())
}

func (s *Server) handleLockWindows(w http.ResponseWriter, r *http.Request) {
	if err := s.osCtrl.LockWindows(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "locked"})
}

func (s *Server) handleYouTubeOpen(w http.ResponseWriter, r *http.Request) {
	if err := s.ytPlayer.OpenApp(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.BroadcastState()
	writeJSON(w, http.StatusOK, map[string]string{"status": "opened"})
}

func (s *Server) handleYouTubeSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	items, err := s.ytSearch.Search(r.Context(), s.store.YouTubeAPIKey(), q)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleYouTubePlay(w http.ResponseWriter, r *http.Request) {
	var req struct {
		VideoID string `json:"video_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "format tidak valid")
		return
	}
	if err := s.ytPlayer.PlayVideo(req.VideoID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.BroadcastState()
	writeJSON(w, http.StatusOK, map[string]string{"status": "playing"})
}

func (s *Server) handlePlayPause(w http.ResponseWriter, r *http.Request) {
	if err := s.osCtrl.PlayPauseMedia(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "toggled"})
}

func (s *Server) handleFullscreen(w http.ResponseWriter, r *http.Request) {
	if err := s.osCtrl.ToggleYouTubeFullscreen(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "toggled"})
}

func (s *Server) handleSelfUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	base := strings.TrimRight(strings.TrimSpace(s.store.PublicBaseURL()), "/")
	if base == "" {
		writeError(w, http.StatusBadRequest, "Gateway URL belum diatur di PC Windows")
		return
	}
	exePath, err := os.Executable()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Get(base + "/download/pc-billing.exe.sha256")
	if err != nil {
		writeError(w, http.StatusBadGateway, "gagal cek versi di gateway: "+err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("gateway status %d", resp.StatusCode))
		return
	}
	var sumResp struct {
		SHA256 string `json:"sha256"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&sumResp); err != nil || sumResp.SHA256 == "" {
		writeError(w, http.StatusBadGateway, "respon sha256 gateway tidak valid")
		return
	}

	if curHash, err := fileSHA256(exePath); err == nil && curHash == sumResp.SHA256 {
		writeJSON(w, http.StatusOK, map[string]string{"status": "up_to_date", "message": "Sudah versi terbaru"})
		return
	}

	dlResp, err := client.Get(base + "/download/pc-billing.exe")
	if err != nil {
		writeError(w, http.StatusBadGateway, "gagal mengunduh update: "+err.Error())
		return
	}
	defer dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("gagal mengunduh update (status %d)", dlResp.StatusCode))
		return
	}

	newPath := exePath + ".new"
	out, err := os.OpenFile(newPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(out, h), dlResp.Body)
	_ = out.Close()
	if copyErr != nil {
		_ = os.Remove(newPath)
		writeError(w, http.StatusInternalServerError, copyErr.Error())
		return
	}
	if hex.EncodeToString(h.Sum(nil)) != sumResp.SHA256 {
		_ = os.Remove(newPath)
		writeError(w, http.StatusBadGateway, "checksum file update tidak cocok")
		return
	}

	oldPath := exePath + ".old"
	_ = os.Remove(oldPath)
	if err := os.Rename(exePath, oldPath); err != nil {
		_ = os.Remove(newPath)
		writeError(w, http.StatusInternalServerError, "gagal rename exe lama: "+err.Error())
		return
	}
	if err := os.Rename(newPath, exePath); err != nil {
		_ = os.Rename(oldPath, exePath)
		writeError(w, http.StatusInternalServerError, "gagal pasang exe baru: "+err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "updating", "message": "Update terpasang, me-restart agent..."})
	go func() {
		time.Sleep(250 * time.Millisecond)
		_ = exec.Command(exePath).Start()
		os.Exit(0)
	}()
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// LocalLANIP returns the preferred private LAN IPv4 address (skipping Tailscale/CGNAT when possible).
func LocalLANIP() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "127.0.0.1"
	}
	var fallback string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		name := strings.ToLower(iface.Name)
		isVirtual := strings.Contains(name, "tailscale") || strings.Contains(name, "vethernet") || strings.Contains(name, "docker")
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipnet.IP.To4()
			if ip4 == nil {
				continue
			}
			if !isVirtual && ip4.IsPrivate() && !isCGNAT(ip4) {
				return ip4.String()
			}
			if fallback == "" {
				fallback = ip4.String()
			}
		}
	}
	if fallback != "" {
		return fallback
	}
	return "127.0.0.1"
}

func isCGNAT(ip net.IP) bool {
	return len(ip) == 4 && ip[0] == 100 && ip[1] >= 64 && ip[1] <= 127
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
