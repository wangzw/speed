package http

import (
	"context"
	"errors"
	nethttp "net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

type operationReading struct {
	id string
	ok bool
}

func readOperation(ctx context.Context) operationReading {
	id, ok := OperationOf(ctx)
	return operationReading{id: id, ok: ok}
}

type operationWatch struct {
	before     operationReading
	after      operationReading
	beforeRuns int
	afterRuns  int
}

func observingOperation(watch *operationWatch) Middleware {
	return Middleware{
		Name:  "operation-observer",
		Stage: StageObserve,
		Handler: func(c *gin.Context) {
			watch.beforeRuns++
			watch.before = readOperation(c.Request.Context())
			c.Next()
			watch.afterRuns++
			watch.after = readOperation(c.Request.Context())
		},
	}
}

type restoredContextMarker struct{}

func restoringRequestContext() Middleware {
	return Middleware{
		Name:  "request-context-restorer",
		Stage: StageObserve,
		Order: 100,
		Handler: func(c *gin.Context) {
			saved := c.Request.Context()
			defer func() {
				c.Request = c.Request.WithContext(saved)
			}()
			derived := context.WithValue(saved, restoredContextMarker{}, true)
			c.Request = c.Request.WithContext(derived)
			c.Next()
		},
	}
}

func requireObservationRuns(t *testing.T, watch operationWatch, want int) {
	t.Helper()
	if watch.beforeRuns != want || watch.afterRuns != want {
		t.Fatalf("the observe layer ran before c.Next %d times and after c.Next %d times, want %d each",
			watch.beforeRuns, watch.afterRuns, want)
	}
}

func operationReportingRoute(seen *operationReading) gin.HandlerFunc {
	return func(c *gin.Context) {
		*seen = readOperation(c.Request.Context())
		c.Status(nethttp.StatusNoContent)
	}
}

// TestOperationIDIsWrittenForSimpleOperation checks that a simple operation's handler and
// an observe layer after c.Next read its declared ID from OperationOf.
func TestOperationIDIsWrittenForSimpleOperation(t *testing.T) {
	const operationID = "the.module.read"
	operation := NewOperation[struct{}, struct{}](
		operationID, nethttp.MethodGet, "/items", "", "", nil,
		[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
	)
	var handlerSeen operationReading
	var watch operationWatch
	logger, _ := newRecordingLogger()
	assembled := mustAssemble(t, testSettings("public"), nil, logger, func(e Endpoint) {
		e.Use(observingOperation(&watch))
		e.Route(operation.Method, operation.Path, operation.Handle(func(ctx context.Context, _ struct{}) (struct{}, error) {
			handlerSeen = readOperation(ctx)
			return struct{}{}, nil
		}))
	})

	recorder := serveOnce(assembled, nethttp.MethodGet, "/items")
	if recorder.Code != nethttp.StatusNoContent {
		t.Fatalf("the operation answered %d, want 204", recorder.Code)
	}
	requireObservationRuns(t, watch, 1)
	want := operationReading{id: operationID, ok: true}
	if handlerSeen != want {
		t.Errorf("the handler's context carries %+v, want %+v", handlerSeen, want)
	}
	if watch.before != (operationReading{}) {
		t.Errorf("the observe layer before c.Next saw %+v, want the ID absent", watch.before)
	}
	if watch.after != want {
		t.Errorf("the observe layer after c.Next saw %+v, want %+v", watch.after, want)
	}
}

// TestOperationIDIsWrittenForReplyOperation checks that a reply operation's handler and an
// observe layer after c.Next read its declared ID from OperationOf.
func TestOperationIDIsWrittenForReplyOperation(t *testing.T) {
	const operationID = "the.module.reply"
	operation := NewReplyOperation[struct{}](
		operationID, nethttp.MethodGet, "/reply", "", "", nil,
		[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
	)
	var handlerSeen operationReading
	var watch operationWatch
	logger, _ := newRecordingLogger()
	assembled := mustAssemble(t, testSettings("public"), nil, logger, func(e Endpoint) {
		e.Use(observingOperation(&watch))
		e.Route(operation.Method, operation.Path, operation.Handle(func(ctx context.Context, _ struct{}, _ *Meta) (Reply, error) {
			handlerSeen = readOperation(ctx)
			return EmptyReply(nethttp.StatusNoContent), nil
		}))
	})

	recorder := serveOnce(assembled, nethttp.MethodGet, "/reply")
	if recorder.Code != nethttp.StatusNoContent {
		t.Fatalf("the reply operation answered %d, want 204", recorder.Code)
	}
	requireObservationRuns(t, watch, 1)
	want := operationReading{id: operationID, ok: true}
	if handlerSeen != want {
		t.Errorf("the handler's context carries %+v, want %+v", handlerSeen, want)
	}
	if watch.before != (operationReading{}) {
		t.Errorf("the observe layer before c.Next saw %+v, want the ID absent", watch.before)
	}
	if watch.after != want {
		t.Errorf("the observe layer after c.Next saw %+v, want %+v", watch.after, want)
	}
}

type operationLimitInput struct {
	Limit int `query:"limit"`
}

// TestOperationIDSurvivesSimpleBindingRefusal checks that a simple operation's binding
// refusal still leaves its declared ID readable by an observe layer after c.Next.
func TestOperationIDSurvivesSimpleBindingRefusal(t *testing.T) {
	const operationID = "the.module.refused"
	operation := NewOperation[operationLimitInput, struct{}](
		operationID, nethttp.MethodGet, "/refused", "", "", nil,
		[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
	)
	ran := false
	var watch operationWatch
	logger, _ := newRecordingLogger()
	assembled := mustAssemble(t, testSettings("public"), nil, logger, func(e Endpoint) {
		e.Use(observingOperation(&watch))
		e.Route(operation.Method, operation.Path, operation.Handle(func(context.Context, operationLimitInput) (struct{}, error) {
			ran = true
			return struct{}{}, nil
		}))
	})

	recorder := serveOnce(assembled, nethttp.MethodGet, "/refused?limit=many")
	if recorder.Code != nethttp.StatusBadRequest {
		t.Fatalf("the binding refusal answered %d, want 400", recorder.Code)
	}
	if ran {
		t.Error("the handler body ran despite the binding refusal")
	}
	requireObservationRuns(t, watch, 1)
	want := operationReading{id: operationID, ok: true}
	if watch.before != (operationReading{}) {
		t.Errorf("the observe layer before c.Next saw %+v, want the ID absent", watch.before)
	}
	if watch.after != want {
		t.Errorf("the observe layer after c.Next saw %+v, want %+v", watch.after, want)
	}
}

type operationReplyInput struct {
	Mode string `json:"mode"`
}

// TestOperationIDSurvivesReplyBindingRefusal checks that a reply operation's binding refusal
// still leaves its declared ID readable by an observe layer after c.Next.
func TestOperationIDSurvivesReplyBindingRefusal(t *testing.T) {
	const operationID = "the.module.reply.refused"
	operation := NewReplyOperation[operationReplyInput](
		operationID, nethttp.MethodPost, "/reply-refused", "", "",
		requestBody("application/json"),
		[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
	)
	ran := false
	var watch operationWatch
	logger, _ := newRecordingLogger()
	assembled := mustAssemble(t, testSettings("public"), nil, logger, func(e Endpoint) {
		e.Use(observingOperation(&watch))
		e.Route(operation.Method, operation.Path, operation.Handle(func(context.Context, operationReplyInput, *Meta) (Reply, error) {
			ran = true
			return EmptyReply(nethttp.StatusNoContent), nil
		}))
	})

	request := httptest.NewRequest(nethttp.MethodPost, "/reply-refused", strings.NewReader(`{"mode":"fast"}`))
	request.Header.Set("Content-Type", "text/plain")
	recorder := httptest.NewRecorder()
	assembled.ServeHTTP(recorder, request)
	if recorder.Code != nethttp.StatusUnsupportedMediaType {
		t.Fatalf("the binding refusal answered %d, want 415", recorder.Code)
	}
	if ran {
		t.Error("the handler body ran despite the binding refusal")
	}
	requireObservationRuns(t, watch, 1)
	want := operationReading{id: operationID, ok: true}
	if watch.before != (operationReading{}) {
		t.Errorf("the observe layer before c.Next saw %+v, want the ID absent", watch.before)
	}
	if watch.after != want {
		t.Errorf("the observe layer after c.Next saw %+v, want %+v", watch.after, want)
	}
}

// TestOperationIDIsAbsentForPlainRoute checks that a route registered with a plain
// Endpoint.Route sees no operation ID in its handler or in an observe layer after c.Next.
func TestOperationIDIsAbsentForPlainRoute(t *testing.T) {
	var handlerSeen operationReading
	var watch operationWatch
	logger, _ := newRecordingLogger()
	assembled := mustAssemble(t, testSettings("public"), nil, logger, func(e Endpoint) {
		e.Use(observingOperation(&watch))
		e.Route(nethttp.MethodGet, "/plain", operationReportingRoute(&handlerSeen))
	})

	recorder := serveOnce(assembled, nethttp.MethodGet, "/plain")
	if recorder.Code != nethttp.StatusNoContent {
		t.Fatalf("the plain route answered %d, want 204", recorder.Code)
	}
	requireObservationRuns(t, watch, 1)
	if handlerSeen != (operationReading{}) {
		t.Errorf("the plain route's handler saw %+v, want the ID absent", handlerSeen)
	}
	if watch.before != (operationReading{}) {
		t.Errorf("the observe layer before c.Next saw %+v, want the ID absent", watch.before)
	}
	if watch.after != (operationReading{}) {
		t.Errorf("the observe layer after c.Next saw %+v, want the ID absent", watch.after)
	}
}

// TestOperationIDIsAbsentForUnmatchedRequest checks that a request matching no route reads
// no operation ID in the observe layer after c.Next.
func TestOperationIDIsAbsentForUnmatchedRequest(t *testing.T) {
	var watch operationWatch
	logger, _ := newRecordingLogger()
	assembled := mustAssemble(t, testSettings("public"), nil, logger, func(e Endpoint) {
		e.Use(observingOperation(&watch))
		e.Route(nethttp.MethodGet, "/things", filler)
	})

	recorder := serveOnce(assembled, nethttp.MethodGet, "/nothing")
	if recorder.Code != nethttp.StatusNotFound {
		t.Fatalf("the unmatched request answered %d, want 404", recorder.Code)
	}
	requireObservationRuns(t, watch, 1)
	if watch.before != (operationReading{}) {
		t.Errorf("the observe layer before c.Next saw %+v, want the ID absent", watch.before)
	}
	if watch.after != (operationReading{}) {
		t.Errorf("the observe layer after c.Next saw %+v, want the ID absent", watch.after)
	}
}

// TestOperationOfOutsideARequest checks that OperationOf reports no ID on a context unrelated
// to a request.
func TestOperationOfOutsideARequest(t *testing.T) {
	id, ok := OperationOf(context.Background())
	if ok || id != "" {
		t.Errorf("OperationOf on a plain context returned %q, %t; want empty and false", id, ok)
	}
}

func operationDispatchRig(t *testing.T, register func(Endpoint)) *router {
	t.Helper()
	return operationDispatchRigFor(t, testSettings("public"), register)
}

func operationDispatchRigFor(t *testing.T, settings endpointSettings, register func(Endpoint)) *router {
	t.Helper()
	logger, _ := newRecordingLogger()
	r := newRouter(
		[]listenerSettings{testListener("backend")},
		[]endpointSettings{settings},
	)
	r.open()
	register(endpointOf(t, r, settings.name))
	r.seal()

	ep := r.endpoints[settings.name]
	handler, err := ep.assemble(nil, logger, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("assembling endpoint %q: %v", settings.name, err)
	}
	ep.handler = handler
	dispatcherHandler, err := buildDispatch("backend", []*endpoint{ep}, nil)
	if err != nil {
		t.Fatalf("building the dispatch handler: %v", err)
	}

	l := r.listeners["backend"]
	l.accepting = true
	l.draining = make(chan struct{})
	l.handler = dispatcherHandler
	return r
}

// TestDispatchClearsTheInheritedOperationID checks that a request dispatched from an
// operation context reports no source ID on a plain route and its own ID on an operation route.
func TestDispatchClearsTheInheritedOperationID(t *testing.T) {
	const sourceID = "the.module.source"
	const targetID = "the.module.target"
	var sourceCtx context.Context
	var sourceSeen, plainSeen, targetSeen operationReading
	var observedAfter []operationReading
	rig := operationDispatchRig(t, func(e Endpoint) {
		e.Use(Middleware{Name: "operation-observer", Stage: StageObserve, Handler: func(c *gin.Context) {
			c.Next()
			observedAfter = append(observedAfter, readOperation(c.Request.Context()))
		}})
		source := NewOperation[struct{}, struct{}](
			sourceID, nethttp.MethodGet, "/source", "", "", nil,
			[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
		)
		e.Route(source.Method, source.Path, source.Handle(func(ctx context.Context, _ struct{}) (struct{}, error) {
			sourceCtx = ctx
			sourceSeen = readOperation(ctx)
			return struct{}{}, nil
		}))
		e.Route(nethttp.MethodGet, "/plain", operationReportingRoute(&plainSeen))
		target := NewOperation[struct{}, struct{}](
			targetID, nethttp.MethodGet, "/target", "", "", nil,
			[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
		)
		e.Route(target.Method, target.Path, target.Handle(func(ctx context.Context, _ struct{}) (struct{}, error) {
			targetSeen = readOperation(ctx)
			return struct{}{}, nil
		}))
	})
	dispatch := func(from, requestCtx context.Context, path string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(nethttp.MethodGet, path, nil)
		if requestCtx != nil {
			request = request.WithContext(requestCtx)
		}
		recorder := httptest.NewRecorder()
		if err := rig.Dispatch(from, "public", recorder, request); err != nil {
			t.Fatalf("Dispatch to %q: %v", path, err)
		}
		return recorder
	}

	if recorder := dispatch(context.Background(), nil, "/source"); recorder.Code != nethttp.StatusNoContent {
		t.Fatalf("the source operation answered %d, want 204", recorder.Code)
	}
	wantSource := operationReading{id: sourceID, ok: true}
	if sourceSeen != wantSource {
		t.Errorf("the source operation's handler saw %+v, want %+v", sourceSeen, wantSource)
	}
	if id, ok := OperationOf(sourceCtx); !ok || id != sourceID {
		t.Errorf("the source context carries %q, %t; want %q and true", id, ok, sourceID)
	}

	if recorder := dispatch(sourceCtx, sourceCtx, "/plain"); recorder.Code != nethttp.StatusNoContent {
		t.Fatalf("the derived plain route answered %d, want 204", recorder.Code)
	}
	if plainSeen != (operationReading{}) {
		t.Errorf("the derived plain route saw %+v, want the inherited ID absent", plainSeen)
	}

	if recorder := dispatch(sourceCtx, sourceCtx, "/target"); recorder.Code != nethttp.StatusNoContent {
		t.Fatalf("the derived operation route answered %d, want 204", recorder.Code)
	}
	wantTarget := operationReading{id: targetID, ok: true}
	if targetSeen != wantTarget {
		t.Errorf("the derived operation route saw %+v, want its own %+v", targetSeen, wantTarget)
	}

	wantObserved := []operationReading{wantSource, {}, wantTarget}
	if len(observedAfter) != len(wantObserved) {
		t.Fatalf("the observe layer recorded %d outcomes, want %d: %+v", len(observedAfter), len(wantObserved), observedAfter)
	}
	for i, want := range wantObserved {
		if observedAfter[i] != want {
			t.Errorf("request %d read %+v after c.Next, want %+v", i, observedAfter[i], want)
		}
	}
}

// TestOperationIDIsVisibleOutsideARestoredRequestContext checks that an observation layer
// outside a middleware that restores c.Request to its saved context still reads the operation
// ID after c.Next for both bound handler forms.
func TestOperationIDIsVisibleOutsideARestoredRequestContext(t *testing.T) {
	for _, tc := range []struct {
		name        string
		operationID string
		path        string
		register    func(Endpoint, *operationReading)
	}{
		{
			name:        "Operation.Handle",
			operationID: "the.module.restored",
			path:        "/restored",
			register: func(e Endpoint, seen *operationReading) {
				operation := NewOperation[struct{}, struct{}](
					"the.module.restored", nethttp.MethodGet, "/restored", "", "", nil,
					[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
				)
				e.Route(operation.Method, operation.Path, operation.Handle(func(ctx context.Context, _ struct{}) (struct{}, error) {
					*seen = readOperation(ctx)
					return struct{}{}, nil
				}))
			},
		},
		{
			name:        "ReplyOperation.Handle",
			operationID: "the.module.restored.reply",
			path:        "/restored-reply",
			register: func(e Endpoint, seen *operationReading) {
				operation := NewReplyOperation[struct{}](
					"the.module.restored.reply", nethttp.MethodGet, "/restored-reply", "", "", nil,
					[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
				)
				e.Route(operation.Method, operation.Path, operation.Handle(func(ctx context.Context, _ struct{}, _ *Meta) (Reply, error) {
					*seen = readOperation(ctx)
					return EmptyReply(nethttp.StatusNoContent), nil
				}))
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var handlerSeen operationReading
			var watch operationWatch
			logger, _ := newRecordingLogger()
			assembled := mustAssemble(t, testSettings("public"), nil, logger, func(e Endpoint) {
				e.Use(observingOperation(&watch))
				e.Use(restoringRequestContext())
				tc.register(e, &handlerSeen)
			})

			recorder := serveOnce(assembled, nethttp.MethodGet, tc.path)
			if recorder.Code != nethttp.StatusNoContent {
				t.Fatalf("the operation answered %d, want 204", recorder.Code)
			}
			requireObservationRuns(t, watch, 1)
			want := operationReading{id: tc.operationID, ok: true}
			if handlerSeen != want {
				t.Errorf("the handler's context carries %+v, want %+v", handlerSeen, want)
			}
			if watch.before != (operationReading{}) {
				t.Errorf("the observe layer before c.Next saw %+v, want the ID absent", watch.before)
			}
			if watch.after != want {
				t.Errorf("the observe layer after c.Next saw %+v, want %+v", watch.after, want)
			}
		})
	}
}

// TestOperationIDIsPresentForAnEmptyDeclaredID checks that an operation route with an empty
// declared ID reports the ID as present to its handler and to an observation layer after c.Next.
func TestOperationIDIsPresentForAnEmptyDeclaredID(t *testing.T) {
	operation := NewOperation[struct{}, struct{}](
		"", nethttp.MethodGet, "/empty", "", "", nil,
		[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
	)
	var handlerSeen operationReading
	var watch operationWatch
	logger, _ := newRecordingLogger()
	assembled := mustAssemble(t, testSettings("public"), nil, logger, func(e Endpoint) {
		e.Use(observingOperation(&watch))
		e.Use(restoringRequestContext())
		e.Route(operation.Method, operation.Path, operation.Handle(func(ctx context.Context, _ struct{}) (struct{}, error) {
			handlerSeen = readOperation(ctx)
			return struct{}{}, nil
		}))
	})

	recorder := serveOnce(assembled, nethttp.MethodGet, "/empty")
	if recorder.Code != nethttp.StatusNoContent {
		t.Fatalf("the operation answered %d, want 204", recorder.Code)
	}
	requireObservationRuns(t, watch, 1)
	want := operationReading{id: "", ok: true}
	if handlerSeen != want {
		t.Errorf("the handler's context carries %+v, want %+v", handlerSeen, want)
	}
	if watch.before != (operationReading{}) {
		t.Errorf("the observe layer before c.Next saw %+v, want the ID absent", watch.before)
	}
	if watch.after != want {
		t.Errorf("the observe layer after c.Next saw %+v, want %+v", watch.after, want)
	}
}

type outcomeReading struct {
	outcome Outcome
	ok      bool
}

func readOutcome(ctx context.Context) outcomeReading {
	outcome, ok := OutcomeOf(ctx)
	return outcomeReading{outcome: outcome, ok: ok}
}

func isZeroProblem(p Problem) bool {
	return p.Type == "" && p.Title == "" && p.Status == 0 &&
		p.Detail == "" && p.Instance == "" && len(p.Extensions) == 0 && p.Cause == nil
}

func isZeroOutcome(o Outcome) bool {
	return !o.Failed && !o.Panicked && isZeroProblem(o.Problem)
}

func sameOutcome(got, want Outcome) bool {
	return got.Failed == want.Failed && got.Panicked == want.Panicked &&
		got.Problem.Type == want.Problem.Type &&
		got.Problem.Title == want.Problem.Title &&
		got.Problem.Status == want.Problem.Status &&
		got.Problem.Detail == want.Problem.Detail &&
		got.Problem.Instance == want.Problem.Instance &&
		reflect.DeepEqual(got.Problem.Extensions, want.Problem.Extensions) &&
		errors.Is(got.Problem.Cause, want.Problem.Cause) &&
		errors.Is(want.Problem.Cause, got.Problem.Cause)
}

type outcomeWatch struct {
	before     outcomeReading
	after      outcomeReading
	beforeRuns int
	afterRuns  int
}

func observingOutcome(watch *outcomeWatch) Middleware {
	return Middleware{
		Name:  "outcome-observer",
		Stage: StageObserve,
		Handler: func(c *gin.Context) {
			watch.beforeRuns++
			watch.before = readOutcome(c.Request.Context())
			c.Next()
			watch.afterRuns++
			watch.after = readOutcome(c.Request.Context())
		},
	}
}

func requireOutcomeObservationRuns(t *testing.T, watch outcomeWatch, want int) {
	t.Helper()
	if watch.beforeRuns != want || watch.afterRuns != want {
		t.Fatalf("the observe layer ran before c.Next %d times and after c.Next %d times, want %d each",
			watch.beforeRuns, watch.afterRuns, want)
	}
}

// TestOutcomeOfIsZeroForASuccessfulOperationRoute checks that an observe layer reads
// ok and a zero Outcome before and after c.Next for a request whose operation succeeds.
func TestOutcomeOfIsZeroForASuccessfulOperationRoute(t *testing.T) {
	operation := NewOperation[struct{}, struct{}](
		"the.module.outcome", nethttp.MethodGet, "/outcome", "", "", nil,
		[]Response{{Status: nethttp.StatusOK, Description: "OK"}},
	)
	var watch outcomeWatch
	logger, _ := newRecordingLogger()
	assembled := mustAssemble(t, testSettings("public"), nil, logger, func(e Endpoint) {
		e.Use(observingOutcome(&watch))
		e.Route(operation.Method, operation.Path, operation.Handle(func(context.Context, struct{}) (struct{}, error) {
			return struct{}{}, nil
		}))
	})

	recorder := serveOnce(assembled, nethttp.MethodGet, "/outcome")
	if recorder.Code != nethttp.StatusOK {
		t.Fatalf("the operation answered %d, want 200", recorder.Code)
	}
	requireOutcomeObservationRuns(t, watch, 1)
	for _, c := range []struct {
		name    string
		reading outcomeReading
	}{
		{"before c.Next", watch.before},
		{"after c.Next", watch.after},
	} {
		if !c.reading.ok || !isZeroOutcome(c.reading.outcome) {
			t.Errorf("the observe layer %s read %+v with ok %t, want ok true and the zero outcome",
				c.name, c.reading.outcome, c.reading.ok)
		}
	}
}

// TestOutcomeOfADeclaredFault checks that an operation handler returning a declared
// Fault records Failed and the Problem with that Fault's type and status.
func TestOutcomeOfADeclaredFault(t *testing.T) {
	const faultType = "urn:speed:test:conflict"
	operation := NewOperation[struct{}, struct{}](
		"the.module.fault", nethttp.MethodGet, "/fault", "", "", nil,
		Failures([]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
			ProblemResponse(nethttp.StatusConflict, "Conflict")),
	)
	var watch outcomeWatch
	logger, _ := newRecordingLogger()
	assembled := mustAssemble(t, testSettings("public"), nil, logger, func(e Endpoint) {
		e.Use(observingOutcome(&watch))
		e.Route(operation.Method, operation.Path, operation.Handle(func(context.Context, struct{}) (struct{}, error) {
			return struct{}{}, Fault{Status: nethttp.StatusConflict, Type: faultType, Detail: "already there"}
		}))
	})

	recorder := serveOnce(assembled, nethttp.MethodGet, "/fault")
	if recorder.Code != nethttp.StatusConflict {
		t.Fatalf("the operation answered %d, want 409", recorder.Code)
	}
	requireOutcomeObservationRuns(t, watch, 1)
	if !watch.after.ok {
		t.Fatalf("OutcomeOf after c.Next reported ok false, want true")
	}
	got := watch.after.outcome
	if !got.Failed || got.Panicked {
		t.Errorf("the observer read Failed %t and Panicked %t, want true and false", got.Failed, got.Panicked)
	}
	if got.Problem.Status != nethttp.StatusConflict || got.Problem.Type != faultType {
		t.Errorf("the outcome's problem is status %d type %q, want 409 and %q",
			got.Problem.Status, got.Problem.Type, faultType)
	}
}

// TestOutcomeOfAFailWithNoType checks that a plain route calling Fail records the
// Problem and sets Failed even when the Problem has no type.
func TestOutcomeOfAFailWithNoType(t *testing.T) {
	var watch outcomeWatch
	logger, _ := newRecordingLogger()
	assembled := mustAssemble(t, testSettings("public"), nil, logger, func(e Endpoint) {
		e.Use(observingOutcome(&watch))
		e.Route(nethttp.MethodGet, "/plain", func(c *gin.Context) {
			Fail(c, Problem{Status: nethttp.StatusServiceUnavailable})
		})
	})

	recorder := serveOnce(assembled, nethttp.MethodGet, "/plain")
	if recorder.Code != nethttp.StatusServiceUnavailable {
		t.Fatalf("the plain route answered %d, want 503", recorder.Code)
	}
	requireOutcomeObservationRuns(t, watch, 1)
	if !watch.after.ok {
		t.Fatalf("OutcomeOf after c.Next reported ok false, want true")
	}
	got := watch.after.outcome
	if !got.Failed || got.Panicked {
		t.Errorf("the observer read Failed %t and Panicked %t, want true and false", got.Failed, got.Panicked)
	}
	if got.Problem.Status != nethttp.StatusServiceUnavailable || got.Problem.Type != "" {
		t.Errorf("the outcome's problem is status %d type %q, want 503 and an empty type",
			got.Problem.Status, got.Problem.Type)
	}
}

// TestOutcomeOfIgnoresAFailAfterTheResponseStarted checks that a Fail that writes
// nothing because the response has started records nothing.
func TestOutcomeOfIgnoresAFailAfterTheResponseStarted(t *testing.T) {
	var watch outcomeWatch
	logger, _ := newRecordingLogger()
	assembled := mustAssemble(t, testSettings("public"), nil, logger, func(e Endpoint) {
		e.Use(observingOutcome(&watch))
		e.Route(nethttp.MethodGet, "/started", func(c *gin.Context) {
			c.String(nethttp.StatusTeapot, "partial")
			Fail(c, Problem{Status: nethttp.StatusInternalServerError, Type: "urn:speed:test:too-late"})
		})
	})

	recorder := serveOnce(assembled, nethttp.MethodGet, "/started")
	if recorder.Code != nethttp.StatusTeapot {
		t.Fatalf("the route answered %d, want the 418 the handler had written", recorder.Code)
	}
	requireOutcomeObservationRuns(t, watch, 1)
	if !watch.after.ok || !isZeroOutcome(watch.after.outcome) {
		t.Errorf("the observer after c.Next read %+v with ok %t, want ok true and the zero outcome: "+
			"Fail wrote nothing once the response had started", watch.after.outcome, watch.after.ok)
	}
}

// TestOutcomeOfOutsideARequest checks that OutcomeOf reports ok false and the zero
// Outcome on a context unrelated to a request.
func TestOutcomeOfOutsideARequest(t *testing.T) {
	outcome, ok := OutcomeOf(context.Background())
	if ok || !isZeroOutcome(outcome) {
		t.Errorf("OutcomeOf on a plain context returned %+v, %t; want the zero outcome and false", outcome, ok)
	}
}

// TestDispatchGivesADerivedRequestAFreshOutcome checks that a request derived by
// Dispatch starts with a zero outcome and leaves the source request's outcome unchanged.
func TestDispatchGivesADerivedRequestAFreshOutcome(t *testing.T) {
	const sourceType = "urn:speed:test:source"
	const derivedType = "urn:speed:test:derived"
	var sourceCtx context.Context
	var observed []outcomeReading
	rig := operationDispatchRig(t, func(e Endpoint) {
		e.Use(Middleware{Name: "outcome-observer", Stage: StageObserve, Handler: func(c *gin.Context) {
			c.Next()
			observed = append(observed, readOutcome(c.Request.Context()))
		}})
		e.Route(nethttp.MethodGet, "/source", func(c *gin.Context) {
			sourceCtx = c.Request.Context()
			Fail(c, Problem{Status: nethttp.StatusServiceUnavailable, Type: sourceType})
		})
		e.Route(nethttp.MethodGet, "/plain", filler)
		e.Route(nethttp.MethodGet, "/derived-fail", func(c *gin.Context) {
			Fail(c, Problem{Status: nethttp.StatusConflict, Type: derivedType})
		})
	})
	dispatch := func(from, requestCtx context.Context, path string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(nethttp.MethodGet, path, nil)
		if requestCtx != nil {
			request = request.WithContext(requestCtx)
		}
		recorder := httptest.NewRecorder()
		if err := rig.Dispatch(from, "public", recorder, request); err != nil {
			t.Fatalf("Dispatch to %q: %v", path, err)
		}
		return recorder
	}
	requireSourceOutcome := func(when string) {
		t.Helper()
		got, ok := OutcomeOf(sourceCtx)
		if !ok || !got.Failed || got.Panicked ||
			got.Problem.Status != nethttp.StatusServiceUnavailable || got.Problem.Type != sourceType {
			t.Fatalf("%s: the source context reads outcome %+v with ok %t, want Failed with status 503 and type %q",
				when, got, ok, sourceType)
		}
	}

	if recorder := dispatch(context.Background(), nil, "/source"); recorder.Code != nethttp.StatusServiceUnavailable {
		t.Fatalf("the source route answered %d, want 503", recorder.Code)
	}
	requireSourceOutcome("after the source request")
	if len(observed) != 1 || !observed[0].ok || !observed[0].outcome.Failed ||
		observed[0].outcome.Problem.Type != sourceType {
		t.Fatalf("the source request's observe layer read %+v, want the source failure", observed)
	}

	if recorder := dispatch(sourceCtx, sourceCtx, "/plain"); recorder.Code != nethttp.StatusNoContent {
		t.Fatalf("the derived successful route answered %d, want 204", recorder.Code)
	}
	if len(observed) != 2 || !observed[1].ok || !isZeroOutcome(observed[1].outcome) {
		t.Fatalf("the derived successful request read %+v, want ok true and the zero outcome", observed)
	}
	requireSourceOutcome("after the successful derived request")

	if recorder := dispatch(sourceCtx, sourceCtx, "/derived-fail"); recorder.Code != nethttp.StatusConflict {
		t.Fatalf("the derived failing route answered %d, want 409", recorder.Code)
	}
	if len(observed) != 3 || !observed[2].ok || !observed[2].outcome.Failed ||
		observed[2].outcome.Problem.Type != derivedType {
		t.Fatalf("the derived failing request read %+v, want Failed with type %q", observed, derivedType)
	}
	requireSourceOutcome("after the failing derived request")
}

// TestDispatchToAnEndpointlessPathDoesNotWriteIntoTheSourceOutcome checks that the
// dispatch's own 404 for a path no endpoint owns leaves the source request's outcome unchanged.
func TestDispatchToAnEndpointlessPathDoesNotWriteIntoTheSourceOutcome(t *testing.T) {
	const sourceType = "urn:speed:test:source"
	settings := testSettings("public")
	settings.prefixes = []string{"/api"}
	var sourceCtx context.Context
	rig := operationDispatchRigFor(t, settings, func(e Endpoint) {
		e.Route(nethttp.MethodGet, "/api/source", func(c *gin.Context) {
			sourceCtx = c.Request.Context()
			Fail(c, Problem{Status: nethttp.StatusServiceUnavailable, Type: sourceType})
		})
	})

	sourceRecorder := httptest.NewRecorder()
	if err := rig.Dispatch(context.Background(), "public", sourceRecorder, httptest.NewRequest(nethttp.MethodGet, "/api/source", nil)); err != nil {
		t.Fatalf("dispatching the source request: %v", err)
	}
	if sourceRecorder.Code != nethttp.StatusServiceUnavailable {
		t.Fatalf("the source route answered %d, want 503", sourceRecorder.Code)
	}
	wantSource := Outcome{Problem: Problem{Status: nethttp.StatusServiceUnavailable, Type: sourceType}, Failed: true}
	if got, ok := OutcomeOf(sourceCtx); !ok || !sameOutcome(got, wantSource) {
		t.Fatalf("the source context reads outcome %+v with ok %t, want %+v", got, ok, wantSource)
	}

	derivedRecorder := httptest.NewRecorder()
	derivedRequest := httptest.NewRequest(nethttp.MethodGet, "/nowhere", nil).WithContext(sourceCtx)
	if err := rig.Dispatch(sourceCtx, "public", derivedRecorder, derivedRequest); err != nil {
		t.Fatalf("dispatching the endpointless request: %v", err)
	}
	if derivedRecorder.Code != nethttp.StatusNotFound {
		t.Fatalf("the endpointless route answered %d, want 404", derivedRecorder.Code)
	}
	if got, ok := OutcomeOf(sourceCtx); !ok || !sameOutcome(got, wantSource) {
		t.Errorf("after dispatching the endpointless 404, the source context reads outcome %+v with ok %t, want %+v",
			got, ok, wantSource)
	}
}

// TestOperationIDIsAbsentWhenAWrappingHandlerRefusesFirst checks that a route wrapper that
// refuses before calling the operation handler keeps the operation ID absent from the
// observation layer after c.Next.
func TestOperationIDIsAbsentWhenAWrappingHandlerRefusesFirst(t *testing.T) {
	operation := NewOperation[struct{}, struct{}](
		"the.module.wrapped", nethttp.MethodGet, "/wrapped", "", "", nil,
		[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
	)
	ran := false
	var watch operationWatch
	logger, _ := newRecordingLogger()
	assembled := mustAssemble(t, testSettings("public"), nil, logger, func(e Endpoint) {
		e.Use(observingOperation(&watch))
		e.Route(operation.Method, operation.Path,
			func(c *gin.Context) {
				Fail(c, Problem{Status: nethttp.StatusForbidden})
			},
			operation.Handle(func(context.Context, struct{}) (struct{}, error) {
				ran = true
				return struct{}{}, nil
			}),
		)
	})

	recorder := serveOnce(assembled, nethttp.MethodGet, "/wrapped")
	if recorder.Code != nethttp.StatusForbidden {
		t.Fatalf("the refusing wrapper answered %d, want 403", recorder.Code)
	}
	if ran {
		t.Error("the operation handler ran although the wrapper refused first")
	}
	requireObservationRuns(t, watch, 1)
	if watch.before != (operationReading{}) {
		t.Errorf("the observe layer before c.Next saw %+v, want the ID absent", watch.before)
	}
	if watch.after != (operationReading{}) {
		t.Errorf("the observe layer after c.Next saw %+v, want the ID absent", watch.after)
	}
}
