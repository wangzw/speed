package http

import (
	"context"
	"log/slog"
	"math"
	nethttp "net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"
)

type extensionCarrier struct {
	problem Problem
}

func (c extensionCarrier) Error() string    { return "carried" }
func (c extensionCarrier) StatusCode() int  { return c.problem.Status }
func (c extensionCarrier) Problem() Problem { return c.problem }

type declaredExtensionFields struct {
	RemainingQuota int `json:"remaining_quota"`
}

type closedProblemShape struct {
	Type     string `json:"type"`
	Title    string `json:"title,omitempty"`
	Status   int    `json:"status"`
	Detail   string `json:"detail,omitempty"`
	Instance string `json:"instance,omitempty"`
	declaredExtensionFields
	TraceID  string `json:"trace_id,omitempty"`
	Ignored  string `json:"-"`
	Untagged string
}

type openProblemShape struct {
	_      struct{} `additionalProperties:"true"`
	Type   string   `json:"type"`
	Status int      `json:"status"`
}

func serveFail(t *testing.T, problem Problem) *httptest.ResponseRecorder {
	t.Helper()
	logger, _ := newRecordingLogger()
	handler := mustAssemble(t, testSettings("public"), nil, logger, func(e Endpoint) {
		e.Route(nethttp.MethodGet, "/items", failWith(problem))
	})
	return serveOnce(handler, nethttp.MethodGet, "/items")
}

func serveTypedOperation(t *testing.T, handler gin.HandlerFunc) (*httptest.ResponseRecorder, *recordingHandler) {
	t.Helper()
	logger, records := newRecordingLogger()
	assembled := assembleFallback(t, nil, logger, func(e Endpoint) {
		e.Route(nethttp.MethodGet, "/items", handler)
	})
	return serveOnce(assembled, nethttp.MethodGet, "/items"), records
}

func serveTypedOperationRecovering(t *testing.T, handler gin.HandlerFunc) (recorder *httptest.ResponseRecorder, records *recordingHandler, panicked any) {
	t.Helper()
	defer func() { panicked = recover() }()
	recorder, records = serveTypedOperation(t, handler)
	return recorder, records, panicked
}

func closedProblemResponses() []Response {
	return []Response{
		{Status: nethttp.StatusNoContent, Description: "No content"},
		ErrorResponse(ErrorShape{
			MediaType: "application/problem+json",
			Structure: reflect.TypeFor[closedProblemShape](),
		}, nethttp.StatusConflict, "Conflict"),
	}
}

// TestFailWritesExtensionMembersBesideTheReservedOnes checks extension members are written at
// the top level after the reserved members in ascending key order.
func TestFailWritesExtensionMembersBesideTheReservedOnes(t *testing.T) {
	recorder := serveFail(t, Problem{
		Type:     "urn:test:conflict",
		Title:    "Conflict",
		Status:   nethttp.StatusConflict,
		Detail:   "already there",
		Instance: "/things/7",
		Extensions: map[string]any{
			"zebra": "z",
			"alpha": 1,
			"mike":  map[string]any{"k": true},
		},
	})
	if recorder.Code != nethttp.StatusConflict {
		t.Fatalf("the status was %d, want %d", recorder.Code, nethttp.StatusConflict)
	}
	want := `{"type":"urn:test:conflict","title":"Conflict","status":409,"detail":"already there","instance":"/things/7","alpha":1,"mike":{"k":true},"zebra":"z"}`
	if got := recorder.Body.String(); got != want {
		t.Errorf("the body is %s, want %s", got, want)
	}
}

// TestFailDropsExtensionMembersNamedLikeReservedOnes checks the reserved names are dropped
// case-sensitively while other casings are written as extension members.
func TestFailDropsExtensionMembersNamedLikeReservedOnes(t *testing.T) {
	recorder := serveFail(t, Problem{
		Status: nethttp.StatusConflict,
		Extensions: map[string]any{
			"type":     "claimed",
			"title":    "claimed",
			"status":   999,
			"detail":   "claimed",
			"instance": "claimed",
			"Type":     "upper type",
			"Instance": "/things/7",
			"STATUS":   "upper status",
		},
	})
	if recorder.Code != nethttp.StatusConflict {
		t.Fatalf("the status was %d, want %d", recorder.Code, nethttp.StatusConflict)
	}
	members := problemBodyOf(t, recorder)
	if members["type"] != "about:blank" {
		t.Errorf("the type is %v, want about:blank", members["type"])
	}
	if members["title"] != nethttp.StatusText(nethttp.StatusConflict) {
		t.Errorf("the title is %v, want the standard text", members["title"])
	}
	if members["status"] != float64(nethttp.StatusConflict) {
		t.Errorf("the status member is %v, want %d", members["status"], nethttp.StatusConflict)
	}
	for _, name := range []string{"detail", "instance"} {
		if _, present := members[name]; present {
			t.Errorf("the body carries %q although the extension member must be dropped: %v", name, members)
		}
	}
	for name, want := range map[string]any{"Type": "upper type", "Instance": "/things/7", "STATUS": "upper status"} {
		if got := members[name]; got != want {
			t.Errorf("the extension member %q is %v, want %v", name, got, want)
		}
	}
	if len(members) != 3+3 {
		t.Errorf("the body carries the members %v, want the three reserved ones and three extensions", members)
	}
}

// TestFailLeavesOutUnencodableExtensionMembers checks a member JSON cannot encode is dropped
// while the other members and the status are written.
func TestFailLeavesOutUnencodableExtensionMembers(t *testing.T) {
	recorder := serveFail(t, Problem{
		Status: nethttp.StatusServiceUnavailable,
		Extensions: map[string]any{
			"kept":     "value",
			"channel":  make(chan int),
			"function": func() {},
			"infinite": math.Inf(1),
		},
	})
	if recorder.Code != nethttp.StatusServiceUnavailable {
		t.Fatalf("the status was %d, want %d", recorder.Code, nethttp.StatusServiceUnavailable)
	}
	members := problemBodyOf(t, recorder)
	if members["status"] != float64(nethttp.StatusServiceUnavailable) {
		t.Errorf("the status member is %v, want %d", members["status"], nethttp.StatusServiceUnavailable)
	}
	if members["kept"] != "value" {
		t.Errorf("the kept extension member is %v, want value", members["kept"])
	}
	for _, name := range []string{"channel", "function", "infinite"} {
		if _, present := members[name]; present {
			t.Errorf("the body carries the unencodable member %q: %v", name, members)
		}
	}
}

// TestFailWritesTheSameBytesWithoutExtensionMembers checks nil, empty and reserved-only
// extension maps encode exactly as the default shape did before extension members existed.
func TestFailWritesTheSameBytesWithoutExtensionMembers(t *testing.T) {
	want := `{"type":"urn:test:bad","title":"Bad Gateway","status":502,"detail":"upstream"}`
	for _, tc := range []struct {
		name       string
		extensions map[string]any
	}{
		{"nil", nil},
		{"empty", map[string]any{}},
		{"reserved only", map[string]any{"type": "claimed", "title": "claimed", "status": 200}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := serveFail(t, Problem{
				Type:       "urn:test:bad",
				Status:     nethttp.StatusBadGateway,
				Detail:     "upstream",
				Extensions: tc.extensions,
			})
			if got := recorder.Body.String(); got != want {
				t.Errorf("the body is %s, want %s", got, want)
			}
		})
	}
}

// TestAReturnedFaultWritesItsExtensionMembers checks a returned fault's extension members
// reach the answer on a status declared with the open problem shape.
func TestAReturnedFaultWritesItsExtensionMembers(t *testing.T) {
	operation := NewOperation[struct{}, struct{}](
		"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
		[]Response{
			{Status: nethttp.StatusNoContent, Description: "No content"},
			ProblemResponse(nethttp.StatusConflict, "Conflict"),
		},
	)
	handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
		return struct{}{}, Fault{
			Status: nethttp.StatusConflict,
			Type:   "urn:test:conflict",
			Extensions: map[string]any{
				"resource": "thing-7",
				"capacity": 3,
			},
		}
	})
	recorder, records := serveTypedOperation(t, handler)
	if recorder.Code != nethttp.StatusConflict {
		t.Fatalf("the fault answered %d, want 409", recorder.Code)
	}
	members := problemBodyOf(t, recorder)
	if members["resource"] != "thing-7" || members["capacity"] != float64(3) {
		t.Errorf("the extension members are %v, want resource and capacity", members)
	}
	if written := records.at(slog.LevelError); len(written) != 0 {
		t.Errorf("the operation wrote %d error records for declared extension members: %v", len(written), written)
	}
}

// TestACarrierErrorWritesExtensionMembers checks a failure carrying its problem through
// Problem() writes its extension members on a declared status.
func TestACarrierErrorWritesExtensionMembers(t *testing.T) {
	operation := NewOperation[struct{}, struct{}](
		"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
		[]Response{
			{Status: nethttp.StatusNoContent, Description: "No content"},
			ProblemResponse(nethttp.StatusConflict, "Conflict"),
		},
	)
	handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
		return struct{}{}, extensionCarrier{problem: Problem{
			Status:     nethttp.StatusConflict,
			Type:       "urn:test:carried",
			Extensions: map[string]any{"resource": "thing-9"},
		}}
	})
	recorder, records := serveTypedOperation(t, handler)
	if recorder.Code != nethttp.StatusConflict {
		t.Fatalf("the carrier answered %d, want 409", recorder.Code)
	}
	members := problemBodyOf(t, recorder)
	if members["type"] != "urn:test:carried" || members["resource"] != "thing-9" {
		t.Errorf("the answer is %v, want the carrier's type and extension member", members)
	}
	if written := records.at(slog.LevelError); len(written) != 0 {
		t.Errorf("the operation wrote %d error records for declared extension members: %v", len(written), written)
	}
}

// TestAHostShapeWritesItsDeclaredExtensionMembers checks a host-declared error shape accepts
// the JSON names of its own fields, including promoted and untagged ones.
func TestAHostShapeWritesItsDeclaredExtensionMembers(t *testing.T) {
	for _, name := range []string{"remaining_quota", "trace_id", "Untagged"} {
		t.Run(name, func(t *testing.T) {
			operation := NewOperation[struct{}, struct{}](
				"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
				closedProblemResponses(),
			)
			handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
				return struct{}{}, Fault{
					Status:     nethttp.StatusConflict,
					Type:       "urn:test:conflict",
					Extensions: map[string]any{name: "value"},
				}
			})
			recorder, records := serveTypedOperation(t, handler)
			if recorder.Code != nethttp.StatusConflict {
				t.Fatalf("the fault answered %d, want 409", recorder.Code)
			}
			if got := problemBodyOf(t, recorder)[name]; got != "value" {
				t.Errorf("the extension member %q is %v, want value", name, got)
			}
			if written := records.at(slog.LevelError); len(written) != 0 {
				t.Errorf("the operation wrote error records for a declared member: %v", written)
			}
		})
	}
}

// TestReservedExtensionNamesAreNotADefectOnAReturnedFault checks a reserved name in a
// fault's extension map is dropped silently even under a closed declared shape.
func TestReservedExtensionNamesAreNotADefectOnAReturnedFault(t *testing.T) {
	operation := NewOperation[struct{}, struct{}](
		"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
		closedProblemResponses(),
	)
	handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
		return struct{}{}, Fault{
			Status: nethttp.StatusConflict,
			Type:   "urn:test:conflict",
			Extensions: map[string]any{
				"type":     "claimed",
				"status":   200,
				"detail":   "claimed",
				"title":    make(chan int),
				"instance": func() {},
			},
		}
	})
	recorder, records := serveTypedOperation(t, handler)
	if recorder.Code != nethttp.StatusConflict {
		t.Fatalf("the fault answered %d, want 409", recorder.Code)
	}
	members := problemBodyOf(t, recorder)
	if members["type"] != "urn:test:conflict" || members["status"] != float64(nethttp.StatusConflict) {
		t.Errorf("the reserved members are %v, want the fault's own type and status", members)
	}
	if _, present := members["detail"]; present {
		t.Errorf("the body carries a reserved extension member: %v", members)
	}
	if written := records.at(slog.LevelError); len(written) != 0 {
		t.Errorf("the operation wrote error records for a reserved extension name: %v", written)
	}
}

// TestAnErrorResponseWithoutAStructStructureDeclaresNoExtensionNames checks a nil body, a
// nil structure and a non-struct structure refuse every extension member.
func TestAnErrorResponseWithoutAStructStructureDeclaresNoExtensionNames(t *testing.T) {
	for _, tc := range []struct {
		name string
		body *Body
	}{
		{"nil body", nil},
		{"nil structure", &Body{MediaType: "application/problem+json"}},
		{"non-struct structure", &Body{MediaType: "application/problem+json", Structure: reflect.TypeFor[[]string]()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			operation := NewOperation[struct{}, struct{}](
				"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
				[]Response{
					{Status: nethttp.StatusNoContent, Description: "No content"},
					{Status: nethttp.StatusConflict, Description: "Conflict", Body: tc.body},
				},
			)
			handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
				return struct{}{}, Fault{
					Status:     nethttp.StatusConflict,
					Type:       "urn:test:conflict",
					Extensions: map[string]any{"anything": "x"},
				}
			})
			recorder, records := serveTypedOperation(t, handler)
			if recorder.Code != nethttp.StatusInternalServerError {
				t.Fatalf("the extension member answered %d, want 500", recorder.Code)
			}
			written := records.at(slog.LevelError)
			if len(written) != 1 {
				t.Fatalf("the operation wrote %d error records, want one: %v", len(written), written)
			}
			mustContain(t, written[0], "anything", "the refused extension member")
			if _, present := problemBodyOf(t, recorder)["anything"]; present {
				t.Errorf("the 500 body carries the extension member: %s", recorder.Body.String())
			}
		})
	}
}

// TestAnUndeclaredExtensionMemberOnAHostShapeIsADefect checks an undeclared extension member
// on a host-declared shape answers 500 with one error record naming the member and the shape.
func TestAnUndeclaredExtensionMemberOnAHostShapeIsADefect(t *testing.T) {
	operation := NewOperation[struct{}, struct{}](
		"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
		closedProblemResponses(),
	)
	handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
		return struct{}{}, Fault{
			Status:     nethttp.StatusConflict,
			Type:       "urn:test:conflict",
			Extensions: map[string]any{"undeclared_member": "x"},
		}
	})
	recorder, records := serveTypedOperation(t, handler)
	if recorder.Code != nethttp.StatusInternalServerError {
		t.Fatalf("an undeclared extension member answered %d, want 500", recorder.Code)
	}
	written := records.at(slog.LevelError)
	if len(written) != 1 {
		t.Fatalf("the operation wrote %d error records, want one: %v", len(written), written)
	}
	mustContain(t, written[0], "the.module.read", "the operation the defect belongs to")
	mustContain(t, written[0], "undeclared_member", "the undeclared extension member")
	mustContain(t, written[0], "closedProblemShape", "the declared structure's type")
	members := problemBodyOf(t, recorder)
	if _, present := members["undeclared_member"]; present {
		t.Errorf("the 500 body carries the undeclared extension member: %v", members)
	}
	if members["status"] != float64(nethttp.StatusInternalServerError) {
		t.Errorf("the 500 body says the status is %v", members["status"])
	}
}

// TestAnUnencodableExtensionMemberOnAHostShapeIsADefect checks a declared extension member
// whose value JSON cannot encode answers 500 with one error record naming the member.
func TestAnUnencodableExtensionMemberOnAHostShapeIsADefect(t *testing.T) {
	operation := NewOperation[struct{}, struct{}](
		"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
		closedProblemResponses(),
	)
	handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
		return struct{}{}, Fault{
			Status:     nethttp.StatusConflict,
			Type:       "urn:test:conflict",
			Extensions: map[string]any{"remaining_quota": make(chan int)},
		}
	})
	recorder, records := serveTypedOperation(t, handler)
	if recorder.Code != nethttp.StatusInternalServerError {
		t.Fatalf("an unencodable extension member answered %d, want 500", recorder.Code)
	}
	written := records.at(slog.LevelError)
	if len(written) != 1 {
		t.Fatalf("the operation wrote %d error records, want one: %v", len(written), written)
	}
	mustContain(t, written[0], "the.module.read", "the operation the defect belongs to")
	mustContain(t, written[0], "remaining_quota", "the unencodable extension member")
	members := problemBodyOf(t, recorder)
	if _, present := members["remaining_quota"]; present {
		t.Errorf("the 500 body carries the extension member: %v", members)
	}
	if members["status"] != float64(nethttp.StatusInternalServerError) {
		t.Errorf("the 500 body says the status is %v", members["status"])
	}
}

// TestATaggedOpenShapeAcceptsUndeclaredExtensionMembers checks a host shape whose blank _
// field is tagged additionalProperties:"true" accepts any non-reserved extension member name.
func TestATaggedOpenShapeAcceptsUndeclaredExtensionMembers(t *testing.T) {
	operation := NewOperation[struct{}, struct{}](
		"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
		[]Response{
			{Status: nethttp.StatusNoContent, Description: "No content"},
			ErrorResponse(ErrorShape{
				MediaType: "application/problem+json",
				Structure: reflect.TypeFor[openProblemShape](),
			}, nethttp.StatusConflict, "Conflict"),
		},
	)
	handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
		return struct{}{}, Fault{
			Status:     nethttp.StatusConflict,
			Type:       "urn:test:conflict",
			Extensions: map[string]any{"anything": "yes"},
		}
	})
	recorder, records := serveTypedOperation(t, handler)
	if recorder.Code != nethttp.StatusConflict {
		t.Fatalf("the fault answered %d, want 409", recorder.Code)
	}
	if got := problemBodyOf(t, recorder)["anything"]; got != "yes" {
		t.Errorf("the extension member is %v, want yes", got)
	}
	if written := records.at(slog.LevelError); len(written) != 0 {
		t.Errorf("the operation wrote error records for an open shape: %v", written)
	}
}

// TestAnUnencodableExtensionMemberOnAnOpenShapeIsADefect checks an open shape still refuses
// a non-reserved member whose value cannot be encoded as JSON.
func TestAnUnencodableExtensionMemberOnAnOpenShapeIsADefect(t *testing.T) {
	operation := NewOperation[struct{}, struct{}](
		"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
		[]Response{
			{Status: nethttp.StatusNoContent, Description: "No content"},
			ProblemResponse(nethttp.StatusConflict, "Conflict"),
		},
	)
	handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
		return struct{}{}, Fault{
			Status:     nethttp.StatusConflict,
			Type:       "urn:test:conflict",
			Extensions: map[string]any{"anything": make(chan int)},
		}
	})
	recorder, records := serveTypedOperation(t, handler)
	if recorder.Code != nethttp.StatusInternalServerError {
		t.Fatalf("an unencodable extension member answered %d, want 500", recorder.Code)
	}
	written := records.at(slog.LevelError)
	if len(written) != 1 {
		t.Fatalf("the operation wrote %d error records, want one: %v", len(written), written)
	}
	mustContain(t, written[0], "anything", "the unencodable extension member")
	if _, present := problemBodyOf(t, recorder)["anything"]; present {
		t.Errorf("the 500 body carries the extension member: %s", recorder.Body.String())
	}
}

// TestADeclaredFaultPanicWritesItsExtensionMember checks a panicked fault on a declared status
// whose shape declares the member writes it without a defect record.
func TestADeclaredFaultPanicWritesItsExtensionMember(t *testing.T) {
	operation := NewOperation[struct{}, struct{}](
		"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
		closedProblemResponses(),
	)
	handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
		panic(Fault{
			Status:     nethttp.StatusConflict,
			Type:       "urn:test:conflict",
			Extensions: map[string]any{"remaining_quota": 3},
		})
	})
	recorder, records := serveTypedOperation(t, handler)
	if recorder.Code != nethttp.StatusConflict {
		t.Fatalf("the panicked fault answered %d, want 409", recorder.Code)
	}
	members := problemBodyOf(t, recorder)
	if members["remaining_quota"] != float64(3) {
		t.Errorf("the extension member is %v, want 3", members["remaining_quota"])
	}
	if written := records.at(slog.LevelError); len(written) != 0 {
		t.Errorf("the recovery layer wrote defect records for a declared member: %v", written)
	}
}

// TestADeclaredFaultPanicWritesExtensionMembersOnTheDefaultShape checks a panicked fault with
// ProblemResponse writes its extension members.
func TestADeclaredFaultPanicWritesExtensionMembersOnTheDefaultShape(t *testing.T) {
	operation := NewOperation[struct{}, struct{}](
		"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
		[]Response{
			{Status: nethttp.StatusNoContent, Description: "No content"},
			ProblemResponse(nethttp.StatusConflict, "Conflict"),
		},
	)
	handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
		panic(Fault{
			Status:     nethttp.StatusConflict,
			Type:       "urn:test:conflict",
			Extensions: map[string]any{"resource": "thing-7"},
		})
	})
	recorder, records := serveTypedOperation(t, handler)
	if recorder.Code != nethttp.StatusConflict {
		t.Fatalf("the panicked fault answered %d, want 409", recorder.Code)
	}
	if got := problemBodyOf(t, recorder)["resource"]; got != "thing-7" {
		t.Errorf("the extension member is %v, want thing-7", got)
	}
	if written := records.at(slog.LevelError); len(written) != 0 {
		t.Errorf("the recovery layer wrote defect records for a declared member: %v", written)
	}
}

// TestAPanickedFaultRefusesUndeclaredAndUnencodableExtensionMembers checks a panicked fault
// whose extension member is undeclared or unencodable takes the recovery defect path.
func TestAPanickedFaultRefusesUndeclaredAndUnencodableExtensionMembers(t *testing.T) {
	for _, tc := range []struct {
		name       string
		extensions map[string]any
		absent     string
	}{
		{"undeclared", map[string]any{"undeclared_member": "x"}, "undeclared_member"},
		{"unencodable", map[string]any{"remaining_quota": make(chan int)}, "remaining_quota"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			operation := NewOperation[struct{}, struct{}](
				"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
				closedProblemResponses(),
			)
			handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
				panic(Fault{
					Status:     nethttp.StatusConflict,
					Type:       "urn:test:conflict",
					Extensions: tc.extensions,
				})
			})
			recorder, records := serveTypedOperation(t, handler)
			if recorder.Code != nethttp.StatusInternalServerError {
				t.Fatalf("the panicked fault answered %d, want 500", recorder.Code)
			}
			written := records.at(slog.LevelError)
			if len(written) != 1 {
				t.Fatalf("the recovery layer wrote %d error records, want one: %v", len(written), written)
			}
			mustContain(t, written[0], "the endpoint's recovery layer caught it", "the defect record")
			mustContain(t, written[0], "endpoint=public", "the endpoint the panic happened on")
			mustContain(t, written[0], "stack=", "the stack of the panic")
			members := problemBodyOf(t, recorder)
			if _, present := members[tc.absent]; present {
				t.Errorf("the 500 body carries the extension member %q: %v", tc.absent, members)
			}
			if members["status"] != float64(nethttp.StatusInternalServerError) {
				t.Errorf("the 500 body says the status is %v", members["status"])
			}
		})
	}
}

// TestAnUndeclaredStatusDropsFaultExtensionMembers checks a fault whose status the operation
// did not declare is answered 500 without its extension members.
func TestAnUndeclaredStatusDropsFaultExtensionMembers(t *testing.T) {
	for _, status := range []int{nethttp.StatusConflict, nethttp.StatusInternalServerError} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			operation := NewOperation[struct{}, struct{}](
				"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
				[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
			)
			handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
				return struct{}{}, Fault{
					Status:     status,
					Type:       "urn:test:undeclared",
					Extensions: map[string]any{"leak": "x"},
				}
			})
			recorder, _ := serveTypedOperation(t, handler)
			if recorder.Code != nethttp.StatusInternalServerError {
				t.Fatalf("an undeclared status answered %d, want 500", recorder.Code)
			}
			members := problemBodyOf(t, recorder)
			if _, present := members["leak"]; present {
				t.Errorf("the 500 body carries the fault's extension member: %v", members)
			}
			if members["status"] != float64(nethttp.StatusInternalServerError) {
				t.Errorf("the 500 body says the status is %v", members["status"])
			}
		})
	}
}

type panickingExtensionValue struct{}

func (panickingExtensionValue) MarshalJSON() ([]byte, error) {
	panic("the extension value panicked while encoding")
}

// TestAPanickingExtensionMarshalerIsADefect checks a value whose MarshalJSON panics follows the
// defect path on returned and panicked faults alike.
func TestAPanickingExtensionMarshalerIsADefect(t *testing.T) {
	for _, mode := range []string{"return", "panic"} {
		t.Run(mode, func(t *testing.T) {
			operation := NewOperation[struct{}, struct{}](
				"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
				[]Response{
					{Status: nethttp.StatusNoContent, Description: "No content"},
					ProblemResponse(nethttp.StatusConflict, "Conflict"),
				},
			)
			handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
				fault := Fault{
					Status:     nethttp.StatusConflict,
					Type:       "urn:test:conflict",
					Extensions: map[string]any{"v": panickingExtensionValue{}},
				}
				if mode == "panic" {
					panic(fault)
				}
				return struct{}{}, fault
			})
			recorder, records, panicked := serveTypedOperationRecovering(t, handler)
			if panicked != nil {
				t.Fatalf("a panicking extension MarshalJSON escaped the request: %v", panicked)
			}
			if recorder.Code != nethttp.StatusInternalServerError {
				t.Fatalf("the defecting extension member answered %d, want 500: %s", recorder.Code, recorder.Body.String())
			}
			written := records.at(slog.LevelError)
			if len(written) != 1 {
				t.Fatalf("the request wrote %d error records, want one: %v", len(written), written)
			}
			if mode == "return" {
				mustContain(t, written[0], "the.module.read", "the operation the defect belongs to")
				mustContain(t, written[0], "v", "the extension member whose encoder panicked")
			}
			if mode == "panic" {
				mustContain(t, written[0], "the endpoint's recovery layer caught it", "the defect record")
				mustContain(t, written[0], "endpoint=public", "the endpoint the panic happened on")
				mustContain(t, written[0], "stack=", "the stack of the panic")
			}
			members := problemBodyOf(t, recorder)
			if _, present := members["v"]; present {
				t.Errorf("the 500 body carries the panicking extension member: %v", members)
			}
			if members["status"] != float64(nethttp.StatusInternalServerError) {
				t.Errorf("the 500 body says the status is %v", members["status"])
			}
		})
	}
}

// TestTheProblemDocumentShapeAcceptsExtensionMembers checks both the value and pointer
// ProblemDocument declarations are open to undeclared extension members.
func TestTheProblemDocumentShapeAcceptsExtensionMembers(t *testing.T) {
	for _, tc := range []struct {
		name      string
		structure reflect.Type
	}{
		{"value", reflect.TypeFor[ProblemDocument]()},
		{"pointer", reflect.TypeFor[*ProblemDocument]()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			operation := NewOperation[struct{}, struct{}](
				"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
				[]Response{
					{Status: nethttp.StatusNoContent, Description: "No content"},
					ErrorResponse(ErrorShape{
						MediaType: "application/problem+json",
						Structure: tc.structure,
					}, nethttp.StatusConflict, "Conflict"),
				},
			)
			handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
				return struct{}{}, Fault{
					Status:     nethttp.StatusConflict,
					Type:       "urn:test:conflict",
					Extensions: map[string]any{"anything": "yes"},
				}
			})
			recorder, records := serveTypedOperation(t, handler)
			if recorder.Code != nethttp.StatusConflict {
				t.Fatalf("the fault answered %d, want 409: %s", recorder.Code, recorder.Body.String())
			}
			if got := problemBodyOf(t, recorder)["anything"]; got != "yes" {
				t.Errorf("the extension member is %v, want yes", got)
			}
			if written := records.at(slog.LevelError); len(written) != 0 {
				t.Errorf("the operation wrote error records for the open ProblemDocument shape: %v", written)
			}
		})
	}
}

type conflictingExtensionLeft struct {
	Shared string
}

type conflictingExtensionRight struct {
	Shared string
}

type conflictingProblemShape struct {
	Type   string `json:"type"`
	Status int    `json:"status"`
	conflictingExtensionLeft
	conflictingExtensionRight
}

// TestASameDepthFieldConflictIsNotDeclared checks two fields at the same depth with the same
// JSON name cancel each other, as encoding/json does, so the name is not declared.
func TestASameDepthFieldConflictIsNotDeclared(t *testing.T) {
	operation := NewOperation[struct{}, struct{}](
		"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
		[]Response{
			{Status: nethttp.StatusNoContent, Description: "No content"},
			ErrorResponse(ErrorShape{
				MediaType: "application/problem+json",
				Structure: reflect.TypeFor[conflictingProblemShape](),
			}, nethttp.StatusConflict, "Conflict"),
		},
	)
	handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
		return struct{}{}, Fault{
			Status:     nethttp.StatusConflict,
			Type:       "urn:test:conflict",
			Extensions: map[string]any{"Shared": "value"},
		}
	})
	recorder, records := serveTypedOperation(t, handler)
	if recorder.Code != nethttp.StatusInternalServerError {
		t.Fatalf("an ambiguous same-depth field answered %d, want 500: %s", recorder.Code, recorder.Body.String())
	}
	written := records.at(slog.LevelError)
	if len(written) != 1 {
		t.Fatalf("the operation wrote %d error records, want one: %v", len(written), written)
	}
	mustContain(t, written[0], "the.module.read", "the operation the defect belongs to")
	mustContain(t, written[0], "Shared", "the ambiguous extension member")
	mustContain(t, written[0], "conflictingProblemShape", "the declared structure's type")
	if _, present := problemBodyOf(t, recorder)["Shared"]; present {
		t.Errorf("the 500 body carries the ambiguous extension member: %v", recorder.Body.String())
	}
}

// TestAJSONIgnoredFieldIsNotDeclared checks a field tagged json:"-" is not a declared extension
// member name.
func TestAJSONIgnoredFieldIsNotDeclared(t *testing.T) {
	for _, name := range []string{"Ignored", "-"} {
		t.Run(name, func(t *testing.T) {
			operation := NewOperation[struct{}, struct{}](
				"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
				closedProblemResponses(),
			)
			handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
				return struct{}{}, Fault{
					Status:     nethttp.StatusConflict,
					Type:       "urn:test:conflict",
					Extensions: map[string]any{name: "value"},
				}
			})
			recorder, records := serveTypedOperation(t, handler)
			if recorder.Code != nethttp.StatusInternalServerError {
				t.Fatalf("the extension member %q answered %d, want 500: %s", name, recorder.Code, recorder.Body.String())
			}
			written := records.at(slog.LevelError)
			if len(written) != 1 {
				t.Fatalf("the operation wrote %d error records, want one: %v", len(written), written)
			}
			mustContain(t, written[0], "the.module.read", "the operation the defect belongs to")
			mustContain(t, written[0], name, "the ignored field name")
			mustContain(t, written[0], "closedProblemShape", "the declared structure's type")
			if _, present := problemBodyOf(t, recorder)[name]; present {
				t.Errorf("the 500 body carries the ignored field name %q: %v", name, recorder.Body.String())
			}
		})
	}
}

// TestACarrierErrorWithAnUndeclaredExtensionMemberOnAHostShapeIsADefect checks a failure that
// carries its problem through Problem() is checked against the closed declared shape too.
func TestACarrierErrorWithAnUndeclaredExtensionMemberOnAHostShapeIsADefect(t *testing.T) {
	operation := NewOperation[struct{}, struct{}](
		"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
		closedProblemResponses(),
	)
	handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
		return struct{}{}, extensionCarrier{problem: Problem{
			Status:     nethttp.StatusConflict,
			Type:       "urn:test:carried",
			Extensions: map[string]any{"undeclared_member": "x"},
		}}
	})
	recorder, records := serveTypedOperation(t, handler)
	if recorder.Code != nethttp.StatusInternalServerError {
		t.Fatalf("a carrier's undeclared extension member answered %d, want 500: %s", recorder.Code, recorder.Body.String())
	}
	written := records.at(slog.LevelError)
	if len(written) != 1 {
		t.Fatalf("the operation wrote %d error records, want one: %v", len(written), written)
	}
	mustContain(t, written[0], "the.module.read", "the operation the defect belongs to")
	mustContain(t, written[0], "undeclared_member", "the undeclared extension member")
	mustContain(t, written[0], "closedProblemShape", "the declared structure's type")
	members := problemBodyOf(t, recorder)
	if _, present := members["undeclared_member"]; present {
		t.Errorf("the 500 body carries the carrier's undeclared extension member: %v", members)
	}
	if members["status"] != float64(nethttp.StatusInternalServerError) {
		t.Errorf("the 500 body says the status is %v", members["status"])
	}
}

func cloneExtensions(extensions map[string]any) map[string]any {
	copied := make(map[string]any, len(extensions))
	for name, value := range extensions {
		copied[name] = value
	}
	return copied
}

// TestExtensionMapsAreNotMutated checks pkg/http never changes a caller's Extensions map while
// writing, checking or dropping its members.
func TestExtensionMapsAreNotMutated(t *testing.T) {
	channel := make(chan int)
	checkUnchanged := func(t *testing.T, extensions, before map[string]any) {
		t.Helper()
		if !reflect.DeepEqual(extensions, before) {
			t.Errorf("the caller's extension map changed to %v, want %v", extensions, before)
		}
	}
	t.Run("direct Fail", func(t *testing.T) {
		extensions := map[string]any{"type": "reserved", "kept": "value", "channel": channel}
		before := cloneExtensions(extensions)
		serveFail(t, Problem{Status: nethttp.StatusConflict, Extensions: extensions})
		checkUnchanged(t, extensions, before)
	})
	t.Run("returned fault on an open shape", func(t *testing.T) {
		extensions := map[string]any{"type": "reserved", "kept": "value", "channel": channel}
		before := cloneExtensions(extensions)
		operation := NewOperation[struct{}, struct{}](
			"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
			[]Response{
				{Status: nethttp.StatusNoContent, Description: "No content"},
				ProblemResponse(nethttp.StatusConflict, "Conflict"),
			},
		)
		handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
			return struct{}{}, Fault{Status: nethttp.StatusConflict, Extensions: extensions}
		})
		serveTypedOperation(t, handler)
		checkUnchanged(t, extensions, before)
	})
	t.Run("returned fault on a closed shape", func(t *testing.T) {
		extensions := map[string]any{"type": "reserved", "undeclared_member": "x"}
		before := cloneExtensions(extensions)
		operation := NewOperation[struct{}, struct{}](
			"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
			closedProblemResponses(),
		)
		handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
			return struct{}{}, Fault{Status: nethttp.StatusConflict, Extensions: extensions}
		})
		serveTypedOperation(t, handler)
		checkUnchanged(t, extensions, before)
	})
	t.Run("returned fault on an undeclared status", func(t *testing.T) {
		extensions := map[string]any{"type": "reserved", "leak": "x"}
		before := cloneExtensions(extensions)
		operation := NewOperation[struct{}, struct{}](
			"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
			[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
		)
		handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
			return struct{}{}, Fault{Status: nethttp.StatusConflict, Extensions: extensions}
		})
		serveTypedOperation(t, handler)
		checkUnchanged(t, extensions, before)
	})
	t.Run("panicked fault on an open shape", func(t *testing.T) {
		extensions := map[string]any{"type": "reserved", "kept": "value", "channel": channel}
		before := cloneExtensions(extensions)
		operation := NewOperation[struct{}, struct{}](
			"the.module.read", nethttp.MethodGet, "/items", "", "", nil,
			[]Response{
				{Status: nethttp.StatusNoContent, Description: "No content"},
				ProblemResponse(nethttp.StatusConflict, "Conflict"),
			},
		)
		handler := operation.Handle(func(context.Context, struct{}) (struct{}, error) {
			panic(Fault{Status: nethttp.StatusConflict, Extensions: extensions})
		})
		serveTypedOperation(t, handler)
		checkUnchanged(t, extensions, before)
	})
}

// TestAnErrorResponderSeesExtensionMembersUntouched checks a delivered ErrorResponder receives
// the extension map exactly as the handler set it.
func TestAnErrorResponderSeesExtensionMembersUntouched(t *testing.T) {
	channel := make(chan int)
	responder := &recordingResponder{}
	logger, _ := newRecordingLogger()
	assembled := assembleFallback(t, responder, logger, func(e Endpoint) {
		e.Route(nethttp.MethodGet, "/items", failWith(Problem{
			Status: nethttp.StatusConflict,
			Extensions: map[string]any{
				"kept":    "value",
				"type":    "reserved name kept for the responder",
				"channel": channel,
			},
		}))
	})
	recorder := serveOnce(assembled, nethttp.MethodGet, "/items")
	if recorder.Code != nethttp.StatusConflict {
		t.Fatalf("the responder answered %d, want 409", recorder.Code)
	}
	got := responder.problem(t, 0).Extensions
	if len(got) != 3 {
		t.Fatalf("the responder got the extensions %v, want the three the handler set", got)
	}
	if got["kept"] != "value" || got["type"] != "reserved name kept for the responder" || got["channel"] != channel {
		t.Errorf("the responder got the extensions %v, want them untouched", got)
	}
}
