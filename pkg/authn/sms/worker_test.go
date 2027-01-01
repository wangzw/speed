package sms

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sms"
)

// TestTheWorkerRecordsEachCarrierOutcome checks that the worker records each carrier outcome.
func TestTheWorkerRecordsEachCarrierOutcome(t *testing.T) {
	cases := []struct {
		name    string
		result  error
		outcome string
	}{
		{"sent", nil, outcomeSent},
		{"uncertain", sms.ErrUncertain, outcomeUncertain},
		{"throttled", sms.ErrThrottled, outcomeThrottled},
		{"rejected", sms.ErrRejected, outcomeRejected},
		{"unroutable", sms.ErrUnroutable, outcomeUnroutable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRigSQLite(t)
			r.sender.setResult(c.result)
			r.p.deliverOne(context.Background(), sms.Resolved{To: phone, Params: map[string]string{"code": "123456"}})
			if got := r.counter(sendsName, attribute.String(outcomeAttribute, c.outcome)); got != 1 {
				t.Errorf("outcome %s = %d, want 1", c.outcome, got)
			}
		})
	}
}

// TestEachCarrierCallWritesOneLineWithoutSecrets checks that each carrier call writes one line without secrets.
func TestEachCarrierCallWritesOneLineWithoutSecrets(t *testing.T) {
	const code = "654321"
	cases := []struct {
		name    string
		result  error
		level   string
		outcome string
	}{
		{"sent", nil, "level=INFO", outcomeSent},
		{"rejected", sms.ErrRejected, "level=WARN", outcomeRejected},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRigSQLite(t)
			r.sender.setResult(c.result)
			r.p.deliverOne(context.Background(), sms.Resolved{To: phone, Params: map[string]string{"code": code}})

			lines := r.logs.lines("outcome=" + c.outcome)
			if len(lines) != 1 {
				t.Fatalf("the carrier call wrote %d lines with outcome %s, want 1:\n%s",
					len(lines), c.outcome, r.logs.String())
			}
			line := lines[0]
			for _, want := range []string{c.level, "duration_ms=", "provider_id=provider-1"} {
				if !strings.Contains(line, want) {
					t.Errorf("the line omits %q: %s", want, line)
				}
			}
			if c.result != nil && !strings.Contains(line, "cause=") {
				t.Errorf("the failure line omits the cause: %s", line)
			}
			if strings.Contains(line, phone) || strings.Contains(line, code) {
				t.Errorf("the line carries the number or the code: %s", line)
			}
		})
	}
}

// TestACarrierErrorOutsideTheClosedSetIsUncertain checks that a carrier error outside the closed set is uncertain.
func TestACarrierErrorOutsideTheClosedSetIsUncertain(t *testing.T) {
	r := newRigSQLite(t)
	r.sender.setResult(errors.New("a carrier defect"))
	r.p.deliverOne(context.Background(), sms.Resolved{To: phone})
	if got := r.counter(sendsName, attribute.String(outcomeAttribute, outcomeUncertain)); got != 1 {
		t.Errorf("an unrecognised carrier error recorded outcome uncertain %d times, want 1", got)
	}
	if got := r.counter(sendsName, attribute.String(outcomeAttribute, outcomeSent)); got != 0 {
		t.Errorf("an unrecognised carrier error recorded sent %d times, want 0", got)
	}
}

// TestEveryOutcomeIsRecorded checks that every outcome is recorded.
func TestEveryOutcomeIsRecorded(t *testing.T) {
	r := newRigSQLite(t)
	ctx := context.Background()

	if _, err := r.sendLogin(); !errors.Is(err, authn.ErrUnsupportedRegion) {
		t.Fatalf("the empty-table send returned %v", err)
	}
	r.allow()

	if _, err := r.p.Send(ctx, authn.SendCode{Purpose: authn.SMSPurposeLogin, Phone: phone, Deliver: false}); err != nil {
		t.Fatalf("the suppressed send returned %v", err)
	}

	for range cap(r.p.pool.queue) {
		r.p.pool.queue <- sms.Resolved{To: phone}
	}
	if _, err := r.sendLogin(); !errors.Is(err, authn.ErrUnavailable) {
		t.Fatalf("the full-queue send returned %v", err)
	}
	for len(r.p.pool.queue) > 0 {
		<-r.p.pool.queue
	}
	r.clock.advance(2 * time.Hour)

	r.registry.setResolveErr(sms.ErrNotSendable)
	if _, err := r.loginTo("+8613800138012"); err != nil {
		t.Fatalf("a not-sendable send returned %v", err)
	}
	r.registry.setResolveErr(nil)
	r.clock.advance(2 * time.Hour)

	r.store.set(globalLoginPath, 1)
	if _, err := r.loginTo("+8613800138009"); err != nil {
		t.Fatalf("the first budgeted send returned %v", err)
	}
	if _, err := r.loginTo("+8613800138010"); !errors.Is(err, authn.ErrThrottled) {
		t.Fatalf("the budget-exhausted send returned %v", err)
	}

	for _, res := range []error{nil, sms.ErrUncertain, sms.ErrThrottled, sms.ErrRejected, sms.ErrUnroutable} {
		r.sender.setResult(res)
		r.p.deliverOne(ctx, sms.Resolved{To: phone})
	}

	for _, outcome := range []string{
		outcomeSent, outcomeUncertain, outcomeThrottled, outcomeRejected, outcomeUnroutable,
		outcomeNotSendable, outcomeUnsupportedRegion, outcomeBudgetExhausted, outcomeSuppressed,
		outcomeDropped,
	} {
		if got := r.counter(sendsName, attribute.String(outcomeAttribute, outcome)); got < 1 {
			t.Errorf("outcome %s was never recorded", outcome)
		}
	}
}

// TestTheWorkersDrainQueuedMessagesOffTheRequestPath checks that workers drain queued messages off the request path.
func TestTheWorkersDrainQueuedMessagesOffTheRequestPath(t *testing.T) {
	r := newRigSQLite(t)
	r.allow()
	delivered := make(chan struct{}, 1)
	r.sender.onSend = func(sms.Resolved) {
		select {
		case delivered <- struct{}{}:
		default:
		}
	}
	r.startPool()
	defer r.stopPool()

	id, err := r.sendLogin()
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if id == "" {
		t.Fatal("Send returned an empty challenge identifier")
	}
	select {
	case <-delivered:
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("the worker never called the carrier")
	}
}

// TestStoppingAnUnstartedPoolReturnsAtOnce checks that stopping an unstarted pool returns at once.
func TestStoppingAnUnstartedPoolReturnsAtOnce(t *testing.T) {
	r := newRigSQLite(t)
	start := time.Now()
	if err := r.p.stopPool(); err != nil {
		t.Fatalf("stopping an unstarted pool returned %v, want nil", err)
	}
	if elapsed := time.Since(start); elapsed >= r.p.stopBound {
		t.Errorf("stopping an unstarted pool took %v, want well under the bound %v", elapsed, r.p.stopBound)
	}
}

// TestStopDrainsTheQueueWithinItsBound checks that Stop drains the queue within its bound.
func TestStopDrainsTheQueueWithinItsBound(t *testing.T) {
	r := newRigSQLite(t)
	r.allow()
	block := make(chan struct{})
	first := make(chan struct{}, 1)
	r.sender.onSend = func(sms.Resolved) {
		select {
		case first <- struct{}{}:
			<-block
		default:
		}
	}
	r.startPool()

	if _, err := r.sendLogin(); err != nil {
		t.Fatalf("the first Send: %v", err)
	}
	<-first
	r.clock.advance(2 * time.Minute)
	if _, err := r.sendLogin(); err != nil {
		t.Fatalf("the second Send: %v", err)
	}
	close(block)
	if err := r.p.stopPool(); err != nil {
		t.Fatalf("stopPool: %v", err)
	}
	if got := r.sender.count(); got != 2 {
		t.Errorf("the carrier received %d messages, want 2 (the queue drained on Stop)", got)
	}
}

func (r *rig) takeQueued() sms.Resolved {
	r.t.Helper()
	select {
	case msg := <-r.p.pool.queue:
		return msg
	default:
		r.t.Fatal("the send queued no message")
		return sms.Resolved{}
	}
}

// sendContext is a context for a send that the stop cancels during the call
// when ends is context.Canceled, whose deadline has passed when ends is
// context.DeadlineExceeded, and that stays live when ends is nil.
func sendContext(ends error) (context.Context, context.CancelFunc, func()) {
	if errors.Is(ends, context.DeadlineExceeded) {
		ctx, cancel := context.WithDeadline(context.Background(), time.Unix(0, 0))
		return ctx, cancel, func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	if ends == nil {
		return ctx, cancel, func() {}
	}
	return ctx, cancel, cancel
}

// TestASendTheStopInterruptsRecordsNoOutcome checks that a send whose outcome
// is unknown because the stop cancelled the call records no outcome, writes no
// Warn and refunds nothing, while an unknown outcome past the drain's deadline,
// under a live context, or wrapping context.Canceled under a live context is
// still counted as uncertain and logged at Warn.
func TestASendTheStopInterruptsRecordsNoOutcome(t *testing.T) {
	cases := []struct {
		name    string
		ends    error
		result  error
		counted bool
	}{
		{name: "the stop interrupts the call", ends: context.Canceled, result: sms.Unsettled("fake")},
		{
			name: "the stop interrupts the call and the carrier answers outside the closed set",
			ends: context.Canceled, result: errors.New("a carrier defect"),
		},
		{name: "the call runs past the drain's deadline", ends: context.DeadlineExceeded, result: sms.Unsettled("fake"), counted: true},
		{name: "the outcome is unknown under a live context", result: sms.ErrUncertain, counted: true},
		{
			name:   "the carrier wraps a cancellation under a live context",
			result: fmt.Errorf("%w: %w", sms.ErrUncertain, context.Canceled), counted: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRigSQLite(t)
			r.allow()
			id, err := r.sendLogin()
			if err != nil {
				t.Fatalf("Send: %v", err)
			}
			msg := r.takeQueued()
			ctx, cancel, stop := sendContext(c.ends)
			defer cancel()
			r.sender.onSend = func(sms.Resolved) { stop() }
			r.sender.setResult(c.result)

			r.p.deliverOne(ctx, msg)
			counted := r.counter(sendsName, attribute.String(outcomeAttribute, outcomeUncertain))
			warned := len(r.logs.lines("level=WARN", "was not sent"))
			switch {
			case c.counted && (counted != 1 || warned != 1):
				t.Errorf("the send counted %d uncertain outcome(s) and warned %d time(s), want one of each", counted, warned)
			case !c.counted && (counted != 0 || warned != 0 || len(r.logs.lines("level=DEBUG", "interrupted")) != 1):
				t.Errorf("the interrupted send counted %d uncertain outcome(s) and warned %d time(s), want none and one Debug line:\n%s",
					counted, warned, r.logs.String())
			}
			if r.refundedAt(t, id) != nil {
				t.Error("the challenge carries a refund marker after an unknown outcome")
			}
		})
	}
}

// TestACertainFailureAtTheStopIsStillRefunded checks that a definite refusal the
// carrier answers while the stop cancels the send, or past the drain's deadline,
// is counted, logged at Warn and refunded under a bounded context the stop does
// not cancel, while a refund that fails under a live context, with its own error
// or one wrapping context.Canceled, is still logged at Warn and leaves the row
// counted.
func TestACertainFailureAtTheStopIsStillRefunded(t *testing.T) {
	cases := []struct {
		name     string
		ends     error
		fail     error
		refunded bool
	}{
		{name: "the stop interrupts the call", ends: context.Canceled, refunded: true},
		{name: "the call runs past the drain's deadline", ends: context.DeadlineExceeded, refunded: true},
		{name: "the refund fails under a live context", fail: errors.New("the database is down")},
		{name: "the refund fails with a cancellation under a live context", fail: fmt.Errorf("a statement: %w", context.Canceled)},
	}
	for _, result := range []error{sms.ErrThrottled, sms.ErrRejected, sms.ErrUnroutable} {
		for _, c := range cases {
			t.Run(result.Error()+"/"+c.name, func(t *testing.T) {
				r := newRigSQLite(t)
				r.allow()
				r.liftBudgets()
				r.store.set(resendIntervalPath, 30*time.Second)
				r.store.set(perPhoneHourlyPath, 1)
				id, err := r.sendLogin()
				if err != nil {
					t.Fatalf("the first Send: %v", err)
				}
				msg := r.takeQueued()
				ctx, cancel, stop := sendContext(c.ends)
				defer cancel()
				r.sender.onSend = func(sms.Resolved) { stop() }
				r.sender.setResult(result)
				refund := func(tx *gorm.DB) {
					if !strings.Contains(tx.Statement.SQL.String(), "refunded_at") {
						return
					}
					if c.fail != nil {
						_ = tx.AddError(c.fail)
						return
					}
					refundCtx := tx.Statement.Context
					if deadline, bounded := refundCtx.Deadline(); refundCtx.Err() != nil || !bounded || time.Until(deadline) > 2*time.Second {
						t.Errorf("the refund ran under a context that ended with %v and has the deadline %v (set: %v), "+
							"want a live one at most the design's two seconds away", refundCtx.Err(), deadline, bounded)
					}
				}
				if err := r.h.Callback().Raw().Before("gorm:raw").Register("test:refund", refund); err != nil {
					t.Fatalf("registering the refund check: %v", err)
				}

				r.p.deliverOne(ctx, msg)
				if got := len(r.logs.lines("level=WARN", "was not sent")); got != 1 {
					t.Errorf("the refusal was logged at Warn %d time(s), want once", got)
				}
				if failed := len(r.logs.lines("level=WARN", "could not be refunded")) > 0; failed == c.refunded {
					t.Errorf("a refund failure was logged = %v, want %v:\n%s", failed, !c.refunded, r.logs.String())
				}
				if marked := r.refundedAt(t, id) != nil; marked != c.refunded {
					t.Errorf("the challenge carries a refund marker = %v, want %v", marked, c.refunded)
				}
				if !c.refunded {
					return
				}
				r.clock.advance(31 * time.Second)
				if _, err := r.sendLogin(); err != nil {
					t.Errorf("a send after the refusal returned %v, want success: the refusal's budget was not given back", err)
				}
			})
		}
	}
}

// endUnseen is a context whose Err reports its end while its Done channel stays
// open, so a select in the pool finds only the queue ready. It holds the pool
// where select's random choice between a queued message and a closed Done
// channel can leave it: with a message taken after its context has ended.
type endUnseen struct {
	context.Context
	err error
}

func (c endUnseen) Err() error { return c.err }

type contextSender struct {
	*fakeSender
	seen func(context.Context)
}

func (s contextSender) Send(ctx context.Context, m sms.Resolved) (sms.Receipt, error) {
	s.seen(ctx)
	return s.fakeSender.Send(ctx, m)
}

// TestEveryMessageQueuedAtTheStopIsSentByTheDrain checks that once the stop has
// arrived the worker sends nothing under its cancelled run context: every
// message still queued, the one it takes first included, is sent under the
// drain's live, bounded context.
func TestEveryMessageQueuedAtTheStopIsSentByTheDrain(t *testing.T) {
	r := newRigSQLite(t)
	const queued = 3
	for i := range queued {
		r.p.pool.queue <- sms.Resolved{To: phone, DedupeID: fmt.Sprintf("queued-%d", i)}
	}
	sends := make(chan string, queued)
	r.p.sender = contextSender{fakeSender: r.sender, seen: func(ctx context.Context) {
		if deadline, bounded := ctx.Deadline(); ctx.Err() != nil || !bounded || time.Until(deadline) > r.p.stopBound {
			sends <- fmt.Sprintf("sent under a context that had ended with %v and has the deadline %v (set: %v)", ctx.Err(), deadline, bounded)
			return
		}
		sends <- ""
	}}
	r.p.pool.parent = context.Background()
	open, release := context.WithCancel(context.Background())
	defer release()

	done := make(chan struct{})
	go func() {
		defer close(done)
		r.p.work(endUnseen{open, context.Canceled})
	}()
	for i := range queued {
		select {
		case wrong := <-sends:
			if wrong != "" {
				t.Errorf("message %d was %s, want the drain's live one within %v", i, wrong, r.p.stopBound)
			}
		case <-time.After(coretest.Scale(5 * time.Second)):
			t.Fatalf("the worker sent %d of the %d queued messages", i, queued)
		}
	}
	release()
	select {
	case <-done:
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("the worker did not return once the queue was drained")
	}
}

// TestADrainPastItsDeadlineDropsWhatIsLeft checks that once the drain's deadline
// has passed, the messages still queued are dropped: none is sent under the
// expired context, and none records an outcome or a Warn.
func TestADrainPastItsDeadlineDropsWhatIsLeft(t *testing.T) {
	r := newRigSQLite(t)
	const queued = 3
	for i := range queued {
		r.p.pool.queue <- sms.Resolved{To: phone, DedupeID: fmt.Sprintf("queued-%d", i)}
	}
	r.p.drainQueue(endUnseen{t.Context(), context.DeadlineExceeded})
	sent, warned := r.sender.count(), len(r.logs.lines("level=WARN", "was not sent"))
	if recorded := r.counter(sendsName); sent != 0 || recorded != 0 || warned != 0 {
		t.Errorf("the drain past its deadline sent %d of the %d queued messages, recorded %d outcome(s) and warned %d time(s), "+
			"want every message dropped unrecorded", sent, queued, recorded, warned)
	}
}
