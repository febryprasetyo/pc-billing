package web

import (
	"encoding/json"
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := fs.ReadFile(Assets, name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Semua file yang dirujuk halaman, manifest, dan service worker harus ikut di dalam binary,
// dengan versi yang sama supaya HP tidak memakai campuran file lama dan baru.
func TestReferencedAssetsAreEmbedded(t *testing.T) {
	html, sw, app := read(t, "index.html"), read(t, "sw.js"), read(t, "app.js")
	var manifest struct {
		Icons []struct{ Src string }
	}
	if err := json.Unmarshal([]byte(read(t, "manifest.json")), &manifest); err != nil {
		t.Fatal(err)
	}
	var refs []string
	for _, m := range regexp.MustCompile(`(?:href|src)="(/[^"]+)"`).FindAllStringSubmatch(html, -1) {
		refs = append(refs, m[1])
		if strings.Contains(m[1], "?v=") && !strings.Contains(sw, `"`+m[1]+`"`) {
			t.Errorf("sw.js does not cache %s", m[1])
		}
	}
	for _, m := range regexp.MustCompile(`"(/[\w./?=-]+)"`).FindAllStringSubmatch(sw, -1) {
		refs = append(refs, m[1])
	}
	for _, m := range regexp.MustCompile(`"(/vendor/[^"]+)"`).FindAllStringSubmatch(app, -1) {
		refs = append(refs, m[1])
	}
	for _, i := range manifest.Icons {
		refs = append(refs, i.Src)
	}
	if len(refs) < 10 {
		t.Fatalf("too few references found: %v", refs)
	}
	for _, r := range refs {
		name, _, _ := strings.Cut(strings.TrimPrefix(r, "/"), "?")
		if _, err := fs.Stat(Assets, name); err != nil {
			t.Errorf("%s: %v", r, err)
		}
	}
}
