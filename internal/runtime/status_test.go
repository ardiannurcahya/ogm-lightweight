package runtime

import (
	"testing"
	"time"
)

func TestUptimeTracker(t *testing.T) {
	tracker := NewUptimeTracker()
	if !tracker.IsRunning() {
		t.Fatalf("expected tracker to be running")
	}

	time.Sleep(10 * time.Millisecond)
	uptime := tracker.Uptime()
	if uptime < 10*time.Millisecond {
		t.Fatalf("expected uptime >= 10ms, got %v", uptime)
	}

	tracker.Stop()
	if tracker.IsRunning() {
		t.Fatalf("expected tracker to be stopped")
	}
	if tracker.Uptime() != 0 {
		t.Fatalf("expected uptime 0 after stop, got %v", tracker.Uptime())
	}
}
