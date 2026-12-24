package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/mcp/events"
	"github.com/vislake/speed/pkg/mcp/eventsclient"
)

const (
	subscriptionOpeningLimit = 60 * time.Second
	changedReadMinSpacing    = 100 * time.Millisecond
	readRetryInitialDelay    = time.Second
	readRetryMaxDelay        = 30 * time.Second
	maxTimerRearms           = 8
)

var (
	errSubscriptionDraining        = errors.New("mcp: the service is draining")
	errSubscriptionOpeningTimedOut = errors.New("mcp: the event subscription opening timed out")
)

// frames writes the messages of one subscription.
type frames interface {
	active(cursor string, truncated bool) error // the first one commits the 200
	event(name string, event events.Event, data json.RawMessage) error
	beat(cursor string) error
	failed(reason *jsonrpc.Error) error
	terminated(reason *jsonrpc.Error) error
	end() error
}

// subscription is one open or opening events/stream call.
type subscription struct {
	request       streamRequest
	calls         *sourceCalls
	caller        events.Caller
	guard         func(ctx context.Context) (verdict, error)
	guardName     string // the guard's operationId, for the log
	guardEvery    time.Duration
	frames        frames
	draining      <-chan struct{}
	maxEventBytes int64
	logger        *slog.Logger // carries server and event

	guardMu       sync.Mutex
	guardReturned <-chan struct{}
	stopWritten   func()
}

// run returns why the subscription did not open, with the cause for the log only, or nil
// once an open one has ended or the client has left. It does not wait for a call that goes on.
func (s *subscription) run(ctx context.Context) (refused *jsonrpc.Error, cause error) {
	if s.logger == nil {
		s.logger = slog.Default()
	}
	s.trackGuard(nil)
	c := clockFromContext(ctx)
	r := &subscriptionRunner{
		s:          s,
		clock:      c,
		ctx:        ctx,
		retryDelay: readRetryInitialDelay,
	}
	r.subCtx, r.cancel = context.WithCancel(ctx)
	r.openingCtx, r.cancelOpening = clock.WithTimeout(ctx, c, subscriptionOpeningLimit)
	defer func() {
		r.cancel()
		r.cancelOpening()
	}()
	return r.execute()
}

// release waits for the running guard run and source call and closes the source's stream.
// It is called once, after run and after the refusal has been written.
func (s *subscription) release() {
	s.guardMu.Lock()
	returned := s.guardReturned
	stopWritten := s.stopWritten
	s.guardMu.Unlock()
	if returned != nil {
		<-returned
	}
	if s.calls != nil {
		s.calls.close()
	}
	if stopWritten != nil {
		stopWritten()
	}
}

func (s *subscription) trackGuard(returned <-chan struct{}) {
	s.guardMu.Lock()
	s.guardReturned = returned
	s.guardMu.Unlock()
}

type subscriptionRunner struct {
	s     *subscription
	clock clock.Clock

	ctx           context.Context
	subCtx        context.Context
	cancel        context.CancelFunc
	openingCtx    context.Context
	cancelOpening context.CancelFunc

	guardReturned <-chan struct{}
	guardAnswer   <-chan result[verdict]
	guardInFlight bool
	pendingGuard  bool
	nextGuardAt   time.Time

	writtenCtx context.Context

	readAnswer    <-chan result[sourcePage]
	readInFlight  bool
	sourceIdle    <-chan struct{}
	changed       <-chan struct{}
	recheck       <-chan struct{}
	lastReadStart time.Time

	position          string
	notBefore         time.Time
	sent              int
	lastMessageAt     time.Time
	readFailing       bool
	retryPending      bool
	retryAt           time.Time
	retryDelay        time.Duration
	wantImmediateRead bool
}

func (r *subscriptionRunner) timeSource() clock.Clock {
	if r.clock != nil {
		return r.clock
	}
	if r.subCtx != nil {
		return clockFromContext(r.subCtx)
	}
	return clockFromContext(r.ctx)
}

func (r *subscriptionRunner) now() time.Time {
	return r.timeSource().Now()
}

// realClockReading reports whether t advances with real time: real-clock
// readings carry a monotonic clock, while injected clocks' readings do not.
func realClockReading(t time.Time) bool {
	return t != t.Round(0)
}

func (r *subscriptionRunner) execute() (*jsonrpc.Error, error) {
	openingTime := r.now()
	if r.s.request.cursor != nil && r.s.request.maxAge != nil {
		r.notBefore = openingTime.Add(-*r.s.request.maxAge)
	}
	if err := r.openingInterrupted(); err != nil {
		return r.openingStopped(err)
	}
	if r.s.guard != nil {
		answer, returned := supervise(r.subCtx, eventSourceCallLimit, r.s.logger, r.s.guard)
		r.guardReturned = returned
		r.s.trackGuard(returned)
		res, err := awaitOpening(r.ctx, r.openingCtx, r.s.draining, answer)
		if err != nil {
			return r.openingStopped(err)
		}
		if err := r.openingInterrupted(); err != nil {
			return r.openingStopped(err)
		}
		if res.err != nil {
			if r.clientLeft() {
				return r.finishClientLeft()
			}
			return r.failOpening(res.err)
		}
		if res.value.refusal != nil {
			return r.guardRefusal(res.value), nil
		}
	}
	if err := r.openingInterrupted(); err != nil {
		return r.openingStopped(err)
	}
	openRes, openErr := awaitOpening(r.ctx, r.openingCtx, r.s.draining,
		r.s.calls.open(r.subCtx, r.s.caller, r.s.request.arguments))
	if openErr != nil {
		return r.openingStopped(openErr)
	}
	if r.clientLeft() {
		return r.finishClientLeft()
	}
	if openRes.err != nil {
		if r.clientLeft() {
			return r.finishClientLeft()
		}
		return r.openingSourceError(openRes.err, "the event source could not open the subscription")
	}
	if err := r.awaitOpeningSourceIdle(); err != nil {
		return r.openingStopped(err)
	}
	if err := r.openingInterrupted(); err != nil {
		return r.openingStopped(err)
	}
	if r.s.calls.reportsWrites() {
		r.startWrittenReporting()
	}

	if r.s.request.cursor == nil {
		latestRes, latestErr := awaitOpening(r.ctx, r.openingCtx, r.s.draining,
			r.s.calls.latest(r.subCtx))
		if latestErr != nil {
			return r.openingStopped(latestErr)
		}
		if r.clientLeft() {
			return r.finishClientLeft()
		}
		if latestRes.err != nil {
			if r.clientLeft() {
				return r.finishClientLeft()
			}
			return r.openingSourceError(latestRes.err,
				"the event source could not report its latest position")
		}
		if err := r.awaitOpeningSourceIdle(); err != nil {
			return r.openingStopped(err)
		}
		r.position = latestRes.value
		if err := r.openingInterrupted(); err != nil {
			return r.openingStopped(err)
		}
		if activeErr := r.s.frames.active(r.position, false); activeErr != nil {
			r.finishFirstActiveFailure(activeErr)
			return nil, nil
		}
		r.lastMessageAt = r.now()
		r.finishOpening(false)
		r.wantImmediateRead = true
		return r.loop()
	}

	firstStart := r.now()
	firstAnswer := r.s.calls.read(r.subCtx, *r.s.request.cursor, r.notBefore)
	firstRes, firstErr := awaitOpening(r.ctx, r.openingCtx, r.s.draining, firstAnswer)
	r.lastReadStart = firstStart
	if firstErr != nil {
		return r.openingStopped(firstErr)
	}
	if r.clientLeft() {
		return r.finishClientLeft()
	}
	if firstRes.err != nil {
		if r.clientLeft() {
			return r.finishClientLeft()
		}
		return r.openingSourceError(firstRes.err, "the event subscription could not read events")
	}
	page := firstRes.value
	if err := r.awaitOpeningSourceIdle(); err != nil {
		return r.openingStopped(err)
	}
	if err := r.openingInterrupted(); err != nil {
		return r.openingStopped(err)
	}
	activeCursor := *r.s.request.cursor
	if page.Truncated {
		activeCursor = page.Cursor
	}
	if activeErr := r.s.frames.active(activeCursor, page.Truncated); activeErr != nil {
		r.finishFirstActiveFailure(activeErr)
		return nil, nil
	}
	r.lastMessageAt = r.now()
	r.finishOpening(page.Truncated)
	r.position = activeCursor
	if page.Truncated {
		r.changed = page.changed
		r.takeRecheck(page.recheck)
		r.wantImmediateRead = true
		return r.loop()
	}
	if r.consumePage(page) {
		return nil, nil
	}
	return r.loop()
}

func (r *subscriptionRunner) clientLeft() bool {
	return r.ctx.Err() != nil
}

func (r *subscriptionRunner) finishClientLeft() (*jsonrpc.Error, error) {
	r.finishDisconnected()
	return nil, nil
}

func (r *subscriptionRunner) openingStopped(cause error) (*jsonrpc.Error, error) {
	if r.clientLeft() {
		return r.finishClientLeft()
	}
	return r.failOpening(cause)
}

func awaitOpening[T any](ctx, openingCtx context.Context, draining <-chan struct{},
	answer <-chan result[T],
) (result[T], error) {
	select {
	case res := <-answer:
		return res, nil
	case <-draining:
		return result[T]{}, errSubscriptionDraining
	case <-ctx.Done():
		return result[T]{}, ctx.Err()
	case <-openingCtx.Done():
		if err := ctx.Err(); err != nil {
			return result[T]{}, err
		}
		select {
		case <-draining:
			return result[T]{}, errSubscriptionDraining
		default:
		}
		return result[T]{}, errSubscriptionOpeningTimedOut
	}
}

func (r *subscriptionRunner) openingInterrupted() error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if r.isDraining() {
		return errSubscriptionDraining
	}
	if err := r.openingCtx.Err(); err != nil {
		if ctxErr := r.ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return errSubscriptionOpeningTimedOut
	}
	return nil
}

func (r *subscriptionRunner) awaitOpeningSourceIdle() error {
	idle := r.s.calls.idle()
	if channelClosed(idle) {
		return nil
	}
	select {
	case <-idle:
		return nil
	case <-r.s.draining:
		return errSubscriptionDraining
	case <-r.ctx.Done():
		return r.ctx.Err()
	case <-r.openingCtx.Done():
		if err := r.ctx.Err(); err != nil {
			return err
		}
		return errSubscriptionOpeningTimedOut
	}
}

func (r *subscriptionRunner) failOpening(cause error) (*jsonrpc.Error, error) {
	r.cancel()
	return internalSubscriptionError("the event subscription could not be opened"), cause
}

func (r *subscriptionRunner) openingSourceError(cause error, message string) (*jsonrpc.Error, error) {
	r.cancel()
	switch {
	case errors.Is(cause, events.ErrInvalidArguments):
		return sourceInvalidArgumentsError(), cause
	case errors.Is(cause, events.ErrEnded):
		return r.sourceEndedError(cause), cause
	default:
		return internalSubscriptionError(message), cause
	}
}

func sourceInvalidArgumentsError() *jsonrpc.Error {
	return &jsonrpc.Error{
		Code:    jsonrpc.CodeInvalidParams,
		Message: "the event source rejected the subscription's arguments",
	}
}

type endReasonCarrier interface {
	EndReason() string
}

func sourceEndReason(err error) string {
	var carrier endReasonCarrier
	if errors.As(err, &carrier) {
		return carrier.EndReason()
	}
	return ""
}

func (r *subscriptionRunner) sourceEndedError(cause error) *jsonrpc.Error {
	return &jsonrpc.Error{
		Code:    eventsclient.CodeNotFound,
		Message: "the event source has ended",
		Data: endReasonData(r.s.logger, endReasonFromSource,
			sourceEndReason(cause), ""),
	}
}

func (r *subscriptionRunner) finishOpening(truncated bool) {
	r.cancelOpening()
	r.s.logger.Info("mcp: an event subscription has opened", "truncated", truncated)
	if r.guardConfigured() {
		r.nextGuardAt = r.now().Add(r.s.guardEvery)
	}
}

func (r *subscriptionRunner) startWrittenReporting() {
	r.writtenCtx = context.WithoutCancel(r.subCtx)
	if r.s.draining == nil {
		return
	}
	ctx, cancel := context.WithCancel(r.writtenCtx)
	r.writtenCtx = ctx
	stop := make(chan struct{})
	done := make(chan struct{})
	var once sync.Once
	stopFunc := func() {
		once.Do(func() {
			close(stop)
			cancel()
			<-done
		})
	}
	r.s.guardMu.Lock()
	r.s.stopWritten = stopFunc
	r.s.guardMu.Unlock()
	go func() {
		defer close(done)
		select {
		case <-r.s.draining:
			timer := time.NewTimer(streamDrainWriteTimeout)
			defer timer.Stop()
			select {
			case <-timer.C:
				cancel()
			case <-stop:
			}
		case <-stop:
		}
	}()
}

func (r *subscriptionRunner) reportWritten(written []events.Event) {
	if len(written) == 0 {
		return
	}
	ctx := r.writtenCtx
	if ctx == nil {
		ctx = context.WithoutCancel(r.subCtx)
	}
	r.s.calls.written(ctx, written)
}

func (r *subscriptionRunner) finishFirstActiveFailure(err error) {
	r.cancel()
	r.logEnded(r.writeFailureReason(err))
}

func (r *subscriptionRunner) logEnded(reason string) {
	r.s.logger.Info("mcp: an event subscription has ended", "reason", reason, "sent", r.sent)
}

func (r *subscriptionRunner) writeFailureReason(err error) string {
	if isWriteTimeout(err) {
		return "write_failed"
	}
	if r.ctx.Err() != nil {
		return "disconnected"
	}
	return "write_failed"
}

func isWriteTimeout(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var timeout interface{ Timeout() bool }
	return errors.As(err, &timeout) && timeout.Timeout()
}

func (r *subscriptionRunner) guardConfigured() bool {
	return r.s.guard != nil && r.s.guardEvery > 0
}

func (r *subscriptionRunner) isDraining() bool {
	if r.s.draining == nil {
		return false
	}
	select {
	case <-r.s.draining:
		return true
	default:
		return false
	}
}

func (r *subscriptionRunner) finishIfEnding() bool {
	if r.ctx.Err() != nil {
		r.finishDisconnected()
		return true
	}
	if r.isDraining() {
		r.finishDrained()
		return true
	}
	return false
}

func (r *subscriptionRunner) finishDisconnected() {
	r.cancel()
	r.logEnded("disconnected")
}

func (r *subscriptionRunner) finishWriteFailure(err error) bool {
	r.cancel()
	r.logEnded(r.writeFailureReason(err))
	return true
}

func (r *subscriptionRunner) finishDrained() {
	r.cancel()
	reason := "drained"
	if err := r.s.frames.end(); err != nil {
		reason = r.writeFailureReason(err)
	}
	r.logEnded(reason)
}

func (r *subscriptionRunner) finishTerminated(reason *jsonrpc.Error, logReason string) {
	r.cancel()
	actual := logReason
	if err := r.s.frames.terminated(reason); err != nil {
		actual = r.writeFailureReason(err)
	} else if err := r.s.frames.end(); err != nil {
		actual = r.writeFailureReason(err)
	}
	r.logEnded(actual)
}

func (r *subscriptionRunner) finishFinalAlone(logReason string) {
	r.cancel()
	actual := logReason
	if err := r.s.frames.end(); err != nil {
		actual = r.writeFailureReason(err)
	}
	r.logEnded(actual)
}

func (r *subscriptionRunner) writeActive(cursor string, truncated bool) bool {
	if err := r.s.frames.active(cursor, truncated); err != nil {
		return r.finishWriteFailure(err)
	}
	r.lastMessageAt = r.now()
	return false
}

func (r *subscriptionRunner) beatIfDue() bool {
	now := r.now()
	if now.Before(r.lastMessageAt.Add(r.s.request.heartbeat)) {
		return false
	}
	if err := r.s.frames.beat(r.position); err != nil {
		return r.finishWriteFailure(err)
	}
	r.lastMessageAt = now
	if !r.retryPending {
		r.wantImmediateRead = true
	}
	return false
}

func (r *subscriptionRunner) consumePage(page sourcePage) bool {
	if r.readFailing {
		r.s.logger.Info("mcp: reading events works again")
		r.readFailing = false
	}
	r.retryPending = false
	r.retryDelay = readRetryInitialDelay
	r.changed = page.changed
	var written []events.Event
	defer func() { r.reportWritten(written) }()
	r.takeRecheck(page.recheck)
	if page.Truncated {
		if r.writeActive(page.Cursor, true) {
			return true
		}
		r.position = page.Cursor
		r.wantImmediateRead = true
		return false
	}
	for _, event := range page.Events {
		if r.finishIfEnding() {
			return true
		}
		if r.applyDueGuard() {
			return true
		}
		data, skipErr, tooLarge := r.checkEvent(event)
		if skipErr != nil || tooLarge {
			if skipErr != nil {
				r.s.logger.Warn("mcp: an event is skipped",
					"event_id", event.ID, "error", skipErr)
			} else {
				r.s.logger.Warn("mcp: an event is skipped",
					"event_id", event.ID, "size", len(data))
			}
			if r.writeActive(event.Cursor, true) {
				return true
			}
			r.position = event.Cursor
			continue
		}
		if err := r.s.frames.event(r.s.request.name, event, data); err != nil {
			return r.finishWriteFailure(err)
		}
		written = append(written, event)
		r.lastMessageAt = r.now()
		r.sent++
		r.position = event.Cursor
	}
	r.position = page.Cursor
	if page.More {
		r.wantImmediateRead = true
	}
	return false
}

// takeRecheck keeps a request the previous channel closed with before the read's fresh channel replaces it.
func (r *subscriptionRunner) takeRecheck(channel <-chan struct{}) {
	if r.recheck != nil && channelClosed(r.recheck) && r.guardConfigured() {
		r.pendingGuard = true
	}
	r.recheck = channel
}

func (r *subscriptionRunner) checkEvent(event events.Event) (json.RawMessage, error, bool) {
	if event.ID == "" {
		return nil, errors.New("the event has no identifier"), false
	}
	if event.Time.IsZero() {
		return nil, errors.New("the event has no time"), false
	}
	data, err := marshalEventPayload(event.Payload)
	if err != nil {
		return nil, err, false
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("the event payload is not a JSON object"), false
	}
	if int64(len(data)) > r.s.maxEventBytes {
		return data, nil, true
	}
	return data, nil, false
}

func marshalEventPayload(payload any) (data json.RawMessage, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("the event payload could not be encoded as JSON: %v", recovered)
		}
	}()
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("the event payload could not be encoded as JSON: %w", err)
	}
	return encoded, nil
}

func (r *subscriptionRunner) handleReadAnswer(ans result[sourcePage]) bool {
	r.readInFlight = false
	r.readAnswer = nil
	if r.finishIfEnding() {
		return true
	}
	if r.beatIfDue() {
		return true
	}
	if ans.err != nil {
		return r.handleReadFailure(ans.err, ans.value.recheck)
	}
	return r.consumePage(ans.value)
}

func (r *subscriptionRunner) handleReadFailure(err error, recheck <-chan struct{}) bool {
	if r.finishIfEnding() {
		return true
	}
	r.takeRecheck(recheck)
	switch {
	case errors.Is(err, events.ErrEnded):
		r.finishTerminated(r.sourceEndedError(err), "source_ended")
		return true
	case errors.Is(err, events.ErrInvalidArguments):
		r.finishTerminated(sourceInvalidArgumentsError(), "invalid_arguments")
		return true
	default:
		if !r.readFailing {
			r.readFailing = true
			r.s.logger.Warn("mcp: reading events failed", "error", err)
		}
		if werr := r.s.frames.failed(internalSubscriptionError(
			"the event source could not be read")); werr != nil {
			return r.finishWriteFailure(werr)
		}
		r.lastMessageAt = r.now()
		r.retryPending = true
		r.wantImmediateRead = false
		r.retryAt = r.lastMessageAt.Add(r.retryDelay)
		r.retryDelay = nextRetryDelay(r.retryDelay)
		return false
	}
}

func nextRetryDelay(delay time.Duration) time.Duration {
	if delay >= readRetryMaxDelay {
		return readRetryMaxDelay
	}
	delay *= 2
	if delay > readRetryMaxDelay {
		return readRetryMaxDelay
	}
	return delay
}

func (r *subscriptionRunner) handleGuardAnswer(ans result[verdict]) bool {
	r.guardInFlight = false
	r.guardAnswer = nil
	if r.finishIfEnding() {
		return true
	}
	if r.beatIfDue() {
		return true
	}
	if ans.err != nil {
		r.s.logger.Warn("mcp: the guard could not be checked",
			"guard", r.s.guardName, "error", ans.err)
		if r.guardConfigured() {
			r.nextGuardAt = r.now().Add(r.s.guardEvery)
		}
		return false
	}
	if ans.value.refusal == nil {
		if r.guardConfigured() {
			r.nextGuardAt = r.now().Add(r.s.guardEvery)
		}
		return false
	}
	if ans.value.unauthenticated {
		r.finishFinalAlone("unauthenticated")
		return true
	}
	logReason := "access_lost"
	if ans.value.refusal.Code == eventsclient.CodeInvalidParams {
		logReason = "invalid_arguments"
	}
	r.finishTerminated(r.guardRefusal(ans.value), logReason)
	return true
}

func (r *subscriptionRunner) guardRefusal(ruling verdict) *jsonrpc.Error {
	if ruling.refusal == nil {
		return nil
	}
	ruling.refusal.Data = endReasonData(r.s.logger, endReasonFromGuard, ruling.reason,
		ruling.reasonCause)
	return ruling.refusal
}

func (r *subscriptionRunner) applyDueGuard() bool {
	if !r.guardConfigured() {
		return false
	}
	for {
		if r.guardInFlight {
			select {
			case ans := <-r.guardAnswer:
				if r.handleGuardAnswer(ans) {
					return true
				}
			case <-r.ctx.Done():
				r.finishDisconnected()
				return true
			case <-r.s.draining:
				r.finishDrained()
				return true
			}
			return false
		}
		if !r.launchDueGuard(r.now()) {
			return false
		}
	}
}

func (r *subscriptionRunner) launchDueGuard(now time.Time) bool {
	if !r.pendingGuard && now.Before(r.nextGuardAt) {
		return false
	}
	if !channelClosed(r.guardReturned) {
		r.pendingGuard = true
		return false
	}
	r.launchGuard()
	return true
}

func (r *subscriptionRunner) launchGuard() {
	answer, returned := supervise(r.subCtx, eventSourceCallLimit, r.s.logger, r.s.guard)
	r.s.trackGuard(returned)
	r.guardAnswer = answer
	r.guardReturned = returned
	r.guardInFlight = true
	r.pendingGuard = false
}

// guardReturnWait returns the most recent guard run's returned channel to
// watch, or nil. A pending run watches even a closed channel so the loop
// re-evaluates at once.
func (r *subscriptionRunner) guardReturnWait() <-chan struct{} {
	if r.guardReturned == nil {
		return nil
	}
	if !channelClosed(r.guardReturned) || (r.pendingGuard && !r.guardInFlight) {
		return r.guardReturned
	}
	return nil
}

func (r *subscriptionRunner) launchRead(now time.Time) {
	r.changed = nil
	r.readInFlight = true
	r.lastReadStart = now
	r.readAnswer = r.s.calls.read(r.subCtx, r.position, r.notBefore)
	idle := r.s.calls.idle()
	if channelClosed(idle) {
		r.sourceIdle = nil
	} else {
		r.sourceIdle = idle
	}
}

func (r *subscriptionRunner) loop() (*jsonrpc.Error, error) {
	var (
		timer    clock.Timer
		armed    bool
		armedFor time.Time
	)
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		if r.finishIfEnding() {
			return nil, nil
		}
		if r.recheck != nil && channelClosed(r.recheck) {
			r.recheck = nil
			if r.guardConfigured() {
				r.pendingGuard = true
			}
		}
		if r.sourceIdle != nil && channelClosed(r.sourceIdle) {
			r.sourceIdle = nil
		}
		now := r.now()
		beatDue := !now.Before(r.lastMessageAt.Add(r.s.request.heartbeat))
		if beatDue {
			if err := r.s.frames.beat(r.position); err != nil {
				r.finishWriteFailure(err)
				return nil, nil
			}
			r.lastMessageAt = r.now()
			now = r.lastMessageAt
			if r.finishIfEnding() {
				return nil, nil
			}
			if !r.retryPending && (r.readInFlight || r.sourceIdle != nil) {
				// The beat still owes its read once the call in flight answers.
				r.wantImmediateRead = true
			}
		}
		if r.guardConfigured() && !r.guardInFlight {
			r.launchDueGuard(now)
		}

		// The switch, the spacing branch and the binding must share this
		// snapshot: a channel closed between two separate evaluations is
		// served by none.
		changedClosed := r.changed != nil && channelClosed(r.changed)
		if !r.readInFlight && r.sourceIdle == nil {
			switch {
			case r.retryPending:
				if !now.Before(r.retryAt) {
					r.retryPending = false
					r.launchRead(now)
				}
			case r.wantImmediateRead:
				r.wantImmediateRead = false
				r.launchRead(now)
			case beatDue:
				r.launchRead(now)
			case changedClosed &&
				!now.Before(r.lastReadStart.Add(changedReadMinSpacing)):
				r.launchRead(now)
			}
		}

		next := r.lastMessageAt.Add(r.s.request.heartbeat)
		consider := func(deadline time.Time) {
			if deadline.Before(next) {
				next = deadline
			}
		}
		if r.retryPending && r.retryAt.After(now) {
			consider(r.retryAt)
		}
		if r.guardConfigured() && !r.guardInFlight && !r.pendingGuard &&
			r.nextGuardAt.After(now) {
			consider(r.nextGuardAt)
		}
		if changedClosed && !r.retryPending &&
			!r.readInFlight && r.sourceIdle == nil && !r.wantImmediateRead {
			deadline := r.lastReadStart.Add(changedReadMinSpacing)
			if deadline.After(now) {
				consider(deadline)
			}
		}
		if !armed || !armedFor.Equal(next) {
			reading := r.now()
			wait := max(next.Sub(reading), 0)
			if timer == nil {
				timer = r.timeSource().NewTimer(wait)
			} else {
				timer.Reset(wait)
			}
			armed = true
			armedFor = next
			if !realClockReading(reading) {
				// An Advance between the reading and the arming would push the
				// timer past next.
				for rearms := 0; ; {
					after := r.now()
					if !next.After(after) {
						timer.Reset(0)
						break
					}
					if after.Equal(reading) || rearms == maxTimerRearms {
						break
					}
					timer.Reset(next.Sub(after))
					reading = after
					rearms++
				}
			}
		}

		var (
			idleC          <-chan struct{}
			guardReturnedC <-chan struct{}
			changedC       <-chan struct{}
			recheckC       <-chan struct{}
			drainingC      <-chan struct{}
			guardAnswerC   <-chan result[verdict]
			readAnswerC    <-chan result[sourcePage]
			timerC         <-chan time.Time
		)
		timerC = timer.C()
		if r.sourceIdle != nil {
			idleC = r.sourceIdle
		}
		guardReturnedC = r.guardReturnWait()
		if r.changed != nil && !changedClosed {
			changedC = r.changed
		}
		if r.recheck != nil {
			recheckC = r.recheck
		}
		if r.s.draining != nil {
			drainingC = r.s.draining
		}
		if r.guardInFlight {
			guardAnswerC = r.guardAnswer
		}
		if r.readInFlight {
			readAnswerC = r.readAnswer
		}
		select {
		case <-r.ctx.Done():
			r.finishDisconnected()
			return nil, nil
		case <-drainingC:
			r.finishDrained()
			return nil, nil
		case <-timerC:
			armed = false
		case <-idleC:
			r.sourceIdle = nil
		case <-guardReturnedC:
		case <-changedC:
		case <-recheckC:
		case ans := <-guardAnswerC:
			if r.handleGuardAnswer(ans) {
				return nil, nil
			}
		case ans := <-readAnswerC:
			if r.handleReadAnswer(ans) {
				return nil, nil
			}
		}
	}
}

func channelClosed(ch <-chan struct{}) bool {
	if ch == nil {
		return true
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func internalSubscriptionError(message string) *jsonrpc.Error {
	return &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: message}
}
