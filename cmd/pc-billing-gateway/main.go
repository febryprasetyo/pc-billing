package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"pc-billing/internal/wol"
	"pc-billing/web"
)

type GatewayConfig struct {
	ListenPort    int      `json:"listen_port"`
	TargetURL     string   `json:"target_url"`
	TargetMAC     string   `json:"target_mac"`
	BroadcastAddr string   `json:"broadcast_addr"`
	DistDir       string   `json:"dist_dir"`
	TokenHashes   []string `json:"token_hashes"`
}

type gatewayStore struct {
	mu   sync.RWMutex
	path string
	cfg  GatewayConfig
}

func defaultGatewayConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "pc-billing", "gateway.json"), nil
}

func loadGatewayStore(path string) (*gatewayStore, error) {
	s := &gatewayStore{
		path: path,
		cfg: GatewayConfig{
			ListenPort:    8765,
			TargetURL:     "http://192.168.1.100:8765",
			TargetMAC:     "",
			BroadcastAddr: "255.255.255.255:9",
			DistDir:       "dist",
		},
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if saveErr := s.save(); saveErr != nil {
				return nil, saveErr
			}
			return s, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(data, &s.cfg); err != nil {
		return nil, err
	}
	if s.cfg.ListenPort <= 0 {
		s.cfg.ListenPort = 8765
	}
	if s.cfg.BroadcastAddr == "" {
		s.cfg.BroadcastAddr = "255.255.255.255:9"
	}
	if s.cfg.DistDir == "" {
		s.cfg.DistDir = "dist"
	}
	return s, nil
}

func (s *gatewayStore) save() error {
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

func (s *gatewayStore) addToken(rawToken string) error {
	sum := sha256.Sum256([]byte(rawToken))
	h := hex.EncodeToString(sum[:])

	s.mu.Lock()
	for _, existing := range s.cfg.TokenHashes {
		if existing == h {
			s.mu.Unlock()
			return nil
		}
	}
	s.cfg.TokenHashes = append(s.cfg.TokenHashes, h)
	s.mu.Unlock()
	return s.save()
}

func (s *gatewayStore) validateToken(rawToken string) bool {
	if rawToken == "" {
		return false
	}
	sum := sha256.Sum256([]byte(rawToken))
	cand := hex.EncodeToString(sum[:])
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, h := range s.cfg.TokenHashes {
		if len(cand) == len(h) && subtle.ConstantTimeCompare([]byte(cand), []byte(h)) == 1 {
			return true
		}
	}
	return false
}

// removeToken forgets a phone whose access was revoked on the PC.
func (s *gatewayStore) removeToken(rawToken string) error {
	sum := sha256.Sum256([]byte(rawToken))
	return s.removeHash(hex.EncodeToString(sum[:]))
}

func (s *gatewayStore) removeHash(h string) error {
	s.mu.Lock()
	kept := make([]string, 0, len(s.cfg.TokenHashes))
	for _, existing := range s.cfg.TokenHashes {
		if existing != h {
			kept = append(kept, existing)
		}
	}
	changed := len(kept) != len(s.cfg.TokenHashes)
	s.cfg.TokenHashes = kept
	s.mu.Unlock()
	if !changed {
		return nil
	}
	return s.save()
}

func requestToken(r *http.Request) string {
	if tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		return tok
	}
	return r.URL.Query().Get("token")
}

func newGatewayHandler(store *gatewayStore, sendWake func(mac, bcast string) error) (http.Handler, error) {
	store.mu.RLock()
	targetRaw := store.cfg.TargetURL
	store.mu.RUnlock()

	targetURL, err := url.Parse(targetRaw)
	if err != nil {
		return nil, fmt.Errorf("target_url tidak valid: %w", err)
	}

	proxy := httputil.NewSingleHostReverseProxy(targetURL)
	proxy.Transport = &http.Transport{
		DialContext: (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		// PC tidur dan HP ini sudah dicabut (atau tidak pernah dipasangkan): kembalikan ke mode scan.
		if tok := requestToken(r); tok != "" && !store.validateToken(tok) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "perlu pemasangan HP terlebih dahulu"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":"PC Windows sedang tidur atau tidak terjangkau"}`))
	}

	// PC menolak token: aksesnya sudah dicabut, jadi HP itu juga tidak boleh membangunkan PC.
	proxy.ModifyResponse = func(resp *http.Response) error {
		if resp.StatusCode == http.StatusUnauthorized {
			if tok := requestToken(resp.Request); store.validateToken(tok) {
				if err := store.removeToken(tok); err != nil {
					log.Printf("hapus token yang dicabut: %v", err)
				}
			}
		}
		return nil
	}

	staticFS, _ := fs.Sub(web.Assets, ".")
	fileServer := http.FileServer(http.FS(staticFS))

	mux := http.NewServeMux()
	mux.HandleFunc("/api/gateway/status", func(w http.ResponseWriter, r *http.Request) {
		store.mu.RLock()
		mac := store.cfg.TargetMAC
		store.mu.RUnlock()
		writeJSON(w, http.StatusOK, map[string]any{
			"gateway":        true,
			"wol_configured": strings.TrimSpace(mac) != "",
		})
	})

	// Langkah scan dari HP yang belum terpasang, jadi tanpa token. Dibatasi supaya log tidak bisa dibanjiri.
	var scanLogMu sync.Mutex
	var scanLogStart time.Time
	var scanLogCount int
	mux.HandleFunc("/api/gateway/scan-log", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 300))
		scanLogMu.Lock()
		if time.Since(scanLogStart) > time.Minute {
			scanLogStart, scanLogCount = time.Now(), 0
		}
		scanLogCount++
		allowed := scanLogCount <= 60
		scanLogMu.Unlock()
		if allowed {
			log.Printf("scan HP: %q", body)
		}
		w.WriteHeader(http.StatusNoContent)
	})

	// Dipanggil PC saat akses HP dicabut. Hash token hanya diketahui PC dan gateway,
	// dan jawabannya selalu sama supaya tidak bisa dipakai untuk menebak.
	mux.HandleFunc("/api/gateway/forget", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		var req struct {
			TokenHash string `json:"token_hash"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil || req.TokenHash == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "format tidak valid"})
			return
		}
		if err := store.removeHash(req.TokenHash); err != nil {
			log.Printf("hapus token yang dicabut: %v", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal menyimpan"})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("/download/pc-billing.exe", func(w http.ResponseWriter, r *http.Request) {
		store.mu.RLock()
		distDir := store.cfg.DistDir
		store.mu.RUnlock()
		exePath := filepath.Join(distDir, "pc-billing.exe")
		http.ServeFile(w, r, exePath)
	})

	mux.HandleFunc("/download/pc-billing.exe.sha256", func(w http.ResponseWriter, r *http.Request) {
		store.mu.RLock()
		distDir := store.cfg.DistDir
		store.mu.RUnlock()
		exePath := filepath.Join(distDir, "pc-billing.exe")
		f, err := os.Open(exePath)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "pc-billing.exe tidak ditemukan"})
			return
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"sha256": hex.EncodeToString(h.Sum(nil))})
	})

	mux.HandleFunc("/api/wake", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !store.validateToken(tok) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "perlu pemasangan HP terlebih dahulu"})
			return
		}
		store.mu.RLock()
		mac := store.cfg.TargetMAC
		bcast := store.cfg.BroadcastAddr
		store.mu.RUnlock()
		if strings.TrimSpace(mac) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "target_mac belum diisi di gateway.json"})
			return
		}
		if err := sendWake(mac, bcast); err != nil {
			log.Printf("sinyal menyalakan PC gagal: %v", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		log.Printf("sinyal menyalakan PC dikirim ke %s lewat %s", mac, bcast)
		writeJSON(w, http.StatusOK, map[string]string{"status": "wake_sent"})
	})

	mux.HandleFunc("/api/pair", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			proxy.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<10))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "gagal membaca body"})
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, strings.TrimRight(targetRaw, "/")+"/api/pair", bytes.NewReader(body))
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "PC tidak terjangkau"})
			return
		}
		req.Header.Set("Content-Type", "application/json")
		client := &http.Client{Timeout: 10 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "PC Windows sedang tidur atau tidak terjangkau"})
			return
		}
		defer resp.Body.Close()

		respBytes, _ := io.ReadAll(resp.Body)
		if resp.StatusCode == http.StatusOK {
			var parsed struct {
				Token string `json:"token"`
			}
			if json.Unmarshal(respBytes, &parsed) == nil && parsed.Token != "" {
				if err := store.addToken(parsed.Token); err != nil {
					log.Printf("simpan token HP: %v", err)
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(respBytes)
	})

	mux.Handle("/api/", proxy)
	mux.Handle("/ws", proxy)
	mux.Handle("/", fileServer)

	return mux, nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func main() {
	cfgPath, err := defaultGatewayConfigPath()
	if err != nil {
		log.Fatalf("config path: %v", err)
	}
	store, err := loadGatewayStore(cfgPath)
	if err != nil {
		log.Fatalf("load gateway config: %v", err)
	}

	handler, err := newGatewayHandler(store, wol.SendMagicPacket)
	if err != nil {
		log.Fatalf("init gateway: %v", err)
	}

	store.mu.RLock()
	port := store.cfg.ListenPort
	target := store.cfg.TargetURL
	mac := store.cfg.TargetMAC
	store.mu.RUnlock()

	log.Printf("pc-billing-gateway listening on :%d -> %s (WoL MAC: %q, config: %s)", port, target, mac, cfgPath)
	if err := http.ListenAndServe(fmt.Sprintf(":%d", port), handler); err != nil {
		log.Fatalf("gateway server: %v", err)
	}
}
