package timer

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestTimerValidationAndLifecycle(t *testing.T) {
	var expired atomic.Bool
	e := NewEngine(nil, func() { expired.Store(true) })
	e.tickInterval = 10 * time.Millisecond

	if err := e.Start(0); err != ErrInvalidDuration {
		t.Fatalf("expected ErrInvalidDuration for 0, got %v", err)
	}
	if err := e.Start(241); err != ErrInvalidDuration {
		t.Fatalf("expected ErrInvalidDuration for 241, got %v", err)
	}

	if err := e.Start(1); err != nil {
		t.Fatalf("Start(1): %v", err)
	}
	if err := e.Start(2); err != ErrAlreadyRunning {
		t.Fatalf("expected ErrAlreadyRunning, got %v", err)
	}

	if err := e.AddMinutes(10); err != nil {
		t.Fatalf("AddMinutes(10): %v", err)
	}
	if st := e.Status(); st.RemainingSeconds != 11*60 {
		t.Fatalf("expected 660s, got %d", st.RemainingSeconds)
	}

	if err := e.Pause(); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	if st := e.Status(); st.State != StatePaused {
		t.Fatalf("expected PAUSED, got %s", st.State)
	}

	if err := e.Resume(); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if st := e.Status(); st.State != StateRunning {
		t.Fatalf("expected RUNNING, got %s", st.State)
	}

	e.Stop()
	st := e.Status()
	if st.State != StateIdle || st.RemainingSeconds != 0 {
		t.Fatalf("expected IDLE/0 after Stop, got %+v", st)
	}
	time.Sleep(30 * time.Millisecond)
	if expired.Load() {
		t.Fatal("Stop must not trigger onExpire")
	}
}

func TestTimerExpirationFiresCallback(t *testing.T) {
	done := make(chan struct{}, 1)
	e := NewEngine(nil, func() {
		done <- struct{}{}
	})
	e.tickInterval = 2 * time.Millisecond

	e.mu.Lock()
	e.state = StateRunning
	e.remainingSec = 3
	e.totalSec = 3
	e.startTickerLocked()
	e.mu.Unlock()

	select {
	case <-done:
		st := e.Status()
		if st.State != StateIdle || st.RemainingSeconds != 0 {
			t.Fatalf("expected IDLE/0 after expire, got %+v", st)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("timed out waiting for timer expiration")
	}
}
