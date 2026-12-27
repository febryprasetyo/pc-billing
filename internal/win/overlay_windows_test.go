package win

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"
	"time"
	"unsafe"
)

// TestPaintLockScreen paints into memory only, so nothing appears on the screen.
// Set LOCKSCREEN_PNG to a path to keep the picture.
func TestPaintLockScreen(t *testing.T) {
	const w, h = 1920, 1080
	createDC, createDIB := modGdi32.NewProc("CreateCompatibleDC"), modGdi32.NewProc("CreateDIBSection")
	hdc, _, _ := createDC.Call(0)
	bi := bitmapInfoHeader{size: 40, width: w, height: -h, planes: 1, bitCount: 32}
	var bits unsafe.Pointer
	bmp, _, err := createDIB.Call(hdc, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 {
		t.Fatal(err)
	}
	defer procDeleteObject.Call(bmp)
	procSelectObject.Call(hdc, bmp)

	start := time.Now()
	s := newLockScreen(w, h)
	t.Logf("painted in %v", time.Since(start))
	paintLockScreen(hdc, s)
	got := unsafe.Slice((*byte)(bits), w*h*4)
	same, text := 0, 0
	for i := 0; i < len(got); i += 4 {
		if got[i] == s.bgra[i] && got[i+1] == s.bgra[i+1] && got[i+2] == s.bgra[i+2] {
			same++
		} else {
			text++
		}
	}
	if same < w*h*9/10 || text < 1000 {
		t.Fatalf("picture or text missing: same=%d text=%d", same, text)
	}
	if path := os.Getenv("LOCKSCREEN_PNG"); path != "" {
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for i := 0; i < w*h; i++ {
			img.SetRGBA(i%w, i/w, color.RGBA{got[i*4+2], got[i*4+1], got[i*4], 255})
		}
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}
}
