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
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	returnedFailureDebugMessage  = "an operation's handler returned after its request context ended"
	returnedDrainingDebugMessage = "an operation's handler returned after the endpoint began to drain"
	returnedFailureErrorMessage  = "an operation's handler failed with an error its declaration does not answer, and the entry point answered 500"
	returnedFailureWarnMessage   = "an operation's handler failed with a declared server error"
	replyDefectMessage           = "a handler's reply did not match its operation declaration"
)

type notFoundWrappingDrain struct {
	cause error
}

func (e notFoundWrappingDrain) Error() string   { return "the item is missing: " + e.cause.Error() }
func (e notFoundWrappingDrain) Unwrap() error   { return e.cause }
func (e notFoundWrappingDrain) StatusCode() int { return nethttp.StatusNotFound }

type causelessFailure struct{}

func (causelessFailure) Error() string   { return "the carrier named no cause" }
func (causelessFailure) StatusCode() int { return nethttp.StatusServiceUnavailable }
func (causelessFailure) Problem() Problem {
	return Problem{Status: nethttp.StatusServiceUnavailable, Type: "urn:test:causeless"}
}

type returnedFailureRig struct {
	handler      nethttp.Handler
	records      *recordingHandler
	responder    *recordingResponder
	captured     *gin.Context
	errorEntries []*gin.Error
}

func registerOperationFailureRoute(
	e Endpoint,
	form, operationID string,
	responses []Response,
	rig *returnedFailureRig,
	run func(*gin.Context, context.Context) error,
) {
	handle := func(ctx context.Context) error { return run(rig.captured, ctx) }
	switch form {
	case "Operation.Handle":
		operation := NewOperation[struct{}, struct{}](
			operationID, nethttp.MethodGet, "/items", "", "", nil, responses,
		)
		e.Route(operation.Method, operation.Path, operation.Handle(func(ctx context.Context, _ struct{}) (struct{}, error) {
			return struct{}{}, handle(ctx)
		}))
	case "ReplyOperation.Handle":
		operation := NewReplyOperation[struct{}](
			operationID, nethttp.MethodGet, "/items", "", "", nil, responses,
		)
		e.Route(operation.Method, operation.Path, operation.Handle(func(ctx context.Context, _ struct{}, _ *Meta) (Reply, error) {
			return nil, handle(ctx)
		}))
	}
}

func newReturnedFailureRig(
	t *testing.T,
	form, operationID string,
	responses []Response,
	responder *recordingResponder,
	run func(*gin.Context, context.Context) error,
) *returnedFailureRig {
	t.Helper()
	logger, records := newRecordingLogger()
	rig := &returnedFailureRig{records: records}
	var delivered ErrorResponder
	if responder != nil {
		rig.responder = responder
		delivered = responder
	}
	assembled, err := assembleEndpointWith(t, testSettings("public"), logger, logger, delivered, nil, func(e Endpoint) {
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

func (r *returnedFailureRig) serve(t *testing.T, ctx context.Context) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(nethttp.MethodGet, "/items", nil)
	if ctx != nil {
		request = request.WithContext(ctx)
	}
	recorder := httptest.NewRecorder()
	r.handler.ServeHTTP(recorder, request)
	return recorder
}

func requireOnlyFailureRecord(t *testing.T, records *recordingHandler, level slog.Level, message string, want map[string]string) {
	t.Helper()
	for _, other := range []slog.Level{slog.LevelDebug, slog.LevelWarn, slog.LevelError} {
		written := records.at(other)
		if other == level {
			if len(written) != 1 {
				t.Fatalf("wrote %d %s records, want exactly one with the message %q: %v", len(written), other, message, written)
			}
			continue
		}
		if len(written) != 0 {
			t.Errorf("also wrote %d %s records, want none: %v", len(written), other, written)
		}
	}
	attrs, found := records.first(message)
	if !found {
		t.Fatalf("wrote no record with the message %q; the %s records were %v", message, level, records.at(level))
	}
	for key, expected := range want {
		if attrs[key] != expected {
			t.Errorf("the record's %s is %q, want %q", key, attrs[key], expected)
		}
	}
}

func requireNoFailureRecord(t *testing.T, records *recordingHandler) {
	t.Helper()
	for _, level := range []slog.Level{slog.LevelDebug, slog.LevelWarn, slog.LevelError} {
		if written := records.at(level); len(written) != 0 {
			t.Errorf("wrote %d %s records, want none: %v", len(written), level, written)
		}
	}
}

func requireGinErrorEntry(t *testing.T, rig *returnedFailureRig, returned error) {
	t.Helper()
	if rig.captured == nil {
		t.Fatal("the observe layer did not capture the gin context")
	}
	if len(rig.errorEntries) != 1 {
		t.Fatalf("gin's error list carries %d entries, want exactly one", len(rig.errorEntries))
	}
	entry := rig.errorEntries[0]
	if got := fmt.Sprintf("%T", entry.Err); got != "http.returnedFailureDefect" {
		t.Errorf("gin's error entry carries %T, want http.returnedFailureDefect", entry.Err)
	}
	if errors.Is(entry.Err, returned) {
		t.Errorf("errors.Is on gin's error entry and the returned error is true, want false")
	}
	text := entry.Error()
	if forbidden := returned.Error(); forbidden != "" && strings.Contains(text, forbidden) {
		t.Errorf("the gin error entry reads %q, which carries the handler's text", text)
	}
}

func requireNoGinErrorEntry(t *testing.T, rig *returnedFailureRig) {
	t.Helper()
	if rig.captured == nil {
		t.Fatal("the observe layer did not capture the gin context")
	}
	if len(rig.errorEntries) != 0 {
		t.Errorf("gin's error list carries %v, want none", rig.errorEntries)
	}
}

func requireCarrierFaultCause(t *testing.T, cause error, want Fault) {
	t.Helper()
	if got := fmt.Sprintf("%T", cause); got != "http.Fault" {
		t.Errorf("the Cause is %s, want the carrier's own http.Fault", got)
		return
	}
	var got Fault
	if !errors.As(cause, &got) {
		t.Errorf("the Cause %v is not reachable as a Fault", cause)
		return
	}
	if got.Status != want.Status || got.Type != want.Type || got.Title != want.Title ||
		got.Detail != want.Detail || !slices.Equal(got.Headers, want.Headers) {
		t.Errorf("the Cause is %+v, want the carrier's own %+v", got, want)
	}
}

func requireCarrierDrainCause(t *testing.T, cause, returned error) {
	t.Helper()
	if got := fmt.Sprintf("%T", cause); got != "http.drainingError" {
		t.Errorf("the Cause is %s %v, want the carrier's own http.drainingError, not %v", got, cause, returned)
		return
	}
	if !errors.Is(cause, ErrDraining) {
		t.Errorf("the Cause %v is not ErrDraining", cause)
	}
}

// TestReturnedFailureIsRecordedByStatusAndCarriesItsCause checks the tiers, the record attributes, the gin error entry and the Cause rule for a returned failure on both operation forms.
func TestReturnedFailureIsRecordedByStatusAndCarriesItsCause(t *testing.T) {
	const operationID = "the.module.returned-failure"
	base := []Response{{Status: nethttp.StatusNoContent, Description: "No content"}}
	cases := []struct {
		name         string
		responses    []Response
		err          func() error
		wantCode     int
		wantLevel    slog.Level
		wantMessage  string
		wantGinEntry bool
		checkCause   func(t *testing.T, problem Problem, returned error)
	}{
		{
			name:         "a plain error",
			responses:    base,
			err:          func() error { return errors.New("the store is gone: postgres://user:secret@db") },
			wantCode:     nethttp.StatusInternalServerError,
			wantLevel:    slog.LevelError,
			wantMessage:  returnedFailureErrorMessage,
			wantGinEntry: true,
			checkCause: func(t *testing.T, problem Problem, returned error) {
				t.Helper()
				if !errors.Is(problem.Cause, returned) {
					t.Errorf("the responder saw Cause %v, want the error the handler returned %v", problem.Cause, returned)
				}
			},
		},
		{
			name:      "an undeclared fault",
			responses: base,
			err: func() error {
				return Fault{Status: nethttp.StatusConflict, Type: "urn:test:conflict", Detail: "conflict-secret-detail"}
			},
			wantCode:     nethttp.StatusInternalServerError,
			wantLevel:    slog.LevelError,
			wantMessage:  returnedFailureErrorMessage,
			wantGinEntry: true,
			checkCause: func(t *testing.T, problem Problem, returned error) {
				t.Helper()
				var found Fault
				if !errors.As(problem.Cause, &found) {
					t.Fatalf("the Cause %v is not reachable as the returned Fault", problem.Cause)
				}
				if found.Status != nethttp.StatusConflict || found.Type != "urn:test:conflict" || found.Detail != "conflict-secret-detail" {
					t.Errorf("the Cause matched Fault %+v, want the returned fault", found)
				}
			},
		},
		{
			name:      "a declared server fault",
			responses: append(append([]Response(nil), base...), ProblemResponse(nethttp.StatusServiceUnavailable, "Unavailable")),
			err: func() error {
				return Fault{Status: nethttp.StatusServiceUnavailable, Type: "urn:test:unavailable", Detail: "try again later"}
			},
			wantCode:    nethttp.StatusServiceUnavailable,
			wantLevel:   slog.LevelWarn,
			wantMessage: returnedFailureWarnMessage,
			checkCause: func(t *testing.T, problem Problem, _ error) {
				t.Helper()
				var found Fault
				if !errors.As(problem.Cause, &found) {
					t.Fatalf("the Cause %v is not reachable as the fault", problem.Cause)
				}
				if problem.Type != "urn:test:unavailable" || found.Status != nethttp.StatusServiceUnavailable {
					t.Errorf("the responder saw %+v with Cause %+v, want the declared fault", problem, found)
				}
			},
		},
		{
			name:      "a wrapped declared fault",
			responses: append(append([]Response(nil), base...), ProblemResponse(nethttp.StatusServiceUnavailable, "Unavailable")),
			err: func() error {
				fault := Fault{Status: nethttp.StatusServiceUnavailable, Type: "urn:test:unavailable", Detail: "try again later"}
				return fmt.Errorf("the handler failed: %w", fault)
			},
			wantCode:    nethttp.StatusServiceUnavailable,
			wantLevel:   slog.LevelWarn,
			wantMessage: returnedFailureWarnMessage,
			checkCause: func(t *testing.T, problem Problem, returned error) {
				t.Helper()
				var fault Fault
				if !errors.As(returned, &fault) {
					t.Fatalf("the returned error %v does not wrap a Fault", returned)
				}
				requireCarrierFaultCause(t, problem.Cause, fault)
			},
		},
		{
			name:        "a declared drain cause",
			responses:   append(append([]Response(nil), base...), ProblemResponse(nethttp.StatusServiceUnavailable, "Unavailable")),
			err:         func() error { return ErrDraining },
			wantCode:    nethttp.StatusServiceUnavailable,
			wantLevel:   slog.LevelDebug,
			wantMessage: returnedDrainingDebugMessage,
			checkCause: func(t *testing.T, problem Problem, returned error) {
				t.Helper()
				requireCarrierDrainCause(t, problem.Cause, returned)
			},
		},
		{
			name:      "a wrapped declared drain cause",
			responses: append(append([]Response(nil), base...), ProblemResponse(nethttp.StatusServiceUnavailable, "Unavailable")),
			err: func() error {
				return fmt.Errorf("the handler stopped: %w", ErrDraining)
			},
			wantCode:    nethttp.StatusServiceUnavailable,
			wantLevel:   slog.LevelDebug,
			wantMessage: returnedDrainingDebugMessage,
			checkCause: func(t *testing.T, problem Problem, returned error) {
				t.Helper()
				requireCarrierDrainCause(t, problem.Cause, returned)
			},
		},
		{
			name:      "a declared 500 fault",
			responses: append(append([]Response(nil), base...), ProblemResponse(nethttp.StatusInternalServerError, "Internal Server Error")),
			err: func() error {
				return Fault{Status: nethttp.StatusInternalServerError, Type: "urn:test:internal", Detail: "the server broke"}
			},
			wantCode:    nethttp.StatusInternalServerError,
			wantLevel:   slog.LevelWarn,
			wantMessage: returnedFailureWarnMessage,
			checkCause: func(t *testing.T, problem Problem, _ error) {
				t.Helper()
				var found Fault
				if !errors.As(problem.Cause, &found) || found.Status != nethttp.StatusInternalServerError {
					t.Errorf("the responder saw %+v with Cause %v, want the declared 500 fault", problem, problem.Cause)
				}
			},
		},
		{
			name:      "a declared client fault",
			responses: append(append([]Response(nil), base...), ProblemResponse(nethttp.StatusNotFound, "Not Found")),
			err: func() error {
				return Fault{Status: nethttp.StatusNotFound, Type: "urn:test:missing", Detail: "no such item"}
			},
			wantCode: nethttp.StatusNotFound,
			checkCause: func(t *testing.T, problem Problem, _ error) {
				t.Helper()
				var found Fault
				if !errors.As(problem.Cause, &found) || found.Status != nethttp.StatusNotFound {
					t.Errorf("the responder saw %+v with Cause %v, want the declared 404 fault", problem, problem.Cause)
				}
			},
		},
		{
			name:        "a declared carrier whose problem has no cause",
			responses:   append(append([]Response(nil), base...), ProblemResponse(nethttp.StatusServiceUnavailable, "Unavailable")),
			err:         func() error { return causelessFailure{} },
			wantCode:    nethttp.StatusServiceUnavailable,
			wantLevel:   slog.LevelWarn,
			wantMessage: returnedFailureWarnMessage,
			checkCause: func(t *testing.T, problem Problem, returned error) {
				t.Helper()
				if !errors.Is(problem.Cause, returned) {
					t.Errorf("the responder saw Cause %v, want the returned error %v, because the carrier named no cause", problem.Cause, returned)
				}
				if problem.Type != "urn:test:causeless" {
					t.Errorf("the responder saw the type %q, want the carrier's problem type", problem.Type)
				}
			},
		},
	}
	for _, form := range []string{"Operation.Handle", "ReplyOperation.Handle"} {
		t.Run(form, func(t *testing.T) {
			for _, c := range cases {
				t.Run(c.name, func(t *testing.T) {
					returned := c.err()
					rig := newReturnedFailureRig(t, form, operationID, c.responses, &recordingResponder{}, func(*gin.Context, context.Context) error {
						return returned
					})
					recorder := rig.serve(t, nil)
					if recorder.Code != c.wantCode {
						t.Fatalf("the operation answered %d, want %d", recorder.Code, c.wantCode)
					}
					if rig.responder.calls() != 1 {
						t.Fatalf("the responder was asked %d times, want once", rig.responder.calls())
					}
					problem := rig.responder.problem(t, 0)
					if problem.Status != c.wantCode {
						t.Errorf("the responder was handed the status %d, want %d", problem.Status, c.wantCode)
					}
					c.checkCause(t, problem, returned)
					if c.wantMessage == "" {
						requireNoFailureRecord(t, rig.records)
					} else {
						requireOnlyFailureRecord(t, rig.records, c.wantLevel, c.wantMessage, map[string]string{
							"operation": operationID,
							"status":    strconv.Itoa(c.wantCode),
							"error":     returned.Error(),
						})
					}
					if c.wantGinEntry {
						requireGinErrorEntry(t, rig, returned)
					} else {
						requireNoGinErrorEntry(t, rig)
					}
				})
			}
		})
	}
}

// TestReturnedFailureAfterTheRequestContextEndedIsRecordedAtDebug checks that an error returned after the request context ended is logged at Debug with no gin error entry on both operation forms.
func TestReturnedFailureAfterTheRequestContextEndedIsRecordedAtDebug(t *testing.T) {
	const operationID = "the.module.returned-failure"
	responses := []Response{{Status: nethttp.StatusNoContent, Description: "No content"}}
	for _, form := range []string{"Operation.Handle", "ReplyOperation.Handle"} {
		t.Run(form, func(t *testing.T) {
			for _, c := range []struct {
				name string
				ctx  func() context.Context
			}{
				{
					name: "a cancelled context",
					ctx: func() context.Context {
						ctx, cancel := context.WithCancel(context.Background())
						cancel()
						return ctx
					},
				},
				{
					name: "a deadline that passed",
					ctx: func() context.Context {
						ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
						t.Cleanup(cancel)
						return ctx
					},
				},
			} {
				t.Run(c.name, func(t *testing.T) {
					requestCtx := c.ctx()
					rig := newReturnedFailureRig(t, form, operationID, responses, &recordingResponder{}, func(_ *gin.Context, ctx context.Context) error {
						return ctx.Err()
					})
					recorder := rig.serve(t, requestCtx)
					if recorder.Code != nethttp.StatusInternalServerError {
						t.Fatalf("the operation answered %d, want 500", recorder.Code)
					}
					if rig.responder.calls() != 1 {
						t.Fatalf("the responder was asked %d times, want once", rig.responder.calls())
					}
					problem := rig.responder.problem(t, 0)
					if !errors.Is(problem.Cause, requestCtx.Err()) {
						t.Errorf("the responder saw Cause %v, want the request context's error %v", problem.Cause, requestCtx.Err())
					}
					requireOnlyFailureRecord(t, rig.records, slog.LevelDebug, returnedFailureDebugMessage, map[string]string{
						"operation": operationID,
						"status":    strconv.Itoa(nethttp.StatusInternalServerError),
						"error":     requestCtx.Err().Error(),
					})
					requireNoGinErrorEntry(t, rig)
				})
			}
		})
	}
}

// TestReturnedFailureWithoutBothDebugConditionsIsRecordedAtError checks that a live request context with a cancellation error, a live request context with a child deadline, and an ended request context with a plain error all leave one Error record and one gin error entry with no Debug record.
func TestReturnedFailureWithoutBothDebugConditionsIsRecordedAtError(t *testing.T) {
	const operationID = "the.module.returned-failure"
	responses := []Response{{Status: nethttp.StatusNoContent, Description: "No content"}}
	for _, form := range []string{"Operation.Handle", "ReplyOperation.Handle"} {
		t.Run(form, func(t *testing.T) {
			for _, c := range []struct {
				name string
				ctx  func() context.Context
				err  func(context.Context) error
			}{
				{
					name: "a live request context and cancellation",
					ctx:  func() context.Context { return context.Background() },
					err:  func(context.Context) error { return context.Canceled },
				},
				{
					name: "a live request context and a child deadline",
					ctx:  func() context.Context { return context.Background() },
					err: func(ctx context.Context) error {
						child, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
						defer cancel()
						return child.Err()
					},
				},
				{
					name: "an ended request context and a plain error",
					ctx: func() context.Context {
						ctx, cancel := context.WithCancel(context.Background())
						cancel()
						return ctx
					},
					err: func(context.Context) error { return errors.New("the store is gone") },
				},
			} {
				t.Run(c.name, func(t *testing.T) {
					requestCtx := c.ctx()
					var returned error
					rig := newReturnedFailureRig(t, form, operationID, responses, &recordingResponder{}, func(_ *gin.Context, ctx context.Context) error {
						returned = c.err(ctx)
						return returned
					})
					recorder := rig.serve(t, requestCtx)
					if recorder.Code != nethttp.StatusInternalServerError {
						t.Fatalf("the operation answered %d, want 500", recorder.Code)
					}
					if rig.responder.calls() != 1 {
						t.Fatalf("the responder was asked %d times, want once", rig.responder.calls())
					}
					problem := rig.responder.problem(t, 0)
					if !errors.Is(problem.Cause, returned) {
						t.Errorf("the responder saw Cause %v, want the returned error %v", problem.Cause, returned)
					}
					requireOnlyFailureRecord(t, rig.records, slog.LevelError, returnedFailureErrorMessage, map[string]string{
						"operation": operationID,
						"status":    strconv.Itoa(nethttp.StatusInternalServerError),
						"error":     returned.Error(),
					})
					requireGinErrorEntry(t, rig, returned)
				})
			}
		})
	}
}

// TestReturnedFailureWrappingErrDrainingAtNotFoundWritesNoRecord checks that an error which wraps ErrDraining but is itself a declared 404 writes no Debug record, on both operation forms.
func TestReturnedFailureWrappingErrDrainingAtNotFoundWritesNoRecord(t *testing.T) {
	const operationID = "the.module.returned-failure"
	responses := []Response{
		{Status: nethttp.StatusNoContent, Description: "No content"},
		ProblemResponse(nethttp.StatusNotFound, "Not Found"),
	}
	returned := notFoundWrappingDrain{cause: ErrDraining}
	for _, form := range []string{"Operation.Handle", "ReplyOperation.Handle"} {
		t.Run(form, func(t *testing.T) {
			rig := newReturnedFailureRig(t, form, operationID, responses, &recordingResponder{}, func(*gin.Context, context.Context) error {
				return returned
			})
			recorder := rig.serve(t, nil)
			if recorder.Code != nethttp.StatusNotFound {
				t.Fatalf("the operation answered %d, want 404", recorder.Code)
			}
			if rig.responder.calls() != 1 {
				t.Fatalf("the responder was asked %d times, want once", rig.responder.calls())
			}
			problem := rig.responder.problem(t, 0)
			if !errors.Is(problem.Cause, returned) {
				t.Errorf("the responder saw Cause %v, want the returned error %v", problem.Cause, returned)
			}
			requireNoFailureRecord(t, rig.records)
			requireNoGinErrorEntry(t, rig)
		})
	}
}

// TestReturnedFailureJoiningDrainingWithDeclaredServerFaultLogsWarn checks that errors.Join of a declared 500 Fault and ErrDraining is recorded at Warn rather than Debug, on both operation forms.
func TestReturnedFailureJoiningDrainingWithDeclaredServerFaultLogsWarn(t *testing.T) {
	const operationID = "the.module.returned-failure"
	responses := []Response{
		{Status: nethttp.StatusNoContent, Description: "No content"},
		ProblemResponse(nethttp.StatusInternalServerError, "Internal Server Error"),
	}
	fault := Fault{Status: nethttp.StatusInternalServerError, Type: "urn:test:internal", Detail: "the server broke"}
	returned := errors.Join(fault, ErrDraining)
	for _, form := range []string{"Operation.Handle", "ReplyOperation.Handle"} {
		t.Run(form, func(t *testing.T) {
			rig := newReturnedFailureRig(t, form, operationID, responses, &recordingResponder{}, func(*gin.Context, context.Context) error {
				return returned
			})
			recorder := rig.serve(t, nil)
			if recorder.Code != nethttp.StatusInternalServerError {
				t.Fatalf("the operation answered %d, want 500", recorder.Code)
			}
			if rig.responder.calls() != 1 {
				t.Fatalf("the responder was asked %d times, want once", rig.responder.calls())
			}
			problem := rig.responder.problem(t, 0)
			requireCarrierFaultCause(t, problem.Cause, fault)
			requireOnlyFailureRecord(t, rig.records, slog.LevelWarn, returnedFailureWarnMessage, map[string]string{
				"operation": operationID,
				"status":    strconv.Itoa(nethttp.StatusInternalServerError),
				"error":     returned.Error(),
			})
			requireNoGinErrorEntry(t, rig)
		})
	}
}

// TestReturnedFailureIsRecordedAfterTheResponseStarted checks that a handler which wrote the response and then returned an error still leaves its record on both operation forms.
func TestReturnedFailureIsRecordedAfterTheResponseStarted(t *testing.T) {
	const operationID = "the.module.returned-failure"
	responses := []Response{{Status: nethttp.StatusNoContent, Description: "No content"}}
	for _, form := range []string{"Operation.Handle", "ReplyOperation.Handle"} {
		t.Run(form, func(t *testing.T) {
			returned := errors.New("the write failed after the response began")
			var wrote bool
			rig := newReturnedFailureRig(t, form, operationID, responses, &recordingResponder{}, func(c *gin.Context, _ context.Context) error {
				wrote = true
				c.String(nethttp.StatusOK, "already written")
				return returned
			})
			recorder := rig.serve(t, nil)
			if !wrote {
				t.Fatal("the handler did not write the response before returning the error")
			}
			if recorder.Code != nethttp.StatusOK || recorder.Body.String() != "already written" {
				t.Fatalf("the client received %d %q, want the response the handler wrote", recorder.Code, recorder.Body.String())
			}
			if rig.responder.calls() != 0 {
				t.Errorf("the responder was asked %d times after the response had started, want none", rig.responder.calls())
			}
			requireOnlyFailureRecord(t, rig.records, slog.LevelError, returnedFailureErrorMessage, map[string]string{
				"operation": operationID,
				"status":    strconv.Itoa(nethttp.StatusInternalServerError),
				"error":     returned.Error(),
			})
			requireGinErrorEntry(t, rig, returned)
		})
	}
}

// TestAnUndeclaredFaultHeaderLeavesOnlyTheReplyDefectRecord checks that the undeclared-header reply defect writes its own single Error record and no returned-failure record, on both operation forms.
func TestAnUndeclaredFaultHeaderLeavesOnlyTheReplyDefectRecord(t *testing.T) {
	const operationID = "the.module.returned-failure"
	responses := []Response{
		{Status: nethttp.StatusNoContent, Description: "No content"},
		{Status: nethttp.StatusTooManyRequests, Description: "Too many requests"},
	}
	for _, form := range []string{"Operation.Handle", "ReplyOperation.Handle"} {
		t.Run(form, func(t *testing.T) {
			returned := Fault{
				Status:  nethttp.StatusTooManyRequests,
				Type:    "urn:test:throttled",
				Detail:  "slow down",
				Headers: []HeaderValue{{Name: "X-Undeclared", Value: "x"}},
			}
			rig := newReturnedFailureRig(t, form, operationID, responses, &recordingResponder{}, func(*gin.Context, context.Context) error {
				return returned
			})
			recorder := rig.serve(t, nil)
			if recorder.Code != nethttp.StatusInternalServerError {
				t.Fatalf("an undeclared fault header answered %d, want 500", recorder.Code)
			}
			if got := recorder.Header().Get("X-Undeclared"); got != "" {
				t.Errorf("the undeclared header was written with %q", got)
			}
			requireOnlyFailureRecord(t, rig.records, slog.LevelError, replyDefectMessage, map[string]string{
				"operation": operationID,
			})
			attrs, _ := rig.records.first(replyDefectMessage)
			if !strings.Contains(attrs["reason"], "X-Undeclared") {
				t.Errorf("the reply-defect record's reason is %q, want it to name the undeclared header", attrs["reason"])
			}
			if _, hasError := attrs["error"]; hasError {
				t.Errorf("the reply-defect record carries the returned-failure attrs: %v", attrs)
			}
			requireNoGinErrorEntry(t, rig)
		})
	}
}
