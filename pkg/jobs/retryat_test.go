package jobs_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/jobs"
)

// TestRetryAtCarriesItsTimeThroughWrapping checks that the time a handler asks
// for is found with errors.As however the error is wrapped, and is in its text.
func TestRetryAtCarriesItsTimeThroughWrapping(t *testing.T) {
	at := time.Date(2030, time.January, 2, 3, 4, 5, 0, time.UTC)
	if text := jobs.RetryAt(at).Error(); !strings.Contains(text, "2030-01-02T03:04:05Z") {
		t.Errorf("the error reads %q, want the time in RFC 3339", text)
	}
	cases := map[string]error{
		"bare":               jobs.RetryAt(at),
		"wrapped with %w":    fmt.Errorf("rate limited: %w", jobs.RetryAt(at)),
		"joined with others": errors.Join(errors.New("the upstream is busy"), jobs.RetryAt(at)),
	}
	for name, err := range cases {
		t.Run(name, func(t *testing.T) {
			var got jobs.RetryAtError
			if !errors.As(err, &got) {
				t.Fatalf("errors.As found no RetryAtError in %q", err)
			}
			if !got.At.Equal(at) {
				t.Errorf("the error carries %v, want %v", got.At, at)
			}
		})
	}
}

// TestRetryAtIsNotFoundInOtherErrors checks that errors a handler returns for a
// failure carry no RetryAtError.
func TestRetryAtIsNotFoundInOtherErrors(t *testing.T) {
	for _, err := range []error{
		errors.New("the work failed"),
		context.DeadlineExceeded,
		fmt.Errorf("the upstream call gave up: %w", context.Canceled),
	} {
		var got jobs.RetryAtError
		if errors.As(err, &got) {
			t.Errorf("errors.As found %v in %q, want none", got, err)
		}
	}
}
