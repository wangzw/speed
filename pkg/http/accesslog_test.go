package http

import (
	"bytes"
	"context"
	"log/slog"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/log"
)

// TestTheAccessLogCarriesTheFieldsAnInnerLayerBound pins why the access log reads c.Request again
// after c.Next.
func TestTheAccessLogCarriesTheFieldsAnInnerLayerBound(t *testing.T) {
	var buf bytes.Buffer
	injected := slog.New(slog.NewTextHandler(&buf, nil))
	logger, _ := newRecordingLogger()
	handler := mustAssemble(t, testSettings("public"), injected, logger, func(e Endpoint) {
		e.Use(Middleware{Name: "binder", Stage: StageObserve, Handler: func(c *gin.Context) {
			c.Request = c.Request.WithContext(log.WithAttrs(c.Request.Context(),
				"trace_id", "trace-abc123", "span_id", "span-def456"))
			c.Next()
		}})
		e.Route("GET", "/things", filler)
	})

	serveOnce(handler, nethttp.MethodGet, "/things")

	out := buf.String()
	mustContain(t, out, `msg="an HTTP request was served"`, "the access log's record")
	mustContain(t, out, "trace_id=trace-abc123", "the trace identifier the inner layer bound")
	mustContain(t, out, "span_id=span-def456", "the span identifier the inner layer bound")
}

// TestTheAccessLogNamesTheEntryEndpointOfADerivedRequest checks the entry_endpoint
// attribute: present for a derived request and absent for a socket request or no record.
func TestTheAccessLogNamesTheEntryEndpointOfADerivedRequest(t *testing.T) {
	for _, c := range []struct {
		name  string
		set   bool
		entry Entry
		want  string
	}{
		{"no record", false, Entry{}, ""},
		{"a socket request", true, Entry{Endpoint: "public"}, ""},
		{"a derived request", true, Entry{Endpoint: "web", Derived: true}, "web"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			injected := slog.New(slog.NewTextHandler(&buf, nil))
			logger, _ := newRecordingLogger()
			handler := mustAssemble(t, testSettings("public"), injected, logger, func(e Endpoint) {
				e.Route("GET", "/things", filler)
			})

			request := httptest.NewRequest(nethttp.MethodGet, "/things", nil)
			if c.set {
				request = request.WithContext(withEntry(request.Context(), c.entry))
			}
			handler.ServeHTTP(httptest.NewRecorder(), request)

			out := buf.String()
			if c.want == "" {
				if strings.Contains(out, "entry_endpoint") {
					t.Errorf("the access log names an entry endpoint: %s", out)
				}
				return
			}
			mustContain(t, out, "entry_endpoint="+c.want, "the entry endpoint of the derived request")
		})
	}
}

// TestTheAccessLogCarriesTheOperationAndProblemType checks that the access record
// carries operation when OperationOf reports an ID and problem_type when Fail wrote
// a problem with a non-empty type.
func TestTheAccessLogCarriesTheOperationAndProblemType(t *testing.T) {
	const operationID = "the.module.read"
	const faultType = "urn:speed:test:conflict"
	for _, tc := range []struct {
		name            string
		path            string
		wantStatus      int
		register        func(Endpoint)
		wantOperation   bool
		operation       string
		wantProblemType bool
		problemType     string
	}{
		{
			name:       "an operation route answered 200",
			path:       "/read",
			wantStatus: nethttp.StatusOK,
			register: func(e Endpoint) {
				operation := NewOperation[struct{}, struct{}](
					operationID, nethttp.MethodGet, "/read", "", "", nil,
					[]Response{{Status: nethttp.StatusOK, Description: "OK"}},
				)
				e.Route(operation.Method, operation.Path, operation.Handle(func(context.Context, struct{}) (struct{}, error) {
					return struct{}{}, nil
				}))
			},
			wantOperation: true,
			operation:     operationID,
		},
		{
			name:       "an operation route with an empty declared ID",
			path:       "/empty",
			wantStatus: nethttp.StatusOK,
			register: func(e Endpoint) {
				operation := NewOperation[struct{}, struct{}](
					"", nethttp.MethodGet, "/empty", "", "", nil,
					[]Response{{Status: nethttp.StatusOK, Description: "OK"}},
				)
				e.Route(operation.Method, operation.Path, operation.Handle(func(context.Context, struct{}) (struct{}, error) {
					return struct{}{}, nil
				}))
			},
			wantOperation: true,
		},
		{
			name:       "an operation handler returning a declared fault with a type",
			path:       "/conflict",
			wantStatus: nethttp.StatusConflict,
			register: func(e Endpoint) {
				operation := NewOperation[struct{}, struct{}](
					operationID, nethttp.MethodGet, "/conflict", "", "", nil,
					Failures([]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
						ProblemResponse(nethttp.StatusConflict, "Conflict")),
				)
				e.Route(operation.Method, operation.Path, operation.Handle(func(context.Context, struct{}) (struct{}, error) {
					return struct{}{}, Fault{Status: nethttp.StatusConflict, Type: faultType}
				}))
			},
			wantOperation:   true,
			operation:       operationID,
			wantProblemType: true,
			problemType:     faultType,
		},
		{
			name:       "a plain route calling Fail with an empty type",
			path:       "/plain",
			wantStatus: nethttp.StatusServiceUnavailable,
			register: func(e Endpoint) {
				e.Route(nethttp.MethodGet, "/plain", func(c *gin.Context) {
					Fail(c, Problem{Status: nethttp.StatusServiceUnavailable})
				})
			},
		},
		{
			name:       "a plain route calling Fail with a type",
			path:       "/typed",
			wantStatus: nethttp.StatusConflict,
			register: func(e Endpoint) {
				e.Route(nethttp.MethodGet, "/typed", func(c *gin.Context) {
					Fail(c, Problem{Status: nethttp.StatusConflict, Type: faultType})
				})
			},
			wantProblemType: true,
			problemType:     faultType,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logger, records := newRecordingLogger()
			handler := mustAssemble(t, testSettings("public"), logger, logger, func(e Endpoint) {
				tc.register(e)
			})

			recorder := serveOnce(handler, nethttp.MethodGet, tc.path)
			if recorder.Code != tc.wantStatus {
				t.Fatalf("the request answered %d, want %d", recorder.Code, tc.wantStatus)
			}
			attrs, ok := records.first("an HTTP request was served")
			if !ok {
				t.Fatal("the access log wrote no record")
			}
			gotOperation, hasOperation := attrs["operation"]
			if hasOperation != tc.wantOperation || (tc.wantOperation && gotOperation != tc.operation) {
				t.Errorf("the access record carries operation %q (present %t), want %q (present %t)",
					gotOperation, hasOperation, tc.operation, tc.wantOperation)
			}
			gotType, hasType := attrs["problem_type"]
			if hasType != tc.wantProblemType || (tc.wantProblemType && gotType != tc.problemType) {
				t.Errorf("the access record carries problem_type %q (present %t), want %q (present %t)",
					gotType, hasType, tc.problemType, tc.wantProblemType)
			}
		})
	}
}

// TestTheAccessLogOrdersOperationProblemTypeAndEntryEndpoint checks the order in
// which the access record appends the operation, the problem type and the entry
// endpoint after the fixed fields.
func TestTheAccessLogOrdersOperationProblemTypeAndEntryEndpoint(t *testing.T) {
	const operationID = "the.module.ordered"
	const faultType = "urn:speed:test:ordered"
	var buf bytes.Buffer
	injected := slog.New(slog.NewTextHandler(&buf, nil))
	logger, _ := newRecordingLogger()
	operation := NewOperation[struct{}, struct{}](
		operationID, nethttp.MethodGet, "/ordered", "", "", nil,
		Failures([]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
			ProblemResponse(nethttp.StatusConflict, "Conflict")),
	)
	handler := mustAssemble(t, testSettings("public"), injected, logger, func(e Endpoint) {
		e.Route(operation.Method, operation.Path, operation.Handle(func(context.Context, struct{}) (struct{}, error) {
			return struct{}{}, Fault{Status: nethttp.StatusConflict, Type: faultType}
		}))
	})

	request := httptest.NewRequest(nethttp.MethodGet, "/ordered", nil)
	request = request.WithContext(withEntry(request.Context(), Entry{Endpoint: "web", Derived: true}))
	handler.ServeHTTP(httptest.NewRecorder(), request)

	out := buf.String()
	mustContain(t, out, "operation="+operationID, "the operation attribute")
	mustContain(t, out, "problem_type="+faultType, "the problem type attribute")
	mustContain(t, out, "entry_endpoint=web", "the entry endpoint attribute")
	operationAt := strings.Index(out, "operation=")
	problemAt := strings.Index(out, "problem_type=")
	entryAt := strings.Index(out, "entry_endpoint=")
	if operationAt < 0 || problemAt < 0 || entryAt < 0 ||
		operationAt >= problemAt || problemAt >= entryAt {
		t.Errorf("the attributes appear at positions operation %d, problem_type %d, entry_endpoint %d in %q; "+
			"want them in that order", operationAt, problemAt, entryAt, out)
	}
}

// TestAnsweredWithFoldsAnInformationalStatus pins the status the access log records for a response
// that ends without a final status.
func TestAnsweredWithFoldsAnInformationalStatus(t *testing.T) {
	for _, c := range []struct{ status, want int }{
		{nethttp.StatusEarlyHints, nethttp.StatusOK},
		{nethttp.StatusProcessing, nethttp.StatusOK},
		{nethttp.StatusSwitchingProtocols, nethttp.StatusSwitchingProtocols},
		{nethttp.StatusOK, nethttp.StatusOK},
		{nethttp.StatusNotFound, nethttp.StatusNotFound},
	} {
		if got := answeredWith(c.status); got != c.want {
			t.Errorf("answeredWith(%d) is %d, want %d", c.status, got, c.want)
		}
	}
}
