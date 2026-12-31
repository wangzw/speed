package registry

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sms"
)

type pollStep struct {
	name, stopped, failed string
	hold                  func(t *testing.T, r *rig, entered func())
	fail                  func(t *testing.T, r *rig, cause error)
}

func pollSteps() []pollStep {
	onRead := func(t *testing.T, r *rig, suffix string, act func(tx *gorm.DB)) {
		t.Helper()
		if err := r.h.Callback().Row().Before("gorm:row").Register("test:on-read", func(tx *gorm.DB) {
			if strings.HasSuffix(tx.Statement.SQL.String(), suffix) {
				act(tx)
			}
		}); err != nil {
			t.Fatalf("registering the read callback: %v", err)
		}
	}
	read := func(name, stopped, failed, suffix string) pollStep {
		return pollStep{name, stopped, failed, func(t *testing.T, r *rig, entered func()) {
			onRead(t, r, suffix, func(tx *gorm.DB) { entered(); <-tx.Statement.Context.Done() })
		}, func(t *testing.T, r *rig, cause error) {
			onRead(t, r, suffix, func(tx *gorm.DB) { _ = tx.AddError(cause) })
		}}
	}
	vendor := "reading a template's review state from the carrier failed"
	written := "recording a template's review state failed"
	return []pollStep{
		read("reload", "a reload was withdrawn", "reloading the runtime template set failed", "WHERE carrier = ?"),
		{"vendor read", vendor, vendor, func(_ *testing.T, r *rig, entered func()) {
			r.s.provider = blockedProvider{r.provider, entered}
		}, func(_ *testing.T, r *rig, cause error) { r.provider.failApproval("cp", cause) }},
		read("write-back", written, written, "WHERE carrier = ? AND name = ?"),
	}
}

// blockedProvider answers no review until the call's context ends.
type blockedProvider struct {
	*fakeProvider
	entered func()
}

func (p blockedProvider) Approval(ctx context.Context, _ string) (sms.Approval, error) {
	p.entered()
	<-ctx.Done()
	return sms.Approval{}, fmt.Errorf("the carrier call: %w", ctx.Err())
}

// TestPollStepLogsByTheContext checks that a step stopPoll cuts short logs at
// Debug and no Warn or Error, while one failing under a live context, its cause
// wrapping context.Canceled, or past the context's deadline logs Error.
func TestPollStepLogsByTheContext(t *testing.T) {
	pendingRig := func(t *testing.T) *rig {
		r := newRig(t, openDialect(t, sqliteDialect), newProvider(), settingsOf(t, nil, time.Hour))
		r.plant("waiting", []string{"code"}, map[string]string{"en": "cp"},
			map[string]sms.Approval{"en": {State: sms.ApprovalPending}}, true, base)
		r.load()
		return r
	}
	expect := func(t *testing.T, r *rig, level, message string) {
		if len(r.logs.lines(level, message)) == 0 {
			t.Errorf("no %s line holds %q; the log holds:\n%s", level, message, r.logs.buf.String())
		}
	}
	for _, step := range pollSteps() {
		t.Run(step.name+"/stopped", func(t *testing.T) {
			r := pendingRig(t)
			entered := make(chan struct{})
			step.hold(t, r, sync.OnceFunc(func() { close(entered) }))
			r.s.startPoll(context.Background())
			select {
			case <-entered:
			case <-time.After(coretest.Scale(5 * time.Second)):
				t.Errorf("the pass did not reach the %s", step.name)
			}
			r.s.stopPoll()
			for _, level := range []string{"level=ERROR", "level=WARN"} {
				if bad := r.logs.lines(level); len(bad) != 0 {
					t.Errorf("a pass stopped at the %s logged %q", step.name, bad)
				}
			}
			expect(t, r, "level=DEBUG", step.stopped)
		})
		t.Run(step.name+"/live context", func(t *testing.T) {
			r := pendingRig(t)
			step.fail(t, r, fmt.Errorf("the backend: %w", context.Canceled))
			r.s.pollOnce(context.Background())
			expect(t, r, "level=ERROR", step.failed)
		})
		t.Run(step.name+"/deadline passed", func(t *testing.T) {
			r := pendingRig(t)
			step.hold(t, r, func() {})
			ctx, cancel := context.WithTimeout(context.Background(), coretest.Scale(250*time.Millisecond))
			defer cancel()
			r.s.pollOnce(ctx)
			expect(t, r, "level=ERROR", step.failed)
		})
	}
}
