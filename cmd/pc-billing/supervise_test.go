package main

import (
	"testing"
	"time"
)

func TestSuperviseRestartsUntilCleanExit(t *testing.T) {
	codes := []int{2, 1, 0, 2}
	runs, sleeps := 0, 0
	supervise(func() int { runs++; return codes[runs-1] }, func(time.Duration) { sleeps++ })
	if runs != 3 || sleeps != 2 {
		t.Fatalf("runs=%d sleeps=%d, want 3 and 2", runs, sleeps)
	}
}
