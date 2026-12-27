package timer

import (
	"errors"
	"sync"
	"time"
)

const (
	MinMinutes = 1
	MaxMinutes = 240
)

type State string

const (
	StateIdle    State = "IDLE"
	StateRunning State = "RUNNING"
	StatePaused  State = "PAUSED"
)

var (
	ErrInvalidDuration = errors.New("durasi harus antara 1 sampai 240 menit")
	ErrAlreadyRunning  = errors.New("timer sudah berjalan")
	ErrNotRunning      = errors.New("timer tidak sedang berjalan")
	ErrNotPaused       = errors.New("timer tidak sedang dijeda")
	ErrNotActive       = errors.New("timer belum dimulai")
)

// Status represents a snapshot of the PC timer state.
type Status struct {
	State            State `json:"state"`
	RemainingSeconds int   `json:"remaining_seconds"`
	TotalSeconds     int   `json:"total_seconds"`
}

// Engine manages the PC-wide countdown timer independent of OS calls.
type Engine struct {
	mu           sync.Mutex
	state        State
	remainingSec int
	totalSec     int
	stopTicker   chan struct{}
	tickInterval time.Duration
	onUpdate     func(Status)
	onExpire     func()
}

// NewEngine creates a timer Engine with callbacks for state updates and expiration.
func NewEngine(onUpdate func(Status), onExpire func()) *Engine {
	return &Engine{
		state:        StateIdle,
		tickInterval: time.Second,
		onUpdate:     onUpdate,
		onExpire:     onExpire,
	}
}

// Status returns the current timer snapshot.
func (e *Engine) Status() Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.snapshotLocked()
}

// Start begins a new countdown for the given minutes (1..240).
func (e *Engine) Start(minutes int) error {
	if minutes < MinMinutes || minutes > MaxMinutes {
		return ErrInvalidDuration
	}
	e.mu.Lock()
	if e.state != StateIdle {
		e.mu.Unlock()
		return ErrAlreadyRunning
	}
	e.state = StateRunning
	e.remainingSec = minutes * 60
	e.totalSec = minutes * 60
	e.startTickerLocked()
	snap := e.snapshotLocked()
	e.mu.Unlock()

	e.emitUpdate(snap)
	return nil
}

// AddMinutes adds delta minutes to an active (RUNNING or PAUSED) timer.
func (e *Engine) AddMinutes(delta int) error {
	if delta <= 0 {
		return ErrInvalidDuration
	}
	e.mu.Lock()
	if e.state == StateIdle {
		e.mu.Unlock()
		return ErrNotActive
	}
	addSec := delta * 60
	maxSec := MaxMinutes * 60
	e.remainingSec += addSec
	if e.remainingSec > maxSec {
		e.remainingSec = maxSec
	}
	e.totalSec += addSec
	if e.totalSec > maxSec {
		e.totalSec = maxSec
	}
	snap := e.snapshotLocked()
	e.mu.Unlock()

	e.emitUpdate(snap)
	return nil
}

// Pause pauses the countdown without stopping media playback.
func (e *Engine) Pause() error {
	e.mu.Lock()
	if e.state != StateRunning {
		e.mu.Unlock()
		return ErrNotRunning
	}
	e.state = StatePaused
	e.stopTickerLocked()
	snap := e.snapshotLocked()
	e.mu.Unlock()

	e.emitUpdate(snap)
	return nil
}

// Resume resumes a paused countdown.
func (e *Engine) Resume() error {
	e.mu.Lock()
	if e.state != StatePaused {
		e.mu.Unlock()
		return ErrNotPaused
	}
	e.state = StateRunning
	e.startTickerLocked()
	snap := e.snapshotLocked()
	e.mu.Unlock()

	e.emitUpdate(snap)
	return nil
}

// Stop cancels the timer and resets to IDLE without triggering expiration.
func (e *Engine) Stop() {
	e.mu.Lock()
	e.stopTickerLocked()
	e.state = StateIdle
	e.remainingSec = 0
	e.totalSec = 0
	snap := e.snapshotLocked()
	e.mu.Unlock()

	e.emitUpdate(snap)
}

func (e *Engine) snapshotLocked() Status {
	return Status{
		State:            e.state,
		RemainingSeconds: e.remainingSec,
		TotalSeconds:     e.totalSec,
	}
}

func (e *Engine) startTickerLocked() {
	e.stopTickerLocked()
	stopCh := make(chan struct{})
	e.stopTicker = stopCh
	interval := e.tickInterval
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				e.tick()
			}
		}
	}()
}

func (e *Engine) stopTickerLocked() {
	if e.stopTicker != nil {
		close(e.stopTicker)
		e.stopTicker = nil
	}
}

func (e *Engine) tick() {
	e.mu.Lock()
	if e.state != StateRunning {
		e.mu.Unlock()
		return
	}
	e.remainingSec--
	if e.remainingSec <= 0 {
		e.stopTickerLocked()
		e.state = StateIdle
		e.remainingSec = 0
		e.totalSec = 0
		snap := e.snapshotLocked()
		e.mu.Unlock()

		e.emitUpdate(snap)
		if e.onExpire != nil {
			e.onExpire()
		}
		return
	}
	snap := e.snapshotLocked()
	e.mu.Unlock()

	e.emitUpdate(snap)
}

func (e *Engine) emitUpdate(s Status) {
	if e.onUpdate != nil {
		e.onUpdate(s)
	}
}
