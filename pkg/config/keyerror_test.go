package config

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

type keyErrorCause struct{ msg string }

func (c *keyErrorCause) Error() string { return c.msg }

// TestKeyErrorKeepsTextAndChain checks that KeyError hands its text and error
// chain to Err, keeping errors.Is and errors.As working through it.
func TestKeyErrorKeepsTextAndChain(t *testing.T) {
	cause := &keyErrorCause{msg: "cannot parse as int"}
	err := fmt.Errorf("%w: key %q: %w", ErrTypeMismatch, "db.port", cause)
	ke := &KeyError{
		Path:     "db.port",
		Layer:    LayerPrimary,
		Expected: "int",
		Value:    "late",
		Err:      err,
	}
	if ke.Error() != err.Error() {
		t.Fatalf("KeyError.Error() = %q, want %q", ke.Error(), err.Error())
	}
	if !errors.Is(ke.Unwrap(), err) {
		t.Fatalf("KeyError.Unwrap() = %v, want %v", ke.Unwrap(), err)
	}
	if !errors.Is(ke, ErrTypeMismatch) {
		t.Fatalf("errors.Is(%v, ErrTypeMismatch) = false", ke)
	}
	if errors.Is(ke, ErrUnknownKey) {
		t.Fatalf("errors.Is(%v, ErrUnknownKey) = true", ke)
	}
	var gotCause *keyErrorCause
	if !errors.As(ke, &gotCause) || gotCause != cause {
		t.Fatalf("errors.As(%v, *keyErrorCause) = %v, want %v", ke, gotCause, cause)
	}
	outer := fmt.Errorf("outer: %w", ke)
	var gotKey *KeyError
	if !errors.As(outer, &gotKey) || gotKey != ke {
		t.Fatalf("errors.As(outer, *KeyError) = %v, want %v", gotKey, ke)
	}
	if !errors.Is(outer, ErrTypeMismatch) {
		t.Fatalf("errors.Is(outer, ErrTypeMismatch) = false")
	}
}

// TestKeyErrorWithNilErr checks that a KeyError with no Err still returns a
// non-empty text naming its path and does not panic.
func TestKeyErrorWithNilErr(t *testing.T) {
	ke := &KeyError{Path: "db.port"}
	text := ke.Error()
	if text == "" || !strings.Contains(text, "db.port") {
		t.Fatalf("KeyError.Error() = %q, want a non-empty text naming the path", text)
	}
	if ke.Unwrap() != nil {
		t.Fatalf("KeyError.Unwrap() = %v, want nil", ke.Unwrap())
	}
	if errors.Is(ke, ErrTypeMismatch) {
		t.Fatalf("errors.Is(%v, ErrTypeMismatch) = true", ke)
	}
}
