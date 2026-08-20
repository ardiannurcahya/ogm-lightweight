package runtime

import (
	"time"
)

// HealthStatus represents the current runtime operational status.
type HealthStatus struct {
	Status    string    `json:"status"`
	Timestamp time.Time `json:"timestamp"`
	Version   string    `json:"version"`
}

// CheckRuntimeHealth returns a basic operational health status of the system.
func CheckRuntimeHealth(version string) HealthStatus {
	return HealthStatus{
		Status:    "ok",
		Timestamp: time.Now().UTC(),
		Version:   version,
	}
}
// Updated for testing PR review auto-trigger
