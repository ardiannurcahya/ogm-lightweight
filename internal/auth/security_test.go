package auth

import (
	"strings"
	"testing"
	"time"
)

func TestPasswordHashUsesArgon2idAndNeverContainsPassword(t *testing.T) {
	password := "correct horse battery staple"
	encoded, err := HashPassword(password)
	if err != nil {
		t.Fatalf("HashPassword() error = %v", err)
	}
	if !strings.HasPrefix(encoded, "$argon2id$v=19$") || strings.Contains(encoded, password) {
		t.Fatalf("password hash has unsafe encoding: %q", encoded)
	}
	if !VerifyPassword(encoded, password) {
		t.Fatal("VerifyPassword() rejected correct password")
	}
	if VerifyPassword(encoded, "incorrect horse battery staple") || VerifyPassword("malformed", password) {
		t.Fatal("VerifyPassword() accepted invalid credential")
	}
	second, err := HashPassword(password)
	if err != nil || second == encoded {
		t.Fatal("password hashes do not use unique salts")
	}
}

func TestPasswordHashParserRejectsAmbiguousAndOversizedEncodings(t *testing.T) {
	valid, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	parameters := strings.Split(valid, "$")[3]
	for _, malformed := range []string{
		strings.Replace(valid, parameters, parameters+",m=65536", 1),
		strings.Replace(valid, parameters, parameters+",x=1", 1),
		valid + strings.Repeat("x", 513),
	} {
		if VerifyPassword(malformed, "correct horse battery staple") {
			t.Fatal("VerifyPassword accepted malformed encoding")
		}
	}
}

func TestAccessTokensRejectTamperingAndExpiry(t *testing.T) {
	now := time.Date(2026, 7, 22, 12, 0, 0, 0, time.UTC)
	manager, err := NewTokenManager("test-issuer", strings.Repeat("k", 32), time.Minute)
	if err != nil {
		t.Fatalf("NewTokenManager() error = %v", err)
	}
	token, _, err := manager.Issue("user", "session", true, now)
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	claims, ok := manager.Verify(token, now)
	if !ok || claims.Subject != "user" || !claims.Admin {
		t.Fatalf("Verify() = (%+v, %v)", claims, ok)
	}
	if _, ok := manager.Verify(token+"x", now); ok {
		t.Fatal("Verify() accepted tampered token")
	}
	if _, ok := manager.Verify(token, now.Add(time.Minute)); ok {
		t.Fatal("Verify() accepted expired token")
	}
}

func TestOpaqueCredentialsStoreOnlyDeterministicHashes(t *testing.T) {
	id, credential, hash, err := NewOpaqueCredential("ogm")
	if err != nil {
		t.Fatalf("NewOpaqueCredential() error = %v", err)
	}
	parsedID, parsedHash, ok := ParseOpaqueCredential(credential, "ogm")
	if !ok || parsedID != id || string(parsedHash) != string(hash) {
		t.Fatal("ParseOpaqueCredential() did not recover ID and hash")
	}
	if strings.Contains(string(hash), credential) || len(hash) != 32 {
		t.Fatal("credential hash exposed secret or has wrong length")
	}
	if _, _, ok := ParseOpaqueCredential(credential+"x", "ogm"); ok {
		t.Fatal("ParseOpaqueCredential() accepted malformed secret")
	}
}
