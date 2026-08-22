package auth

import (
	"testing"
	"time"
)

func TestVerifyFastPath(t *testing.T) {
	mgr, err := NewTokenManager("test-issuer", "12345678901234567890123456789012", 15*time.Minute)
	if err != nil {
		t.Fatalf("failed to create manager: %v", err)
	}

	now := time.Now().UTC()
	token, _, err := mgr.Issue("user-123", "sess-abc", false, now)
	if err != nil {
		t.Fatalf("failed to issue token: %v", err)
	}

	claims, ok := mgr.VerifyFastPath(token, now)
	if !ok {
		t.Fatalf("expected VerifyFastPath to succeed")
	}
	if claims.Subject != "user-123" {
		t.Fatalf("expected subject user-123, got %s", claims.Subject)
	}
}
