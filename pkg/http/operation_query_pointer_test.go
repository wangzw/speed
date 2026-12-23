package http

import (
	"context"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
)

type optionalQueryInput struct {
	Count *int64 `query:"count"`
	Flag  *bool  `query:"flag"`
}

type pointerObservation struct {
	countPresent bool
	count        int64
	flagPresent  bool
	flag         bool
}

func observeOptionalQuery(in optionalQueryInput) pointerObservation {
	observed := pointerObservation{}
	if in.Count != nil {
		observed.countPresent = true
		observed.count = *in.Count
	}
	if in.Flag != nil {
		observed.flagPresent = true
		observed.flag = *in.Flag
	}
	return observed
}

func serveOptionalQuery(t *testing.T, form, query string) (*httptest.ResponseRecorder, pointerObservation, bool) {
	t.Helper()
	const (
		operationID  = "the.module.optional"
		badQueryType = "urn:test:bad-query"
	)
	responses := []Response{
		{Status: nethttp.StatusNoContent, Description: "No content"},
		{Status: nethttp.StatusBadRequest, Description: "Bad query", ProblemType: badQueryType},
	}
	var observed pointerObservation
	ran := false
	var handler gin.HandlerFunc
	switch form {
	case "Operation":
		operation := NewOperation[optionalQueryInput, struct{}](
			operationID, nethttp.MethodGet, "/items", "", "", nil, responses,
		)
		handler = operation.Handle(func(_ context.Context, in optionalQueryInput) (struct{}, error) {
			ran = true
			observed = observeOptionalQuery(in)
			return struct{}{}, nil
		})
	case "ReplyOperation":
		operation := NewReplyOperation[optionalQueryInput](
			operationID, nethttp.MethodGet, "/items", "", "", nil, responses,
		)
		handler = operation.Handle(func(_ context.Context, in optionalQueryInput, _ *Meta) (Reply, error) {
			ran = true
			observed = observeOptionalQuery(in)
			return EmptyReply(nethttp.StatusNoContent), nil
		})
	default:
		t.Fatalf("unknown operation form %q", form)
	}
	recorder := serve(t, nethttp.MethodGet, "/items", handler,
		httptest.NewRequest(nethttp.MethodGet, "/items"+query, nil))
	return recorder, observed, ran
}

// TestAnOptionalQueryParameterBindsToAPointer checks that an optional query field pointing to a
// scalar binds absent and present values to a pointer.
func TestAnOptionalQueryParameterBindsToAPointer(t *testing.T) {
	type expectation struct {
		status    int
		ran       bool
		observed  pointerObservation
		problemIs string
	}
	cases := []struct {
		name  string
		query string
		want  expectation
	}{
		{
			name:  "absent",
			query: "",
			want:  expectation{status: nethttp.StatusNoContent, ran: true},
		},
		{
			name:  "empty count",
			query: "?count=",
			want:  expectation{status: nethttp.StatusNoContent, ran: true},
		},
		{
			name:  "empty flag",
			query: "?flag=",
			want:  expectation{status: nethttp.StatusNoContent, ran: true},
		},
		{
			name:  "count zero",
			query: "?count=0",
			want:  expectation{status: nethttp.StatusNoContent, ran: true, observed: pointerObservation{countPresent: true, count: 0}},
		},
		{
			name:  "count one",
			query: "?count=1",
			want:  expectation{status: nethttp.StatusNoContent, ran: true, observed: pointerObservation{countPresent: true, count: 1}},
		},
		{
			name:  "count negative",
			query: "?count=-3",
			want:  expectation{status: nethttp.StatusNoContent, ran: true, observed: pointerObservation{countPresent: true, count: -3}},
		},
		{
			name:  "count repeated takes first",
			query: "?count=1&count=2",
			want:  expectation{status: nethttp.StatusNoContent, ran: true, observed: pointerObservation{countPresent: true, count: 1}},
		},
		{
			name:  "flag false",
			query: "?flag=false",
			want:  expectation{status: nethttp.StatusNoContent, ran: true, observed: pointerObservation{flagPresent: true, flag: false}},
		},
		{
			name:  "flag true",
			query: "?flag=true",
			want:  expectation{status: nethttp.StatusNoContent, ran: true, observed: pointerObservation{flagPresent: true, flag: true}},
		},
		{
			name:  "count not a number",
			query: "?count=many",
			want: expectation{
				status:    nethttp.StatusBadRequest,
				ran:       false,
				problemIs: "urn:test:bad-query",
			},
		},
		{
			name:  "flag not a boolean",
			query: "?flag=maybe",
			want: expectation{
				status:    nethttp.StatusBadRequest,
				ran:       false,
				problemIs: "urn:test:bad-query",
			},
		},
	}
	for _, form := range []string{"Operation", "ReplyOperation"} {
		for _, testCase := range cases {
			t.Run(form+"/"+testCase.name, func(t *testing.T) {
				recorder, observed, ran := serveOptionalQuery(t, form, testCase.query)
				if recorder.Code != testCase.want.status {
					t.Fatalf("the operation answered %d, want %d", recorder.Code, testCase.want.status)
				}
				if ran != testCase.want.ran {
					t.Errorf("the handler ran = %v, want %v", ran, testCase.want.ran)
				}
				if ran && observed != testCase.want.observed {
					t.Errorf("the handler saw %+v, want %+v", observed, testCase.want.observed)
				}
				if testCase.want.problemIs != "" {
					if got := problemBodyOf(t, recorder)["type"]; got != testCase.want.problemIs {
						t.Errorf("the problem type = %v, want %s", got, testCase.want.problemIs)
					}
				}
			})
		}
	}
}

type requiredPointerInput struct {
	Count *int64 `query:"count" required:"true"`
}

type pathPointerInput struct {
	ID *int64 `path:"id"`
}

type headerPointerInput struct {
	Credential *bool `header:"X-Token"`
}

type cookiePointerInput struct {
	Session *int64 `cookie:"session"`
}

type stringPointerQueryInput struct {
	Label *string `query:"label"`
}

type unsignedPointerQueryInput struct {
	Count *uint `query:"count"`
}

type floatPointerQueryInput struct {
	Ratio *float64 `query:"ratio"`
}

type doublePointerQueryInput struct {
	Count **int64 `query:"count"`
}

type pointerBodyInput struct {
	Name  *string `json:"name"`
	Count *int64  `json:"count"`
}

type operationBuilder struct {
	name string
	run  func(operationID string)
}

func operationInputBuilders[In any](request *RequestBody, responses []Response) []operationBuilder {
	return []operationBuilder{
		{
			name: "NewOperation",
			run: func(operationID string) {
				NewOperation[In, struct{}](operationID, nethttp.MethodGet, "/items", "", "", request, responses)
			},
		},
		{
			name: "NewReplyOperation",
			run: func(operationID string) {
				NewReplyOperation[In](operationID, nethttp.MethodGet, "/items", "", "", request, responses)
			},
		},
		{
			name: "Operation.Descriptor",
			run: func(operationID string) {
				operation := Operation[In, struct{}]{
					ID:        operationID,
					Method:    nethttp.MethodGet,
					Path:      "/items",
					Request:   request,
					Responses: responses,
				}
				operation.Descriptor()
			},
		},
		{
			name: "ReplyOperation.Descriptor",
			run: func(operationID string) {
				operation := ReplyOperation[In]{
					ID:        operationID,
					Method:    nethttp.MethodGet,
					Path:      "/items",
					Request:   request,
					Responses: responses,
				}
				operation.Descriptor()
			},
		},
		{
			name: "Operation.Handle",
			run: func(operationID string) {
				operation := Operation[In, struct{}]{
					ID:        operationID,
					Method:    nethttp.MethodGet,
					Path:      "/items",
					Request:   request,
					Responses: responses,
				}
				operation.Handle(func(context.Context, In) (struct{}, error) {
					return struct{}{}, nil
				})
			},
		},
		{
			name: "ReplyOperation.Handle",
			run: func(operationID string) {
				operation := ReplyOperation[In]{
					ID:        operationID,
					Method:    nethttp.MethodGet,
					Path:      "/items",
					Request:   request,
					Responses: responses,
				}
				operation.Handle(func(context.Context, In, *Meta) (Reply, error) {
					return EmptyReply(nethttp.StatusNoContent), nil
				})
			},
		},
	}
}

func expectPanic(t *testing.T, run func()) (message string) {
	t.Helper()
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("the call did not panic")
		}
		text, ok := recovered.(string)
		if !ok {
			t.Fatalf("the panic value is %T, want a string", recovered)
		}
		message = text
	}()
	run()
	return ""
}

// TestAPointerParameterDeclarationIsCheckedAtEveryEntryPoint holds the declaration refusals: a
// pointer on a required parameter, a pointer bound from path, header or cookie, and a pointer to
// any kind other than a signed integer or a boolean panic wherever the declaration is read,
// naming the operation ID and the field.
func TestAPointerParameterDeclarationIsCheckedAtEveryEntryPoint(t *testing.T) {
	const operationID = "the.module.pointer.check"
	responses := []Response{{Status: nethttp.StatusNoContent, Description: "No content"}}
	invalid := []struct {
		name     string
		field    string
		builders []operationBuilder
	}{
		{
			name:     "pointer on a required query parameter",
			field:    "Count",
			builders: operationInputBuilders[requiredPointerInput](nil, responses),
		},
		{
			name:     "pointer bound from path",
			field:    "ID",
			builders: operationInputBuilders[pathPointerInput](nil, responses),
		},
		{
			name:     "pointer bound from header",
			field:    "Credential",
			builders: operationInputBuilders[headerPointerInput](nil, responses),
		},
		{
			name:     "pointer bound from cookie",
			field:    "Session",
			builders: operationInputBuilders[cookiePointerInput](nil, responses),
		},
		{
			name:     "pointer to string",
			field:    "Label",
			builders: operationInputBuilders[stringPointerQueryInput](nil, responses),
		},
		{
			name:     "pointer to uint",
			field:    "Count",
			builders: operationInputBuilders[unsignedPointerQueryInput](nil, responses),
		},
		{
			name:     "pointer to float",
			field:    "Ratio",
			builders: operationInputBuilders[floatPointerQueryInput](nil, responses),
		},
		{
			name:     "pointer to pointer",
			field:    "Count",
			builders: operationInputBuilders[doublePointerQueryInput](nil, responses),
		},
	}
	for _, refusal := range invalid {
		for _, builder := range refusal.builders {
			t.Run(refusal.name+"/"+builder.name, func(t *testing.T) {
				message := expectPanic(t, func() { builder.run(operationID) })
				if !strings.Contains(message, operationID) {
					t.Errorf("the panic reads %q, want it to name the operation %q", message, operationID)
				}
				if !strings.Contains(message, refusal.field) {
					t.Errorf("the panic reads %q, want it to name the field %q", message, refusal.field)
				}
			})
		}
	}
}

// TestAValidPointerParameterIsAcceptedAtEveryEntryPoint holds that a pointer to a signed integer
// or boolean on an optional query parameter, and a pointer on a json body field, pass every
// declaration check.
func TestAValidPointerParameterIsAcceptedAtEveryEntryPoint(t *testing.T) {
	const operationID = "the.module.pointer.check"
	responses := []Response{{Status: nethttp.StatusNoContent, Description: "No content"}}
	builders := append(
		operationInputBuilders[optionalQueryInput](nil, responses),
		operationInputBuilders[pointerBodyInput](requestBody("application/json"), responses)...,
	)
	for _, builder := range builders {
		t.Run(builder.name, func(t *testing.T) {
			builder.run(operationID)
		})
	}
}

type singlePointerQueryInput[T any] struct {
	Value *T `query:"value"`
}

func singlePointerHandler[T any](t *testing.T, captured chan<- *T) gin.HandlerFunc {
	t.Helper()
	operation := NewOperation[singlePointerQueryInput[T], struct{}](
		"the.module.pointer", nethttp.MethodGet, "/items", "", "", nil,
		[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
	)
	return operation.Handle(func(_ context.Context, in singlePointerQueryInput[T]) (struct{}, error) {
		captured <- in.Value
		return struct{}{}, nil
	})
}

func exercisePointerIsolation[T comparable](t *testing.T, first, second T, firstQuery, secondQuery string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	queries := []string{firstQuery, secondQuery}

	sequential := make(chan *T, len(queries))
	engine := gin.New()
	engine.Handle(nethttp.MethodGet, "/items", singlePointerHandler[T](t, sequential))
	for _, query := range queries {
		request := httptest.NewRequest(nethttp.MethodGet, "/items?"+query, nil)
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, request)
		if recorder.Code != nethttp.StatusNoContent {
			t.Fatalf("the request %q answered %d, want %d", query, recorder.Code, nethttp.StatusNoContent)
		}
	}
	firstPointer := <-sequential
	secondPointer := <-sequential
	if firstPointer == nil || secondPointer == nil {
		t.Fatalf("the sequential requests bound %v and %v, want two non-nil pointers", firstPointer, secondPointer)
	}
	if firstPointer == secondPointer {
		t.Errorf("the sequential requests shared the pointer %p, want one pointer per request", firstPointer)
	}
	if *firstPointer != first {
		t.Errorf("after the second request the first pointer reads %v, want %v", *firstPointer, first)
	}
	if *secondPointer != second {
		t.Errorf("the second pointer reads %v, want %v", *secondPointer, second)
	}

	concurrent := make(chan *T, len(queries))
	engine = gin.New()
	engine.Handle(nethttp.MethodGet, "/items", singlePointerHandler[T](t, concurrent))
	statuses := make([]int, len(queries))
	start := make(chan struct{})
	var wait sync.WaitGroup
	for i, query := range queries {
		wait.Add(1)
		go func(i int, query string) {
			defer wait.Done()
			<-start
			request := httptest.NewRequest(nethttp.MethodGet, "/items?"+query, nil)
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, request)
			statuses[i] = recorder.Code
		}(i, query)
	}
	close(start)
	wait.Wait()
	for i, status := range statuses {
		if status != nethttp.StatusNoContent {
			t.Fatalf("the concurrent request %q answered %d, want %d", queries[i], status, nethttp.StatusNoContent)
		}
	}
	firstConcurrent := <-concurrent
	secondConcurrent := <-concurrent
	if firstConcurrent == nil || secondConcurrent == nil {
		t.Fatalf("the concurrent requests bound %v and %v, want two non-nil pointers", firstConcurrent, secondConcurrent)
	}
	if firstConcurrent == secondConcurrent {
		t.Errorf("the concurrent requests shared the pointer %p, want one pointer per request", firstConcurrent)
	}
	if (*firstConcurrent != first || *secondConcurrent != second) &&
		(*firstConcurrent != second || *secondConcurrent != first) {
		t.Errorf("the concurrent requests read %v and %v, want %v and %v in either order",
			*firstConcurrent, *secondConcurrent, first, second)
	}
}

// TestEachRequestBindsItsOwnPointerToAnOptionalQueryParameter holds that sequential and
// concurrent requests to one handler each get a distinct pointer that keeps its own value.
func TestEachRequestBindsItsOwnPointerToAnOptionalQueryParameter(t *testing.T) {
	t.Run("int", func(t *testing.T) {
		exercisePointerIsolation(t, 1, 2, "value=1", "value=2")
	})
	t.Run("int8", func(t *testing.T) {
		exercisePointerIsolation(t, int8(7), int8(-8), "value=7", "value=-8")
	})
	t.Run("int16", func(t *testing.T) {
		exercisePointerIsolation(t, int16(300), int16(-301), "value=300", "value=-301")
	})
	t.Run("int32", func(t *testing.T) {
		exercisePointerIsolation(t, int32(70000), int32(-70001), "value=70000", "value=-70001")
	})
	t.Run("int64", func(t *testing.T) {
		exercisePointerIsolation(t, int64(1), int64(2), "value=1", "value=2")
	})
	t.Run("bool", func(t *testing.T) {
		exercisePointerIsolation(t, true, false, "value=true", "value=false")
	})
}
