package win

import (
	"bytes"
	"image"
	"image/png"
	"math"
	"runtime"
	"sync"

	"pc-billing/web"
)

type lockLine struct {
	text, face string
	top, size  int
}

// lockScreen is a finished picture of the lock screen plus the text to draw on it.
type lockScreen struct {
	w, h  int
	bgra  []byte
	lines []lockLine
}

type rgb struct{ r, g, b float64 }

func (c rgb) mix(o rgb, a float64) rgb {
	return rgb{c.r + (o.r-c.r)*a, c.g + (o.g-c.g)*a, c.b + (o.b-c.b)*a}
}

func fract(v float64) float64 { return v - math.Floor(v) }

// newLockScreen paints the same aurora and glass panel as .aurora and .glass in web/style.css.
func newLockScreen(w, h int) *lockScreen {
	w, h = max(w, 1), max(h, 1)
	s := &lockScreen{w: w, h: h, bgra: make([]byte, w*h*4)}
	fw, fh := float64(w), float64(h)
	scale := math.Min(fw/1920, fh/1080)
	px := func(v float64) int { return int(math.Round(v * scale)) }

	glow := func(x, y, cx, cy, rx, ry float64) float64 {
		return math.Max(0, 1-math.Hypot((x/fw-cx)/rx, (y/fh-cy)/ry))
	}
	panelW, panelH, radius := 760*scale, 460*scale, 56*scale
	row := func(y int) {
		for x := 0; x < w; x++ {
			fx, fy := float64(x)+0.5, float64(y)+0.5
			c := rgb{10, 86, 116}.mix(rgb{9, 40, 92}, 0.15*fx/fw+0.85*fy/fh)
			c = c.mix(rgb{11, 122, 120}, glow(fx, fy, 0.55, 0.88, 0.90, 0.40))
			c = c.mix(rgb{21, 112, 176}, glow(fx, fy, 1.00, 0.26, 0.80, 0.48))
			c = c.mix(rgb{18, 117, 86}, glow(fx, fy, 0.08, 0.12, 0.90, 0.46))

			// Distance to the edge of the rounded panel, negative inside.
			qx := math.Abs(fx-fw/2) - panelW/2 + radius
			qy := math.Abs(fy-fh/2) - panelH/2 + radius
			d := math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) + math.Min(math.Max(qx, qy), 0) - radius
			if inside := math.Min(1, math.Max(0, 0.5-d)); inside > 0 {
				diagonal := ((fx-fw/2)/panelW + (fy-fh/2)/panelH + 1) / 2
				p := c.mix(rgb{4, 33, 62}, 0.5).mix(rgb{255, 255, 255}, 0.16-0.12*diagonal)
				edge := math.Max(0, 1-math.Abs(d+1.2*scale)/(1.6*scale))
				p = p.mix(rgb{255, 255, 255}, edge*(0.15+0.5*math.Abs(1-2*diagonal)))
				c = c.mix(p, inside)
			}
			// Ordered noise below one colour step hides banding in the smooth gradient.
			n := fract(52.9829189 * fract(0.06711056*float64(x)+0.00583715*float64(y)))
			i := (y*w + x) * 4
			s.bgra[i], s.bgra[i+1], s.bgra[i+2], s.bgra[i+3] = uint8(c.b+n), uint8(c.g+n), uint8(c.r+n), 255
		}
	}
	// Every core paints its share of the rows, so locking feels instant.
	var wg sync.WaitGroup
	workers := runtime.NumCPU()
	for k := 0; k < workers; k++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for y := k; y < h; y += workers {
				row(y)
			}
		}()
	}
	wg.Wait()

	top := h/2 - px(230)
	s.drawIcon((w-px(172))/2, top+px(52), px(172))
	s.lines = []lockLine{
		{"PC Terkunci", "Segoe UI Light", top + px(238), max(px(68), 1)},
		{"Buka kunci lewat aplikasi Kontrol PC", "Segoe UI", top + px(350), max(px(28), 1)},
	}
	return s
}

// drawIcon shrinks the app icon to size and blends it in at x, y.
func (s *lockScreen) drawIcon(x0, y0, size int) {
	data, err := web.Assets.ReadFile("icons/icon-512.png")
	if err != nil || size < 1 {
		return
	}
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return
	}
	b := src.Bounds()
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if x0+x < 0 || x0+x >= s.w || y0+y < 0 || y0+y >= s.h {
				continue
			}
			area := image.Rect(x*b.Dx()/size, y*b.Dy()/size, max((x+1)*b.Dx()/size, x*b.Dx()/size+1), max((y+1)*b.Dy()/size, y*b.Dy()/size+1))
			var r, g, bl, a, n uint64
			for sy := area.Min.Y; sy < area.Max.Y; sy++ {
				for sx := area.Min.X; sx < area.Max.X; sx++ {
					cr, cg, cb, ca := src.At(b.Min.X+sx, b.Min.Y+sy).RGBA()
					r, g, bl, a, n = r+uint64(cr), g+uint64(cg), bl+uint64(cb), a+uint64(ca), n+1
				}
			}
			i := ((y0+y)*s.w + x0 + x) * 4
			rest := 0xffff - a/n
			for k, v := range [3]uint64{bl, g, r} {
				s.bgra[i+k] = uint8((v/n + uint64(s.bgra[i+k])*rest/255) >> 8)
			}
		}
	}
}
