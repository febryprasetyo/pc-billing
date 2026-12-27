package youtube

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"pc-billing/internal/config"
	"pc-billing/internal/win"
)

func TestValidateVideoID(t *testing.T) {
	valid := []string{"dQw4w9WgXcQ", "abc_123-XYZ"}
	for _, id := range valid {
		if !ValidateVideoID(id) {
			t.Fatalf("expected valid ID: %s", id)
		}
	}
	invalid := []string{"", "short", "https://evil.com", "dQw4w9WgXcQ&evil=1", "123456789012"}
	for _, id := range invalid {
		if ValidateVideoID(id) {
			t.Fatalf("expected invalid ID: %s", id)
		}
	}
}

func TestFormatISO8601Duration(t *testing.T) {
	cases := map[string]string{
		"PT3M20S":   "3:20",
		"PT12M5S":   "12:05",
		"PT1H2M3S":  "1:02:03",
		"PT45S":     "0:45",
		"INVALID":   "",
	}
	for in, want := range cases {
		if got := FormatISO8601Duration(in); got != want {
			t.Fatalf("FormatISO8601Duration(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSearchQuotaAndResults(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			if r.URL.Query().Get("safeSearch") != "strict" {
				t.Fatalf("expected safeSearch=strict, got %s", r.URL.Query().Get("safeSearch"))
			}
			if r.URL.Query().Get("q") == "quota" {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":{"errors":[{"reason":"quotaExceeded"}]}}`))
				return
			}
			_, _ = w.Write([]byte(`{
				"items": [{
					"id": {"videoId": "dQw4w9WgXcQ"},
					"snippet": {
						"title": "Lagu Anak &amp; Bermain",
						"channelTitle": "Channel Anak",
						"thumbnails": {"medium": {"url": "https://img.example/1.jpg"}}
					}
				}]
			}`))
		case "/videos":
			_, _ = w.Write([]byte(`{
				"items": [{"id": "dQw4w9WgXcQ", "contentDetails": {"duration": "PT3M20S"}}]
			}`))
		}
	}))
	defer srv.Close()

	client := NewSearchClient()
	client.baseURL = srv.URL

	if _, err := client.Search(context.Background(), "", "lagu"); err != ErrNoAPIKey {
		t.Fatalf("expected ErrNoAPIKey, got %v", err)
	}
	if _, err := client.Search(context.Background(), "key", "quota"); err != ErrQuotaExceeded {
		t.Fatalf("expected ErrQuotaExceeded, got %v", err)
	}

	res, err := client.Search(context.Background(), "key", "lagu anak")
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(res) != 1 || res[0].Title != "Lagu Anak & Bermain" || res[0].Duration != "3:20" {
		t.Fatalf("unexpected search results: %+v", res)
	}
}

func TestPlayerRejectsInvalidID(t *testing.T) {
	store, _ := config.NewStore(filepath.Join(t.TempDir(), "config.json"))
	player := NewPlayer(store, win.NewMockController())
	if err := player.PlayVideo("https://bad.url"); err != ErrInvalidVideoID {
		t.Fatalf("expected ErrInvalidVideoID, got %v", err)
	}
}
