//go:build windows

package nofollow

import (
	"context"
	"errors"
	"io/fs"
	"testing"
)

// TestUnsupportedOnWindows checks that Open and every method fail with ErrUnsupported.
func TestUnsupportedOnWindows(t *testing.T) {
	if _, err := Open("."); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Open = %v, want ErrUnsupported", err)
	}
	var r Root
	checks := map[string]error{
		"Close":     r.Close(),
		"Lstat":     func() error { _, err := r.Lstat("a"); return err }(),
		"ReadFile":  func() error { _, err := r.ReadFile("a", 1); return err }(),
		"WriteFile": r.WriteFile("a", 0o600, nil),
		"MkdirAll":  r.MkdirAll("a", 0o700),
		"Mkdir":     r.Mkdir("a", 0o700),
		"Remove":    r.Remove("a"),
		"Rmdir":     r.Rmdir("a"),
		"Touch":     r.Touch("a"),
		"Symlink":   r.Symlink("t", "a"),
		"Readlink":  func() error { _, err := r.Readlink("a"); return err }(),
		"Walk":      func() error { _, err := r.Walk(func(string, fs.FileInfo) error { return nil }); return err }(),
		"Flock":     func() error { _, err := r.Flock(context.Background(), "a"); return err }(),
	}
	for name, err := range checks {
		if !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s = %v, want ErrUnsupported", name, err)
		}
	}
}
