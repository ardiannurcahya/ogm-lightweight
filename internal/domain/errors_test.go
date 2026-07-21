package domain

import (
	"errors"
	"testing"
)

func TestErrorPreservesStableCodeAndPrivateCause(t *testing.T) {
	cause := errors.New("private details")
	err := NewError(ErrorConflict, cause)
	if err.Code() != ErrorConflict {
		t.Fatalf("Code() = %q, want %q", err.Code(), ErrorConflict)
	}
	if !errors.Is(err, cause) {
		t.Fatal("domain error did not preserve private cause")
	}
}
