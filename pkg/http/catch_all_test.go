package http

import (
	"context"
	"encoding/json"
	nethttp "net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

type catchAllInput struct {
	Target string `path:"target"`
}

type catchAllOutput struct {
	Target string `json:"target"`
}

// TestACatchAllPathIsValidatedAtConstructionDescriptorAndHandle checks that every entry point
// panics on a catch-all segment that is not last, has a name outside letters, digits and
// underscores or starting with a digit, or repeats a path parameter's name, naming the
// operation and the path, and accepts a path ending in *name.
func TestACatchAllPathIsValidatedAtConstructionDescriptorAndHandle(t *testing.T) {
	const operationID = "the.module.files"
	responses := []Response{{Status: nethttp.StatusNoContent, Description: "No content"}}
	builders := []struct {
		name string
		run  func(path string)
	}{
		{
			name: "NewOperation",
			run: func(path string) {
				NewOperation[struct{}, struct{}](operationID, nethttp.MethodGet, path, "", "", nil, responses)
			},
		},
		{
			name: "NewReplyOperation",
			run: func(path string) {
				NewReplyOperation[struct{}](operationID, nethttp.MethodGet, path, "", "", nil, responses)
			},
		},
		{
			name: "Operation.Descriptor",
			run: func(path string) {
				operation := Operation[struct{}, struct{}]{
					ID:        operationID,
					Method:    nethttp.MethodGet,
					Path:      path,
					Responses: responses,
				}
				operation.Descriptor()
			},
		},
		{
			name: "ReplyOperation.Descriptor",
			run: func(path string) {
				operation := ReplyOperation[struct{}]{
					ID:        operationID,
					Method:    nethttp.MethodGet,
					Path:      path,
					Responses: responses,
				}
				operation.Descriptor()
			},
		},
		{
			name: "Operation.Handle",
			run: func(path string) {
				operation := Operation[struct{}, struct{}]{
					ID:        operationID,
					Method:    nethttp.MethodGet,
					Path:      path,
					Responses: responses,
				}
				operation.Handle(func(context.Context, struct{}) (struct{}, error) {
					return struct{}{}, nil
				})
			},
		},
		{
			name: "ReplyOperation.Handle",
			run: func(path string) {
				operation := ReplyOperation[struct{}]{
					ID:        operationID,
					Method:    nethttp.MethodGet,
					Path:      path,
					Responses: responses,
				}
				operation.Handle(func(context.Context, struct{}, *Meta) (Reply, error) {
					return EmptyReply(nethttp.StatusNoContent), nil
				})
			},
		},
	}
	invalidPaths := []struct {
		name string
		path string
	}{
		{"a catch-all before the last segment", "/files/*target/meta"},
		{"a bare catch-all", "/files/*"},
		{"a catch-all whose name is another star", "/files/**"},
		{"a catch-all whose name carries a colon", "/files/*a:b"},
		{"a catch-all whose name starts with a digit", "/files/*1a"},
		{"a catch-all whose name carries a dash", "/files/*a-b"},
		{"a catch-all whose name carries a dot", "/files/*a.b"},
		{"a catch-all repeating a path parameter's name", "/files/:target/*target"},
		{"a catch-all repeating the tenant parameter's name", "/:tenant/files/*tenant"},
	}
	validPaths := []struct {
		name string
		path string
	}{
		{"a trailing catch-all", "/files/*target"},
		{"a catch-all whose name has a digit after the first character", "/files/*target2"},
	}
	for _, builder := range builders {
		for _, invalid := range invalidPaths {
			t.Run(builder.name+"/"+invalid.name, func(t *testing.T) {
				defer func() {
					thrown := recover()
					if thrown == nil {
						t.Fatalf("%s did not panic on the path %q", builder.name, invalid.path)
					}
					message := errString(thrown)
					if !strings.Contains(message, operationID) {
						t.Errorf("the panic reads %q, want it to name the operation %q", message, operationID)
					}
					if !strings.Contains(message, invalid.path) {
						t.Errorf("the panic reads %q, want it to name the path %q", message, invalid.path)
					}
				}()
				builder.run(invalid.path)
			})
		}
		for _, valid := range validPaths {
			t.Run(builder.name+"/"+valid.name, func(t *testing.T) {
				defer func() {
					if thrown := recover(); thrown != nil {
						t.Errorf("%s panicked on the path %q: %v", builder.name, valid.path, thrown)
					}
				}()
				builder.run(valid.path)
			})
		}
	}
}

type catchAllExpectation struct {
	name       string
	path       string
	status     int
	wantTarget string
	wantRuns   int32
}

var catchAllExpectations = []catchAllExpectation{
	{"a multi-segment value", "/files/a/b", nethttp.StatusOK, "a/b", 1},
	{"a percent-encoded slash", "/files/a%2Fb", nethttp.StatusOK, "a/b", 1},
	{"a one-segment value", "/files/report.txt", nethttp.StatusOK, "report.txt", 1},
	{"a segment carrying two dots", "/files/v1..v2/.x", nethttp.StatusOK, "v1..v2/.x", 1},
	{"a prefix without the trailing slash", "/files", nethttp.StatusNotFound, "", 0},
	{"an empty value", "/files/", nethttp.StatusBadRequest, "", 0},
	{"a trailing empty segment", "/files/a/", nethttp.StatusBadRequest, "", 0},
	{"a leading empty segment", "/files//a", nethttp.StatusBadRequest, "", 0},
	{"an empty segment", "/files/a//b", nethttp.StatusBadRequest, "", 0},
	{"a dot segment", "/files/./a", nethttp.StatusBadRequest, "", 0},
	{"a trailing dot-dot segment", "/files/a/..", nethttp.StatusBadRequest, "", 0},
	{"a percent-encoded dot-dot segment", "/files/%2E%2E/a", nethttp.StatusBadRequest, "", 0},
}

// TestAnOperationBindsATrailingCatchAll checks that a simple operation's catch-all path parameter
// receives the remaining path without gin's leading slash and refuses an empty or invalid value.
func TestAnOperationBindsATrailingCatchAll(t *testing.T) {
	var runs atomic.Int32
	operation := NewOperation[catchAllInput, catchAllOutput](
		"the.module.files", nethttp.MethodGet, "/files/*target", "", "", nil,
		[]Response{{Status: nethttp.StatusOK, Description: "The files", Body: &Body{MediaType: "application/json"}}},
	)
	addr, _ := serveRoutes(t, nil, func(e Endpoint) {
		e.Route(operation.Method, operation.Path, operation.Handle(func(_ context.Context, in catchAllInput) (catchAllOutput, error) {
			runs.Add(1)
			return catchAllOutput(in), nil
		}))
	})
	checkCatchAllBinding(t, addr, &runs)
}

// TestAReplyOperationBindsATrailingCatchAll checks that a reply operation's catch-all path
// parameter receives the remaining path without gin's leading slash and refuses an empty or
// invalid value.
func TestAReplyOperationBindsATrailingCatchAll(t *testing.T) {
	var runs atomic.Int32
	operation := NewReplyOperation[catchAllInput](
		"the.module.files.reply", nethttp.MethodGet, "/files/*target", "", "", nil,
		[]Response{{
			Status:      nethttp.StatusOK,
			Description: "The files",
			Body:        &Body{MediaType: "application/json", Structure: reflect.TypeFor[catchAllOutput]()},
		}},
	)
	addr, _ := serveRoutes(t, nil, func(e Endpoint) {
		e.Route(operation.Method, operation.Path, operation.Handle(func(_ context.Context, in catchAllInput, _ *Meta) (Reply, error) {
			runs.Add(1)
			return JSONReply(nethttp.StatusOK, catchAllOutput(in)), nil
		}))
	})
	checkCatchAllBinding(t, addr, &runs)
}

func checkCatchAllBinding(t *testing.T, addr string, runs *atomic.Int32) {
	t.Helper()
	for _, expectation := range catchAllExpectations {
		t.Run(expectation.name, func(t *testing.T) {
			runs.Store(0)
			response, err := getResponse(context.Background(), addr, expectation.path)
			if err != nil {
				t.Fatalf("GET %s failed: %v", expectation.path, err)
			}
			if response.status != expectation.status {
				t.Errorf("GET %s answered %d, want %d", expectation.path, response.status, expectation.status)
			}
			if got := runs.Load(); got != expectation.wantRuns {
				t.Errorf("GET %s ran the handler %d times, want %d", expectation.path, got, expectation.wantRuns)
			}
			if expectation.status != nethttp.StatusOK {
				return
			}
			var got catchAllOutput
			if err := json.Unmarshal([]byte(response.body), &got); err != nil {
				t.Fatalf("GET %s answered a body that is not JSON: %v (%q)", expectation.path, err, response.body)
			}
			if got.Target != expectation.wantTarget {
				t.Errorf("GET %s gave the handler the target %q, want %q", expectation.path, got.Target, expectation.wantTarget)
			}
		})
	}
}
