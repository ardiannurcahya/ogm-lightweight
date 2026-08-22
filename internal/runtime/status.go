package runtime

import (
	"sync"
	"time"
)

// UptimeTracker tracks service startup time and calculates total uptime safely.
type UptimeTracker struct {
	mu        sync.RWMutex
	startTime time.Time
	running   bool
}

// NewUptimeTracker initializes and starts a new UptimeTracker instance.
func NewUptimeTracker() *UptimeTracker {
	return &UptimeTracker{
		startTime: time.Now().UTC(),
		running:   true,
	}
}

// Uptime returns the elapsed time since the tracker started.
func (u *UptimeTracker) Uptime() time.Duration {
	u.mu.RLock()
	defer u.mu.RUnlock()

	if !u.running {
		return 0
	}
	return time.Since(u.startTime)
}

// IsRunning returns whether the tracker is actively tracking runtime.
func (u *UptimeTracker) IsRunning() bool {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.running
}

// Stop marks the tracker as stopped.
func (u *UptimeTracker) Stop() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.running = false
}
