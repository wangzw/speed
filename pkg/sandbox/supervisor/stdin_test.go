//go:build linux

package main

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
)

// TestStdinDisconnectCancels checks that the context is cancelled when standard input reaches its
// end, and not while stray bytes arrive or the pipe is merely quiet.
func TestStdinDisconnectCancels(t *testing.T) {
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })
	ctx, stop := cancelOnStdinHangup(context.Background(), pr)
	t.Cleanup(stop)

	// Bytes after the end frame and a quiet pipe leave the context alone.
	if _, err := pw.Write([]byte("stray")); err != nil {
		t.Fatalf("write to the pipe: %v", err)
	}
	select {
	case <-ctx.Done():
		t.Fatalf("the context was cancelled while standard input was still open")
	case <-time.After(50 * time.Millisecond):
	}

	if err := pw.Close(); err != nil {
		t.Fatalf("close the pipe: %v", err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatalf("the context was not cancelled after standard input closed")
	}
}

// TestStdinReadErrorCancels checks that a read error on standard input cancels the context.
func TestStdinReadErrorCancels(t *testing.T) {
	pr, pw := io.Pipe()
	ctx, stop := cancelOnStdinHangup(context.Background(), pr)
	t.Cleanup(stop)
	_ = pw.CloseWithError(io.ErrClosedPipe)
	select {
	case <-ctx.Done():
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatalf("the context was not cancelled after a read error")
	}
}
