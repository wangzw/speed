package saml

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/audit"
)

type ctxAudit struct{ err error }

func (a ctxAudit) Record(ctx context.Context, _ audit.Entry) error { return cmp.Or(a.err, ctx.Err()) }

// TestAnUnwrittenRejectAuditRowIsAnErrorUnlessCancelled checks that a reject
// audit row that cannot be written is logged at Error, and at Debug when the
// request's own context was cancelled.
func TestAnUnwrittenRejectAuditRowIsAnErrorUnlessCancelled(t *testing.T) {
	check := func(ctx context.Context, fail error, level string) {
		t.Helper()
		var logs strings.Builder
		p := &product{
			logger: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
			audit:  ctxAudit{fail},
		}
		p.reject(ctx, testProviderID, outcomeSignature, "the signature did not verify")
		want := "level=" + level + ` msg="` + ModuleName + ": an SSO reject audit row could not be written"
		if out := logs.String(); strings.Count(out, "reject audit row") != 1 || !strings.Contains(out, want) {
			t.Errorf("with %v and %v the log is not one %s record of the unwritten row:\n%s", ctx.Err(), fail, level, out)
		}
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer stop()
	check(cancelled, nil, "DEBUG")
	check(expired, nil, "ERROR")
	check(context.Background(), errors.New("the audit store is down"), "ERROR")
	check(context.Background(), fmt.Errorf("a store call: %w", context.Canceled), "ERROR")
}
