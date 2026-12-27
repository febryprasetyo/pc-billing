package config

import (
	"os"
	"path/filepath"
	"testing"
)

// Config lama tanpa master_password_hash harus tetap utuh setelah password dibuat.
func TestOldConfigSurvivesMasterPasswordSetup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	old := `{"port":9000,"public_base_url":"http://gw:8765","youtube_api_key":"kunci",
"chrome_path":"c","youtube_app_id":"y","paired_devices":[{"id":"a","name":"HP Ibu","token_hash":"h1"},{"id":"b","name":"HP Ayah","token_hash":"h2"}]}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.MasterPasswordHash() != "" {
		t.Fatal("expected empty hash")
	}
	if err := s.SetMasterPasswordHash("hash"); err != nil {
		t.Fatal(err)
	}
	if dev, found, err := s.RemovePairedDevice("a"); !found || err != nil || dev.TokenHash != "h1" {
		t.Fatalf("remove: %+v %v %v", dev, found, err)
	}
	s, err = NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	devs := s.PairedDevices()
	if s.MasterPasswordHash() != "hash" || s.Port() != 9000 || s.PublicBaseURL() != "http://gw:8765" ||
		s.YouTubeAPIKey() != "kunci" || len(devs) != 1 || devs[0].ID != "b" || devs[0].TokenHash != "h2" {
		t.Fatalf("config changed unexpectedly: %+v", s.cfg)
	}
}
