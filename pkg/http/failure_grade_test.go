package http

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	nethttp "net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/log"
)

const (
	returnedFailureBelow500Message = "an operation's handler failed with a declared status below 500"
	accessLogServedMessage         = "an HTTP request was served"
)

type graderCall struct {
	f   ReturnedFailure
	ctx context.Context
}

type recordingGrader struct {
	mu     sync.Mutex
	decide func(context.Context, ReturnedFailure) (slog.Level, bool)
	calls  []graderCall
}

func newRecordingGrader(decide func(context.Context, ReturnedFailure) (slog.Level, bool)) *recordingGrader {
	return &recordingGrader{decide: decide}
}

func (g *recordingGrader) GradeFailure(ctx context.Context, f ReturnedFailure) (slog.Level, bool) {
	g.mu.Lock()
	g.calls = append(g.calls, graderCall{f: f, ctx: ctx})
	g.mu.Unlock()
	if g.decide == nil {
		return 0, false
	}
	return g.decide(ctx, f)
}

func (g *recordingGrader) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.calls)
}

func (g *recordingGrader) call(t *testing.T, n int) graderCall {
	t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	if n >= len(g.calls) {
		t.Fatalf("the grader was called %d times, and the test reads call %d", len(g.calls), n)
	}
	return g.calls[n]
}

func assembleEndpointWithGrader(t *testing.T, s endpointSettings, injected, logger *slog.Logger, responder ErrorResponder, grader FailureGrader, register func(Endpoint)) (nethttp.Handler, error) {
	t.Helper()
	r := newRouter([]listenerSettings{testListener(s.listenerName)}, []endpointSettings{s})
	r.open()
	register(endpointOf(t, r, s.name))
	r.seal()
	return r.endpoints[s.name].assemble(injected, logger, responder, nil, nil, grader)
}

func assembleGraded(t *testing.T, responder ErrorResponder, grader FailureGrader, register func(Endpoint)) nethttp.Handler {
	t.Helper()
	logger, _ := newRecordingLogger()
	buildLogger, _ := newRecordingLogger()
	handler, err := assembleEndpointWithGrader(t, testSettings("public"), logger, buildLogger, responder, grader, register)
	if err != nil {
		t.Fatalf("assembling the endpoint: %v", err)
	}
	return handler
}

func newGradedFailureRig(
	t *testing.T,
	form, operationID string,
	responses []Response,
	responder *recordingResponder,
	grader FailureGrader,
	run func(*gin.Context, context.Context) error,
) *returnedFailureRig {
	t.Helper()
	logger, records := newRecordingLogger()
	buildLogger, _ := newRecordingLogger()
	rig := &returnedFailureRig{records: records}
	var delivered ErrorResponder
	if responder != nil {
		rig.responder = responder
		delivered = responder
	}
	assembled, err := assembleEndpointWithGrader(t, testSettings("public"), logger, buildLogger, delivered, grader, func(e Endpoint) {
		e.Use(Middleware{
			Name:  "capture-context",
			Stage: StageObserve,
			Handler: func(c *gin.Context) {
				rig.captured = c
				c.Next()
				rig.errorEntries = make([]*gin.Error, len(c.Errors))
				copy(rig.errorEntries, c.Errors)
			},
		})
		registerOperationFailureRoute(e, form, operationID, responses, rig, run)
	})
	if err != nil {
		t.Fatalf("assembling the endpoint: %v", err)
	}
	rig.handler = assembled
	return rig
}

func allRecords(h *recordingHandler) []slog.Record {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]slog.Record, len(h.records))
	for i, r := range h.records {
		out[i] = r.Clone()
	}
	return out
}

func gradedRecords(h *recordingHandler) []slog.Record {
	var out []slog.Record
	for _, r := range allRecords(h) {
		if r.Message != accessLogServedMessage {
			out = append(out, r)
		}
	}
	return out
}

func recordAttrs(r slog.Record) map[string]string {
	attrs := make(map[string]string)
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.String()
		return true
	})
	return attrs
}

func recordText(r slog.Record) string {
	text := r.Level.String() + " " + r.Message
	r.Attrs(func(a slog.Attr) bool {
		text += fmt.Sprintf(" %s=%v", a.Key, a.Value.Any())
		return true
	})
	return text
}

func errorEntryTypes(entries []*gin.Error) []string {
	out := make([]string, len(entries))
	for i, entry := range entries {
		out[i] = fmt.Sprintf("%T", entry.Err)
	}
	return out
}

// TestDefaultFailureGradeGradesEachCase checks each case of the default grading and its order.
func TestDefaultFailureGradeGradesEachCase(t *testing.T) {
	endedCancel := func() context.Context {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx
	}
	endedDeadline := func() context.Context {
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		t.Cleanup(cancel)
		return ctx
	}
	cases := []struct {
		name       string
		ctx        func() context.Context
		failure    ReturnedFailure
		wantLevel  slog.Level
		wantRecord bool
	}{
		{
			name:       "ended context with a wrapped cancellation",
			ctx:        endedCancel,
			failure:    ReturnedFailure{Operation: "the.module.op", Status: 503, Declared: true, Err: fmt.Errorf("wrapped: %w", context.Canceled)},
			wantLevel:  slog.LevelDebug,
			wantRecord: true,
		},
		{
			name:       "ended context with a wrapped deadline",
			ctx:        endedDeadline,
			failure:    ReturnedFailure{Operation: "the.module.op", Status: 504, Declared: true, Err: fmt.Errorf("wrapped: %w", context.DeadlineExceeded)},
			wantLevel:  slog.LevelDebug,
			wantRecord: true,
		},
		{
			name:       "ended context with a plain error on a declared 404",
			ctx:        endedCancel,
			failure:    ReturnedFailure{Operation: "the.module.op", Status: 404, Declared: true, Err: errors.New("plain")},
			wantLevel:  0,
			wantRecord: false,
		},
		{
			name:       "ended context with a plain error undeclared",
			ctx:        endedCancel,
			failure:    ReturnedFailure{Operation: "the.module.op", Status: 500, Declared: false, Err: errors.New("plain")},
			wantLevel:  slog.LevelError,
			wantRecord: true,
		},
		{
			name:       "live context with context.Canceled undeclared",
			ctx:        context.Background,
			failure:    ReturnedFailure{Operation: "the.module.op", Status: 500, Declared: false, Err: context.Canceled},
			wantLevel:  slog.LevelError,
			wantRecord: true,
		},
		{
			name:       "live context with a wrapped deadline undeclared",
			ctx:        context.Background,
			failure:    ReturnedFailure{Operation: "the.module.op", Status: 500, Declared: false, Err: fmt.Errorf("wrapped: %w", context.DeadlineExceeded)},
			wantLevel:  slog.LevelError,
			wantRecord: true,
		},
		{
			name:       "declared 503 wrapping ErrDraining",
			ctx:        context.Background,
			failure:    ReturnedFailure{Operation: "the.module.op", Status: 503, Declared: true, Err: fmt.Errorf("draining: %w", ErrDraining)},
			wantLevel:  slog.LevelDebug,
			wantRecord: true,
		},
		{
			name:       "declared 503 not wrapping ErrDraining",
			ctx:        context.Background,
			failure:    ReturnedFailure{Operation: "the.module.op", Status: 503, Declared: true, Err: errors.New("other")},
			wantLevel:  slog.LevelWarn,
			wantRecord: true,
		},
		{
			name:       "undeclared 503 wrapping ErrDraining",
			ctx:        context.Background,
			failure:    ReturnedFailure{Status: 503, Declared: false, Err: ErrDraining},
			wantLevel:  slog.LevelError,
			wantRecord: true,
		},
		{
			name:       "declared 500",
			ctx:        context.Background,
			failure:    ReturnedFailure{Operation: "the.module.op", Status: 500, Declared: true, Err: errors.New("broken")},
			wantLevel:  slog.LevelWarn,
			wantRecord: true,
		},
		{
			name:       "declared 404",
			ctx:        context.Background,
			failure:    ReturnedFailure{Operation: "the.module.op", Status: 404, Declared: true, Err: errors.New("missing")},
			wantLevel:  0,
			wantRecord: false,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			level, record := DefaultFailureGrade(c.ctx(), c.failure)
			if level != c.wantLevel || record != c.wantRecord {
				t.Errorf("DefaultFailureGrade returned (%v, %v), want (%v, %v)",
					level, record, c.wantLevel, c.wantRecord)
			}
		})
	}
}

// TestDefaultFailureGradeAsAGraderMatchesNoGrader checks that a delivered grader deferring to DefaultFailureGrade leaves the same records and gin error entries as no grader for each case on both operation forms.
func TestDefaultFailureGradeAsAGraderMatchesNoGrader(t *testing.T) {
	const operationID = "the.module.default-graded"
	base := []Response{{Status: nethttp.StatusNoContent, Description: "No content"}}
	cases := []struct {
		name         string
		responses    []Response
		ctx          func() context.Context
		run          func(context.Context) error
		wantCode     int
		wantLevel    slog.Level
		wantMessage  string
		wantGinEntry bool
	}{
		{
			name:         "an undeclared plain error",
			responses:    base,
			run:          func(context.Context) error { return errors.New("the store is gone") },
			wantCode:     nethttp.StatusInternalServerError,
			wantLevel:    slog.LevelError,
			wantMessage:  returnedFailureErrorMessage,
			wantGinEntry: true,
		},
		{
			name:      "a declared server fault",
			responses: append(append([]Response(nil), base...), ProblemResponse(nethttp.StatusServiceUnavailable, "Unavailable")),
			run: func(context.Context) error {
				return Fault{Status: nethttp.StatusServiceUnavailable, Type: "urn:test:unavailable", Detail: "try again later"}
			},
			wantCode:    nethttp.StatusServiceUnavailable,
			wantLevel:   slog.LevelWarn,
			wantMessage: returnedFailureWarnMessage,
		},
		{
			name:      "a declared client fault",
			responses: append(append([]Response(nil), base...), ProblemResponse(nethttp.StatusNotFound, "Not Found")),
			run: func(context.Context) error {
				return Fault{Status: nethttp.StatusNotFound, Type: "urn:test:missing", Detail: "no such item"}
			},
			wantCode: nethttp.StatusNotFound,
		},
		{
			name:        "a declared drain cause",
			responses:   append(append([]Response(nil), base...), ProblemResponse(nethttp.StatusServiceUnavailable, "Unavailable")),
			run:         func(context.Context) error { return ErrDraining },
			wantCode:    nethttp.StatusServiceUnavailable,
			wantLevel:   slog.LevelDebug,
			wantMessage: returnedDrainingDebugMessage,
		},
		{
			name:      "a cancellation after the request context ended",
			responses: base,
			ctx: func() context.Context {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx
			},
			run:         func(ctx context.Context) error { return ctx.Err() },
			wantCode:    nethttp.StatusInternalServerError,
			wantLevel:   slog.LevelDebug,
			wantMessage: returnedFailureDebugMessage,
		},
	}
	for _, form := range []string{"Operation.Handle", "ReplyOperation.Handle"} {
		for _, c := range cases {
			t.Run(form+"/"+c.name, func(t *testing.T) {
				plainResponder := &recordingResponder{}
				plain := newGradedFailureRig(t, form, operationID, c.responses, plainResponder, nil, func(_ *gin.Context, ctx context.Context) error {
					return c.run(ctx)
				})
				defaultResponder := &recordingResponder{}
				grader := newRecordingGrader(DefaultFailureGrade)
				deferred := newGradedFailureRig(t, form, operationID, c.responses, defaultResponder, grader, func(_ *gin.Context, ctx context.Context) error {
					return c.run(ctx)
				})

				var plainCtx, deferredCtx context.Context
				if c.ctx != nil {
					plainCtx, deferredCtx = c.ctx(), c.ctx()
				}
				plainRecorder := plain.serve(t, plainCtx)
				deferredRecorder := deferred.serve(t, deferredCtx)

				if plainRecorder.Code != c.wantCode || deferredRecorder.Code != c.wantCode {
					t.Fatalf("the operation answered %d without a grader and %d with one, want %d",
						plainRecorder.Code, deferredRecorder.Code, c.wantCode)
				}
				if grader.count() != 1 {
					t.Fatalf("the grader was called %d times for one returned failure, want once", grader.count())
				}
				if c.wantMessage == "" {
					if got := gradedRecords(deferred.records); len(got) != 0 {
						t.Errorf("wrote %d failure records, want none: %v", len(got), got)
					}
				} else {
					got := gradedRecords(deferred.records)
					if len(got) != 1 {
						t.Fatalf("wrote %d failure records, want exactly one: %v", len(got), got)
					}
					if got[0].Level != c.wantLevel || got[0].Message != c.wantMessage {
						t.Errorf("wrote %v %q, want %v %q", got[0].Level, got[0].Message, c.wantLevel, c.wantMessage)
					}
				}
				plainRecords, deferredRecords := allRecords(plain.records), allRecords(deferred.records)
				if len(plainRecords) != len(deferredRecords) {
					t.Fatalf("wrote %d records without a grader and %d with one, want the same",
						len(plainRecords), len(deferredRecords))
				}
				for i := range plainRecords {
					if got, want := recordText(deferredRecords[i]), recordText(plainRecords[i]); got != want {
						t.Errorf("record %d with a grader reads %q, without one %q", i, got, want)
					}
				}
				if len(deferred.errorEntries) != len(plain.errorEntries) {
					t.Fatalf("gin's error list carries %d entries with a grader and %d without one, want the same",
						len(deferred.errorEntries), len(plain.errorEntries))
				}
				if c.wantGinEntry && len(deferred.errorEntries) != 1 {
					t.Fatalf("gin's error list carries %d entries, want exactly one", len(deferred.errorEntries))
				}
				if got, want := errorEntryTypes(deferred.errorEntries), errorEntryTypes(plain.errorEntries); !slices.Equal(got, want) {
					t.Errorf("gin's error entries are %v with a grader and %v without one", got, want)
				}
			})
		}
	}
}

// TestAGraderDecidesTheLevelAndRecord checks that a delivered grader sets the level and whether the record is written, while the response, message, attributes and gin error entry stay the module's, on both operation forms.
func TestAGraderDecidesTheLevelAndRecord(t *testing.T) {
	const operationID = "the.module.graded-failure"
	base := []Response{{Status: nethttp.StatusNoContent, Description: "No content"}}
	cases := []struct {
		name         string
		responses    []Response
		ctx          func() context.Context
		run          func(context.Context) error
		decide       func(context.Context, ReturnedFailure) (slog.Level, bool)
		wantCode     int
		wantLevel    slog.Level
		wantRecord   bool
		wantMessage  string
		wantGinEntry bool
	}{
		{
			name:      "a declared 404 graded Warn",
			responses: append(append([]Response(nil), base...), ProblemResponse(nethttp.StatusNotFound, "Not Found")),
			run: func(context.Context) error {
				return Fault{Status: nethttp.StatusNotFound, Type: "urn:test:missing", Detail: "no such item"}
			},
			decide:      func(context.Context, ReturnedFailure) (slog.Level, bool) { return slog.LevelWarn, true },
			wantCode:    nethttp.StatusNotFound,
			wantLevel:   slog.LevelWarn,
			wantRecord:  true,
			wantMessage: returnedFailureBelow500Message,
		},
		{
			name:      "a declared 503 graded not recorded",
			responses: append(append([]Response(nil), base...), ProblemResponse(nethttp.StatusServiceUnavailable, "Unavailable")),
			run: func(context.Context) error {
				return Fault{Status: nethttp.StatusServiceUnavailable, Type: "urn:test:unavailable", Detail: "try again later"}
			},
			decide:     func(context.Context, ReturnedFailure) (slog.Level, bool) { return slog.LevelError, false },
			wantCode:   nethttp.StatusServiceUnavailable,
			wantRecord: false,
		},
		{
			name:         "an undeclared failure graded not recorded",
			responses:    base,
			run:          func(context.Context) error { return errors.New("the store is gone") },
			decide:       func(context.Context, ReturnedFailure) (slog.Level, bool) { return slog.LevelWarn, false },
			wantCode:     nethttp.StatusInternalServerError,
			wantRecord:   false,
			wantGinEntry: true,
		},
		{
			name:      "an undeclared cancellation graded Error",
			responses: base,
			ctx: func() context.Context {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx
			},
			run:         func(ctx context.Context) error { return ctx.Err() },
			decide:      func(context.Context, ReturnedFailure) (slog.Level, bool) { return slog.LevelError, true },
			wantCode:    nethttp.StatusInternalServerError,
			wantLevel:   slog.LevelError,
			wantRecord:  true,
			wantMessage: returnedFailureDebugMessage,
		},
		{
			name:      "a non-standard level",
			responses: append(append([]Response(nil), base...), ProblemResponse(nethttp.StatusNotFound, "Not Found")),
			run: func(context.Context) error {
				return Fault{Status: nethttp.StatusNotFound, Type: "urn:test:missing", Detail: "no such item"}
			},
			decide:      func(context.Context, ReturnedFailure) (slog.Level, bool) { return slog.Level(2), true },
			wantCode:    nethttp.StatusNotFound,
			wantLevel:   slog.Level(2),
			wantRecord:  true,
			wantMessage: returnedFailureBelow500Message,
		},
	}
	for _, form := range []string{"Operation.Handle", "ReplyOperation.Handle"} {
		for _, c := range cases {
			t.Run(form+"/"+c.name, func(t *testing.T) {
				var returned error
				responder := &recordingResponder{}
				grader := newRecordingGrader(c.decide)
				rig := newGradedFailureRig(t, form, operationID, c.responses, responder, grader, func(_ *gin.Context, ctx context.Context) error {
					returned = c.run(ctx)
					return returned
				})
				var requestCtx context.Context
				if c.ctx != nil {
					requestCtx = c.ctx()
				}
				recorder := rig.serve(t, requestCtx)
				if recorder.Code != c.wantCode {
					t.Fatalf("the operation answered %d, want %d", recorder.Code, c.wantCode)
				}
				if grader.count() != 1 {
					t.Fatalf("the grader was called %d times for one returned failure, want once", grader.count())
				}
				if responder.calls() != 1 {
					t.Fatalf("the responder was asked %d times, want once", responder.calls())
				}
				if got := responder.problem(t, 0); got.Status != c.wantCode {
					t.Errorf("the responder was handed the status %d, want %d", got.Status, c.wantCode)
				}
				records := gradedRecords(rig.records)
				if !c.wantRecord {
					if len(records) != 0 {
						t.Errorf("wrote %d failure records, want none: %v", len(records), records)
					}
				} else {
					if len(records) != 1 {
						t.Fatalf("wrote %d failure records, want exactly one: %v", len(records), records)
					}
					record := records[0]
					if record.Level != c.wantLevel {
						t.Errorf("the record has level %v, want %v", record.Level, c.wantLevel)
					}
					if record.Message != c.wantMessage {
						t.Errorf("the record reads %q, want %q", record.Message, c.wantMessage)
					}
					attrs := recordAttrs(record)
					wantAttrs := map[string]string{
						"operation": operationID,
						"status":    strconv.Itoa(c.wantCode),
						"error":     returned.Error(),
					}
					for key, want := range wantAttrs {
						if attrs[key] != want {
							t.Errorf("the record's %s is %q, want %q", key, attrs[key], want)
						}
					}
				}
				if c.wantGinEntry {
					requireGinErrorEntry(t, rig, returned)
				} else {
					requireNoGinErrorEntry(t, rig)
				}
			})
		}
	}
}

type observeGradeMarker struct{}

// TestGraderReceivesTheReturnedFailureAndItsRequestContext checks the grader is handed the operation ID, answered status, declared flag, the returned error as returned, the operation ID and a value bound by a StageObserve layer through the request context.
func TestGraderReceivesTheReturnedFailureAndItsRequestContext(t *testing.T) {
	const operationID = "the.module.graded-input"
	base := []Response{{Status: nethttp.StatusNoContent, Description: "No content"}}
	cases := []struct {
		name         string
		responses    []Response
		returned     error
		wantStatus   int
		wantDeclared bool
	}{
		{
			name:         "a declared wrapped failure",
			responses:    append(append([]Response(nil), base...), ProblemResponse(nethttp.StatusNotFound, "Not Found")),
			returned:     fmt.Errorf("wrapped: %w", Fault{Status: nethttp.StatusNotFound, Type: "urn:test:missing", Detail: "missing"}),
			wantStatus:   nethttp.StatusNotFound,
			wantDeclared: true,
		},
		{
			name:         "an undeclared failure",
			responses:    base,
			returned:     errors.New("plain failure"),
			wantStatus:   nethttp.StatusInternalServerError,
			wantDeclared: false,
		},
	}
	observe := Middleware{
		Name:  "graded-context-observer",
		Stage: StageObserve,
		Handler: func(c *gin.Context) {
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), observeGradeMarker{}, "observed"))
			c.Next()
		},
	}
	for _, form := range []string{"Operation.Handle", "ReplyOperation.Handle"} {
		for _, c := range cases {
			t.Run(form+"/"+c.name, func(t *testing.T) {
				logger, records := newRecordingLogger()
				buildLogger, _ := newRecordingLogger()
				var observed struct {
					operation    string
					operationOK  bool
					marker       any
					errIdentical bool
				}
				grader := newRecordingGrader(func(ctx context.Context, f ReturnedFailure) (slog.Level, bool) {
					observed.operation, observed.operationOK = OperationOf(ctx)
					observed.marker = ctx.Value(observeGradeMarker{})
					observed.errIdentical = any(f.Err) == any(c.returned)
					return slog.LevelWarn, true
				})
				responder := &recordingResponder{}
				rig := &returnedFailureRig{records: records, responder: responder}
				assembled, err := assembleEndpointWithGrader(t, testSettings("public"), logger, buildLogger, responder, grader, func(e Endpoint) {
					e.Use(observe)
					registerOperationFailureRoute(e, form, operationID, c.responses, rig, func(*gin.Context, context.Context) error {
						return c.returned
					})
				})
				if err != nil {
					t.Fatalf("assembling the endpoint: %v", err)
				}
				recorder := serveOnce(assembled, nethttp.MethodGet, "/items")
				if recorder.Code != c.wantStatus {
					t.Fatalf("the operation answered %d, want %d", recorder.Code, c.wantStatus)
				}
				if grader.count() != 1 {
					t.Fatalf("the grader was called %d times for one returned failure, want once", grader.count())
				}
				call := grader.call(t, 0)
				if call.f.Operation != operationID {
					t.Errorf("the grader was handed operation %q, want %q", call.f.Operation, operationID)
				}
				if call.f.Status != c.wantStatus {
					t.Errorf("the grader was handed status %d, want %d", call.f.Status, c.wantStatus)
				}
				if call.f.Declared != c.wantDeclared {
					t.Errorf("the grader was handed Declared %v, want %v", call.f.Declared, c.wantDeclared)
				}
				if !observed.errIdentical {
					t.Errorf("the grader was handed error %v, want the returned error %v itself", call.f.Err, c.returned)
				}
				if observed.operation != operationID || !observed.operationOK {
					t.Errorf("OperationOf on the grader's context returned (%q, %v), want (%q, true)",
						observed.operation, observed.operationOK, operationID)
				}
				if observed.marker != "observed" {
					t.Errorf("the grader's context carries the observe layer's value %v, want %q", observed.marker, "observed")
				}
			})
		}
	}
}

type gradedBindingInput struct {
	Name string `json:"name"`
}

// TestGraderIsNotCalledOffTheReturnedFailurePaths checks that no success, binding refusal, Fail from a middleware, handler panic or reply defect calls the grader.
func TestGraderIsNotCalledOffTheReturnedFailurePaths(t *testing.T) {
	t.Run("a success", func(t *testing.T) {
		grader := newRecordingGrader(nil)
		rig := newGradedFailureRig(t, "Operation.Handle", "the.module.success",
			[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}}, nil, grader,
			func(*gin.Context, context.Context) error { return nil })
		recorder := rig.serve(t, nil)
		if recorder.Code != nethttp.StatusNoContent {
			t.Fatalf("the operation answered %d, want 204", recorder.Code)
		}
		if grader.count() != 0 {
			t.Errorf("the grader was called %d times on a success, want none", grader.count())
		}
		if got := gradedRecords(rig.records); len(got) != 0 {
			t.Errorf("wrote %d records on a success, want none: %v", len(got), got)
		}
	})

	t.Run("a binding refusal", func(t *testing.T) {
		grader := newRecordingGrader(nil)
		operation := NewOperation[gradedBindingInput, struct{}](
			"the.module.bind", nethttp.MethodPost, "/items", "", "",
			&RequestBody{MediaType: "application/json", Required: true},
			[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
		)
		handler := assembleGraded(t, nil, grader, func(e Endpoint) {
			e.Route(operation.Method, operation.Path, operation.Handle(func(context.Context, gradedBindingInput) (struct{}, error) {
				t.Error("the handler ran with a body it could not have read")
				return struct{}{}, nil
			}))
		})
		request := httptest.NewRequest(nethttp.MethodPost, "/items", strings.NewReader(`{"name":"x"}`))
		request.Header.Set("Content-Type", "text/plain")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, request)
		if rec.Code != nethttp.StatusUnsupportedMediaType {
			t.Fatalf("a binding refusal answered %d, want 415", rec.Code)
		}
		if grader.count() != 0 {
			t.Errorf("the grader was called %d times on a binding refusal, want none", grader.count())
		}
	})

	t.Run("a Fail from a middleware", func(t *testing.T) {
		grader := newRecordingGrader(nil)
		handler := assembleGraded(t, nil, grader, func(e Endpoint) {
			e.Use(Middleware{
				Name:    "refuse",
				Stage:   StageGuard,
				Handler: failWith(Problem{Status: nethttp.StatusForbidden}),
			})
			e.Route(nethttp.MethodGet, "/items", filler)
		})
		recorder := serveOnce(handler, nethttp.MethodGet, "/items")
		if recorder.Code != nethttp.StatusForbidden {
			t.Fatalf("the middleware's Fail answered %d, want 403", recorder.Code)
		}
		if grader.count() != 0 {
			t.Errorf("the grader was called %d times on a Fail from a middleware, want none", grader.count())
		}
	})

	t.Run("a handler panic", func(t *testing.T) {
		grader := newRecordingGrader(nil)
		operation := NewOperation[struct{}, struct{}](
			"the.module.panic", nethttp.MethodGet, "/items", "", "", nil,
			[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
		)
		handler := assembleGraded(t, nil, grader, func(e Endpoint) {
			e.Route(operation.Method, operation.Path, operation.Handle(func(context.Context, struct{}) (struct{}, error) {
				panic("boom")
			}))
		})
		recorder := serveOnce(handler, nethttp.MethodGet, "/items")
		if recorder.Code != nethttp.StatusInternalServerError {
			t.Fatalf("a handler panic answered %d, want 500", recorder.Code)
		}
		if grader.count() != 0 {
			t.Errorf("the grader was called %d times on a handler panic, want none", grader.count())
		}
	})

	t.Run("an undeclared dynamic header", func(t *testing.T) {
		grader := newRecordingGrader(nil)
		operation := NewReplyOperation[struct{}](
			"the.module.reply", nethttp.MethodGet, "/items", "", "", nil,
			[]Response{jsonBodyResponse(nethttp.StatusOK)},
		)
		handler := assembleGraded(t, nil, grader, func(e Endpoint) {
			e.Route(operation.Method, operation.Path, operation.Handle(func(context.Context, struct{}, *Meta) (Reply, error) {
				return WithHeaders(JSONReply(nethttp.StatusOK, replyBody{Name: "alice"}),
					HeaderValue{Name: "X-Undeclared", Value: "x"}), nil
			}))
		})
		recorder := serveOnce(handler, nethttp.MethodGet, "/items")
		if recorder.Code != nethttp.StatusInternalServerError {
			t.Fatalf("an undeclared dynamic header answered %d, want 500", recorder.Code)
		}
		if grader.count() != 0 {
			t.Errorf("the grader was called %d times on an undeclared dynamic header, want none", grader.count())
		}
	})

	t.Run("an undeclared extension member", func(t *testing.T) {
		grader := newRecordingGrader(nil)
		operation := NewOperation[struct{}, struct{}](
			"the.module.read", nethttp.MethodGet, "/items", "", "", nil, closedProblemResponses(),
		)
		handler := assembleGraded(t, nil, grader, func(e Endpoint) {
			e.Route(operation.Method, operation.Path, operation.Handle(func(context.Context, struct{}) (struct{}, error) {
				return struct{}{}, Fault{
					Status:     nethttp.StatusConflict,
					Type:       "urn:test:conflict",
					Extensions: map[string]any{"undeclared_member": "x"},
				}
			}))
		})
		recorder := serveOnce(handler, nethttp.MethodGet, "/items")
		if recorder.Code != nethttp.StatusInternalServerError {
			t.Fatalf("an undeclared extension member answered %d, want 500", recorder.Code)
		}
		if grader.count() != 0 {
			t.Errorf("the grader was called %d times on an undeclared extension member, want none", grader.count())
		}
	})
}

// TestAFailureGraderDeliveredByAModuleGradesSocketAndDispatchedRequests checks that a module delivering FailureGrader grades a failure on a real connection and for a request handed in through Dispatcher.
func TestAFailureGraderDeliveredByAModuleGradesSocketAndDispatchedRequests(t *testing.T) {
	const operationID = "the.module.graded"
	grader := newRecordingGrader(func(context.Context, ReturnedFailure) (slog.Level, bool) {
		return slog.LevelWarn, true
	})
	logger, records := newRecordingLogger()
	serving := make(chan struct{})
	register := NewOperation[struct{}, struct{}](
		operationID, nethttp.MethodGet, "/items", "", "", nil,
		[]Response{
			{Status: nethttp.StatusNoContent, Description: "No content"},
			ProblemResponse(nethttp.StatusNotFound, "Not Found"),
		},
	)
	modules := []core.Module{
		Module(),
		(&stageProbe{
			name:     "probe.delivers-the-logger",
			provides: []core.Provision{{Token: (*log.Logger)(nil)}},
			product:  stubLogger{logger: logger},
		}).module(),
		(&stageProbe{
			name:     "probe.delivers-the-grader",
			provides: []core.Provision{{Token: (*FailureGrader)(nil)}},
			product:  grader,
		}).module(),
		(&stageProbe{
			name:     "probe.registers-the-routes",
			requires: requiresRouter(),
			onInit: func(reg *core.Registry) error {
				e, err := endpointFrom(reg, "public")
				if err != nil {
					return err
				}
				e.Route(register.Method, register.Path, register.Handle(func(context.Context, struct{}) (struct{}, error) {
					return struct{}{}, Fault{Status: nethttp.StatusNotFound, Type: "urn:test:missing", Detail: "no such item"}
				}))
				return nil
			},
			onServe: func(*core.Registry) error {
				close(serving)
				return nil
			},
		}).module(),
	}
	a := startAssembly(t, oneEndpoint("public"), modules...)
	a.waitForOrEnd(t, serving, "the endpoint to be served")
	r, err := routerFrom(a.reg)
	if err != nil {
		t.Fatalf("taking this module's product out of the registry: %v", err)
	}
	addr, err := boundAddr(r, "public")
	if err != nil {
		t.Fatalf("finding the address the endpoint bound: %v", err)
	}
	d, err := core.Resolve[Dispatcher](a.reg)
	if err != nil {
		t.Fatalf("taking up the Dispatcher capability: %v", err)
	}

	socket, err := getResponse(context.Background(), addr, "/items")
	if err != nil {
		t.Fatalf("the socket request failed: %v", err)
	}
	if socket.status != nethttp.StatusNotFound {
		t.Errorf("the socket request answered %d, want 404", socket.status)
	}
	dispatched := dispatchTo(t, d, context.Background(), "public", nethttp.MethodGet, "/items")
	if dispatched.Code != nethttp.StatusNotFound {
		t.Errorf("the dispatched request answered %d, want 404", dispatched.Code)
	}

	if grader.count() != 2 {
		t.Fatalf("the grader was called %d times for two returned failures, want twice", grader.count())
	}
	for i := 0; i < 2; i++ {
		call := grader.call(t, i)
		if call.f.Operation != operationID || call.f.Status != nethttp.StatusNotFound || !call.f.Declared {
			t.Errorf("call %d was handed %+v, want the declared 404 of %q", i, call.f, operationID)
		}
	}
	var failureRecords []string
	for _, record := range allRecords(records) {
		switch record.Message {
		case returnedFailureDebugMessage, returnedFailureErrorMessage, returnedDrainingDebugMessage, returnedFailureWarnMessage, returnedFailureBelow500Message:
			failureRecords = append(failureRecords, recordText(record))
		}
	}
	if len(failureRecords) != 2 {
		t.Fatalf("wrote %d failure records for two returned failures, want two: %v", len(failureRecords), failureRecords)
	}
	for i, got := range failureRecords {
		if !strings.HasPrefix(got, "WARN "+returnedFailureBelow500Message) {
			t.Errorf("failure record %d reads %q, want a Warn below-500 record", i, got)
		}
	}
}

// TestTwoFailureGradersFailTheStartup checks that two modules delivering FailureGrader fail the startup with ErrAmbiguousProvider naming both.
func TestTwoFailureGradersFailTheStartup(t *testing.T) {
	deliver := func(name string) core.Module {
		return (&stageProbe{
			name:     name,
			provides: []core.Provision{{Token: (*FailureGrader)(nil)}},
			product:  &recordingGrader{},
		}).module()
	}

	a := startAssembly(t, oneEndpoint("public"), Module(), deliver("probe.grade-one"), deliver("probe.grade-two"))

	runErr := a.stop(t)
	if !errors.Is(runErr, core.ErrAmbiguousProvider) {
		t.Fatalf("two modules delivering FailureGrader came back with %v, want a startup failure "+
			"wrapping core.ErrAmbiguousProvider", runErr)
	}
	mustContain(t, runErr.Error(), "probe.grade-one", "one of the two deliverers")
	mustContain(t, runErr.Error(), "probe.grade-two", "the other deliverer")
}

// flippingErrContext reports no error on its first Err call and context.Canceled from the second on, so a test can tell one reading of the request context from several.
type flippingErrContext struct {
	context.Context
	calls atomic.Int32
}

func (c *flippingErrContext) Err() error {
	if c.calls.Add(1) == 1 {
		return nil
	}
	return context.Canceled
}

// TestDefaultGradingReadsTheRequestContextErrorOnce checks that without a grader the level, the message and the gin error entry come from one reading of the request context's Err: a context that ends after the first reading still yields what main writes, and its Err is read once.
func TestDefaultGradingReadsTheRequestContextErrorOnce(t *testing.T) {
	const operationID = "the.module.one-reading"
	for _, form := range []string{"Operation.Handle", "ReplyOperation.Handle"} {
		t.Run(form, func(t *testing.T) {
			requestCtx := &flippingErrContext{Context: context.Background()}
			rig := newGradedFailureRig(t, form, operationID,
				[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
				nil, nil,
				func(*gin.Context, context.Context) error {
					return fmt.Errorf("wrapped: %w", context.Canceled)
				})
			recorder := rig.serve(t, requestCtx)
			if recorder.Code != nethttp.StatusInternalServerError {
				t.Fatalf("the operation answered %d, want 500", recorder.Code)
			}
			records := gradedRecords(rig.records)
			if len(records) != 1 {
				t.Fatalf("wrote %d failure records, want exactly one: %v", len(records), records)
			}
			if records[0].Level != slog.LevelError || records[0].Message != returnedFailureErrorMessage {
				t.Errorf("the record is %v %q, want %v %q",
					records[0].Level, records[0].Message, slog.LevelError, returnedFailureErrorMessage)
			}
			if len(rig.errorEntries) != 1 {
				t.Fatalf("gin's error list carries %d entries, want exactly one", len(rig.errorEntries))
			}
			if got := fmt.Sprintf("%T", rig.errorEntries[0].Err); got != "http.returnedFailureDefect" {
				t.Errorf("gin's error entry carries %T, want http.returnedFailureDefect", got)
			}
			if got := requestCtx.calls.Load(); got != 1 {
				t.Errorf("the request context's Err was read %d times, want once", got)
			}
		})
	}
}

// TestAnAssemblyDeliveringOnlyAGraderStillGrades checks that a grader delivered to an assembly with no logger, responder or resolver still reaches the request context and grades a returned failure.
func TestAnAssemblyDeliveringOnlyAGraderStillGrades(t *testing.T) {
	const operationID = "the.module.grader-only"
	grader := newRecordingGrader(func(context.Context, ReturnedFailure) (slog.Level, bool) {
		return slog.LevelWarn, true
	})
	operation := NewOperation[struct{}, struct{}](
		operationID, nethttp.MethodGet, "/items", "", "", nil,
		[]Response{
			{Status: nethttp.StatusNoContent, Description: "No content"},
			ProblemResponse(nethttp.StatusNotFound, "Not Found"),
		},
	)
	buildLogger, _ := newRecordingLogger()
	handler, err := assembleEndpointWithGrader(t, testSettings("public"), nil, buildLogger, nil, grader, func(e Endpoint) {
		e.Route(operation.Method, operation.Path, operation.Handle(func(context.Context, struct{}) (struct{}, error) {
			return struct{}{}, Fault{Status: nethttp.StatusNotFound, Type: "urn:test:missing"}
		}))
	})
	if err != nil {
		t.Fatalf("assembling the endpoint: %v", err)
	}
	recorder := serveOnce(handler, nethttp.MethodGet, "/items")
	if recorder.Code != nethttp.StatusNotFound {
		t.Fatalf("the operation answered %d, want 404", recorder.Code)
	}
	if grader.count() != 1 {
		t.Fatalf("the grader was called %d times, want once", grader.count())
	}
	call := grader.call(t, 0)
	if call.f.Operation != operationID || call.f.Status != nethttp.StatusNotFound || !call.f.Declared {
		t.Errorf("the grader was handed %+v, want the declared 404 of %q", call.f, operationID)
	}
}

type recordContextMarker struct{}

type recordContextHandler struct {
	mu       sync.Mutex
	contexts []context.Context
}

func (h *recordContextHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *recordContextHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Message != returnedFailureBelow500Message {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.contexts = append(h.contexts, ctx)
	return nil
}

func (h *recordContextHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recordContextHandler) WithGroup(string) slog.Handler      { return h }

// TestTheReturnedFailureRecordIsWrittenWithABackgroundContext checks that the record goes through the request's logger with context.Background(), not the request's context: a value bound into the request context does not reach the record's slog handler.
func TestTheReturnedFailureRecordIsWrittenWithABackgroundContext(t *testing.T) {
	const operationID = "the.module.background-record"
	handler := &recordContextHandler{}
	buildLogger, _ := newRecordingLogger()
	grader := newRecordingGrader(func(context.Context, ReturnedFailure) (slog.Level, bool) {
		return slog.LevelWarn, true
	})
	operation := NewOperation[struct{}, struct{}](
		operationID, nethttp.MethodGet, "/items", "", "", nil,
		[]Response{
			{Status: nethttp.StatusNoContent, Description: "No content"},
			ProblemResponse(nethttp.StatusNotFound, "Not Found"),
		},
	)
	assembled, err := assembleEndpointWithGrader(t, testSettings("public"), slog.New(handler), buildLogger, nil, grader, func(e Endpoint) {
		e.Route(operation.Method, operation.Path, operation.Handle(func(context.Context, struct{}) (struct{}, error) {
			return struct{}{}, Fault{Status: nethttp.StatusNotFound, Type: "urn:test:missing"}
		}))
	})
	if err != nil {
		t.Fatalf("assembling the endpoint: %v", err)
	}
	request := httptest.NewRequest(nethttp.MethodGet, "/items", nil)
	request = request.WithContext(context.WithValue(context.Background(), recordContextMarker{}, "from-request"))
	recorder := httptest.NewRecorder()
	assembled.ServeHTTP(recorder, request)
	if recorder.Code != nethttp.StatusNotFound {
		t.Fatalf("the operation answered %d, want 404", recorder.Code)
	}
	handler.mu.Lock()
	contexts := append([]context.Context(nil), handler.contexts...)
	handler.mu.Unlock()
	if len(contexts) != 1 {
		t.Fatalf("the logger's handler received %d failure records, want exactly one", len(contexts))
	}
	if got := contexts[0].Value(recordContextMarker{}); got != nil {
		t.Errorf("the failure record was logged with the request's context: it carries %v, want none", got)
	}
}
