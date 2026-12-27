package win

import "testing"

func TestLockScreenFitsAnyScreen(t *testing.T) {
	for _, size := range [][2]int{{1920, 1080}, {1366, 768}, {1080, 1920}, {3440, 1440}, {1, 1}, {0, 0}} {
		s := newLockScreen(size[0], size[1])
		if len(s.bgra) != s.w*s.h*4 {
			t.Fatalf("%v: %d bytes", size, len(s.bgra))
		}
		for i := 3; i < len(s.bgra); i += 4 {
			if s.bgra[i] != 255 {
				t.Fatalf("%v: pixel %d is not opaque", size, i/4)
			}
		}
		for _, l := range s.lines {
			if s.h >= 768 && l.top+l.size > s.h {
				t.Errorf("%v: %q is outside the screen", size, l.text)
			}
		}
	}
}
