package http

import (
	"context"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

type parameterDefaultInput struct {
	N       int    `query:"n" default:"20"`
	Small   int8   `query:"small" default:"-128"`
	Flag    bool   `query:"flag" default:"t"`
	Name    string `query:"name" default:"anon"`
	Count   *int64 `query:"count" default:"7"`
	Enabled *bool  `query:"enabled" default:"true"`
	Header  string `header:"X-Name" default:"header-default"`
	Limit   int    `header:"X-Limit" default:"20"`
	Cookie  string `cookie:"token" default:"cookie-token"`
	TTL     int    `cookie:"ttl" default:"20"`
}

type parameterDefaultObservation struct {
	N              int
	Small          int8
	Flag           bool
	Name           string
	Count          int64
	CountPresent   bool
	Enabled        bool
	EnabledPresent bool
	Header         string
	Limit          int
	Cookie         string
	TTL            int
}

func observeParameterDefaults(in parameterDefaultInput) parameterDefaultObservation {
	observed := parameterDefaultObservation{
		N:      in.N,
		Small:  in.Small,
		Flag:   in.Flag,
		Name:   in.Name,
		Header: in.Header,
		Limit:  in.Limit,
		Cookie: in.Cookie,
		TTL:    in.TTL,
	}
	if in.Count != nil {
		observed.Count = *in.Count
		observed.CountPresent = true
	}
	if in.Enabled != nil {
		observed.Enabled = *in.Enabled
		observed.EnabledPresent = true
	}
	return observed
}

func serveParameterDefaults(
	t *testing.T,
	form, target string,
	headers map[string]string,
	cookies []*nethttp.Cookie,
) (*httptest.ResponseRecorder, parameterDefaultObservation) {
	t.Helper()
	const (
		operationID = "the.module.defaults"
		badType     = "urn:test:bad-parameter"
	)
	responses := []Response{
		{Status: nethttp.StatusNoContent, Description: "No content"},
		{Status: nethttp.StatusBadRequest, Description: "Bad parameter", ProblemType: badType},
	}
	var observed parameterDefaultObservation
	var handler gin.HandlerFunc
	switch form {
	case "Operation":
		operation := NewOperation[parameterDefaultInput, struct{}](
			operationID, nethttp.MethodGet, "/items", "", "", nil, responses,
		)
		handler = operation.Handle(func(_ context.Context, in parameterDefaultInput) (struct{}, error) {
			observed = observeParameterDefaults(in)
			return struct{}{}, nil
		})
	case "ReplyOperation":
		operation := NewReplyOperation[parameterDefaultInput](
			operationID, nethttp.MethodGet, "/items", "", "", nil, responses,
		)
		handler = operation.Handle(func(_ context.Context, in parameterDefaultInput, _ *Meta) (Reply, error) {
			observed = observeParameterDefaults(in)
			return EmptyReply(nethttp.StatusNoContent), nil
		})
	default:
		t.Fatalf("unknown operation form %q", form)
	}
	request := httptest.NewRequest(nethttp.MethodGet, "/items"+target, nil)
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	for _, cookie := range cookies {
		request.AddCookie(cookie)
	}
	recorder := serve(t, nethttp.MethodGet, "/items", handler, request)
	return recorder, observed
}

// TestAParameterDefaultIsAppliedWhenTheRequestLeavesTheParameterOut holds the binding rule for
// a parameter's default tag: an absent query, header or cookie field takes the tag's value on
// both operation forms, an empty non-string query or header is absent, a string query keeps an
// explicit empty value, and a present value wins.
func TestAParameterDefaultIsAppliedWhenTheRequestLeavesTheParameterOut(t *testing.T) {
	defaults := parameterDefaultObservation{
		N:              20,
		Small:          -128,
		Flag:           true,
		Name:           "anon",
		Count:          7,
		CountPresent:   true,
		Enabled:        true,
		EnabledPresent: true,
		Header:         "header-default",
		Limit:          20,
		Cookie:         "cookie-token",
		TTL:            20,
	}
	emptyName := defaults
	emptyName.Name = ""
	cases := []struct {
		name    string
		target  string
		headers map[string]string
		cookies []*nethttp.Cookie
		want    parameterDefaultObservation
	}{
		{name: "absent", want: defaults},
		{
			name:   "empty query values",
			target: "?n=&small=&flag=&name=&count=&enabled=",
			want:   emptyName,
		},
		{
			name:    "empty headers",
			headers: map[string]string{"X-Name": "", "X-Limit": ""},
			want:    defaults,
		},
		{
			name:    "explicit values win",
			target:  "?n=0&small=127&flag=false&name=given&count=0&enabled=false",
			headers: map[string]string{"X-Name": "given", "X-Limit": "0"},
			cookies: []*nethttp.Cookie{{Name: "token", Value: "given"}, {Name: "ttl", Value: "0"}},
			want: parameterDefaultObservation{
				N:              0,
				Small:          127,
				Flag:           false,
				Name:           "given",
				Count:          0,
				CountPresent:   true,
				Enabled:        false,
				EnabledPresent: true,
				Header:         "given",
				Limit:          0,
				Cookie:         "given",
				TTL:            0,
			},
		},
	}
	for _, form := range []string{"Operation", "ReplyOperation"} {
		t.Run(form, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					recorder, observed := serveParameterDefaults(t, form, tc.target, tc.headers, tc.cookies)
					if recorder.Code != nethttp.StatusNoContent {
						t.Fatalf("the request answered %d, want %d: %s",
							recorder.Code, nethttp.StatusNoContent, recorder.Body.String())
					}
					if observed != tc.want {
						t.Errorf("the handler observed %+v, want %+v", observed, tc.want)
					}
				})
			}
		})
	}
}

type parameterDefaultPointerInput struct {
	N *int64 `query:"n" default:"7"`
}

// TestAParameterDefaultPointerIsFreshPerRequest holds the pointer query rule: an absent pointer
// field points to a newly allocated value holding the default on every request, so a handler
// that writes through the pointer does not change what a later request sees.
func TestAParameterDefaultPointerIsFreshPerRequest(t *testing.T) {
	const operationID = "the.module.defaults.fresh"
	responses := []Response{{Status: nethttp.StatusNoContent, Description: "No content"}}
	for _, form := range []string{"Operation", "ReplyOperation"} {
		t.Run(form, func(t *testing.T) {
			var seen []*int64
			var read []int64
			handle := func(in parameterDefaultPointerInput) {
				seen = append(seen, in.N)
				if in.N == nil {
					read = append(read, -1)
					return
				}
				read = append(read, *in.N)
				*in.N = 99
			}
			var handler gin.HandlerFunc
			switch form {
			case "Operation":
				operation := NewOperation[parameterDefaultPointerInput, struct{}](
					operationID, nethttp.MethodGet, "/items", "", "", nil, responses,
				)
				handler = operation.Handle(func(_ context.Context, in parameterDefaultPointerInput) (struct{}, error) {
					handle(in)
					return struct{}{}, nil
				})
			case "ReplyOperation":
				operation := NewReplyOperation[parameterDefaultPointerInput](
					operationID, nethttp.MethodGet, "/items", "", "", nil, responses,
				)
				handler = operation.Handle(func(_ context.Context, in parameterDefaultPointerInput, _ *Meta) (Reply, error) {
					handle(in)
					return EmptyReply(nethttp.StatusNoContent), nil
				})
			}
			for range 2 {
				recorder := serve(t, nethttp.MethodGet, "/items", handler,
					httptest.NewRequest(nethttp.MethodGet, "/items", nil))
				if recorder.Code != nethttp.StatusNoContent {
					t.Fatalf("the request answered %d, want %d: %s",
						recorder.Code, nethttp.StatusNoContent, recorder.Body.String())
				}
			}
			if len(seen) != 2 {
				t.Fatalf("the handler ran %d times, want 2", len(seen))
			}
			if seen[0] == nil || seen[1] == nil {
				t.Fatalf("the handler observed nil pointers, want a default on both requests")
			}
			if read[0] != 7 || read[1] != 7 {
				t.Errorf("the handler read %v, want 7 on both requests", read)
			}
			if seen[0] == seen[1] {
				t.Errorf("the two requests shared one default pointer")
			}
		})
	}
}

type defaultOutOfRangeInt8 struct {
	Count int8 `query:"n" default:"300"`
}

type defaultFractionInt struct {
	Total int `query:"limit" default:"1.5"`
}

type defaultEmptyInt struct {
	Limit int `query:"limit" default:""`
}

type defaultBadBool struct {
	Enabled bool `query:"flag" default:"yes"`
}

type defaultPointerInt8Range struct {
	Count *int8 `query:"n" default:"128"`
}

type defaultPathToken struct {
	Identifier string `path:"token" default:"abc"`
}

type defaultCatchAll struct {
	Remainder string `path:"target" default:"abc"`
}

type defaultRequiredQuery struct {
	Size int `query:"limit" default:"20" required:"true"`
}

type defaultRequiredHeader struct {
	Size int `header:"X-Limit" default:"20" required:"true"`
}

type defaultStringSlice struct {
	Labels []string `query:"names" default:"[a,b]"`
}

type defaultIntSlice struct {
	Values []int64 `query:"counts" default:"1,2"`
}

func assertParameterDefaultRefused[In any](t *testing.T, path, field string) {
	t.Helper()
	const operationID = "the.module.defaults.refused"
	responses := []Response{{Status: nethttp.StatusNoContent, Description: "No content"}}
	operation := Operation[In, struct{}]{
		ID:        operationID,
		Method:    nethttp.MethodGet,
		Path:      path,
		Responses: responses,
	}
	reply := ReplyOperation[In]{
		ID:        operationID,
		Method:    nethttp.MethodGet,
		Path:      path,
		Responses: responses,
	}
	entryPoints := []struct {
		name string
		run  func()
	}{
		{
			name: "NewOperation",
			run: func() {
				NewOperation[In, struct{}](operationID, nethttp.MethodGet, path, "", "", nil, responses)
			},
		},
		{
			name: "NewReplyOperation",
			run: func() {
				NewReplyOperation[In](operationID, nethttp.MethodGet, path, "", "", nil, responses)
			},
		},
		{name: "Operation.Descriptor", run: func() { operation.Descriptor() }},
		{
			name: "Operation.Handle",
			run: func() {
				operation.Handle(func(context.Context, In) (struct{}, error) { return struct{}{}, nil })
			},
		},
		{name: "ReplyOperation.Descriptor", run: func() { reply.Descriptor() }},
		{
			name: "ReplyOperation.Handle",
			run: func() {
				reply.Handle(func(context.Context, In, *Meta) (Reply, error) {
					return EmptyReply(nethttp.StatusNoContent), nil
				})
			},
		},
	}
	for _, entry := range entryPoints {
		t.Run(entry.name, func(t *testing.T) {
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Fatalf("%s did not panic", entry.name)
				}
				message, ok := recovered.(string)
				if !ok {
					t.Fatalf("%s panicked with %v (%T), want a string message", entry.name, recovered, recovered)
				}
				if !strings.Contains(message, operationID) {
					t.Errorf("the panic message %q does not name the operation %q", message, operationID)
				}
				if !strings.Contains(message, field) {
					t.Errorf("the panic message %q does not name the Go field %q", message, field)
				}
			}()
			entry.run()
		})
	}
}

// TestAParameterDefaultBindingCannotHonourIsRefused holds the declaration refusals: every entry
// point panics on a default binding cannot honour, naming the operation ID and the Go field,
// while an accepted default is not refused.
func TestAParameterDefaultBindingCannotHonourIsRefused(t *testing.T) {
	cases := []struct {
		name string
		run  func(*testing.T)
	}{
		{name: "int8 out of range", run: func(t *testing.T) {
			assertParameterDefaultRefused[defaultOutOfRangeInt8](t, "/items", "Count")
		}},
		{name: "int fraction", run: func(t *testing.T) {
			assertParameterDefaultRefused[defaultFractionInt](t, "/items", "Total")
		}},
		{name: "int empty", run: func(t *testing.T) {
			assertParameterDefaultRefused[defaultEmptyInt](t, "/items", "Limit")
		}},
		{name: "bool not a boolean", run: func(t *testing.T) {
			assertParameterDefaultRefused[defaultBadBool](t, "/items", "Enabled")
		}},
		{name: "pointer int8 out of range", run: func(t *testing.T) {
			assertParameterDefaultRefused[defaultPointerInt8Range](t, "/items", "Count")
		}},
		{name: "path parameter", run: func(t *testing.T) {
			assertParameterDefaultRefused[defaultPathToken](t, "/items/:token", "Identifier")
		}},
		{name: "catch-all path parameter", run: func(t *testing.T) {
			assertParameterDefaultRefused[defaultCatchAll](t, "/items/*target", "Remainder")
		}},
		{name: "required query parameter", run: func(t *testing.T) {
			assertParameterDefaultRefused[defaultRequiredQuery](t, "/items", "Size")
		}},
		{name: "required header parameter", run: func(t *testing.T) {
			assertParameterDefaultRefused[defaultRequiredHeader](t, "/items", "Size")
		}},
		{name: "string slice", run: func(t *testing.T) {
			assertParameterDefaultRefused[defaultStringSlice](t, "/items", "Labels")
		}},
		{name: "int slice", run: func(t *testing.T) {
			assertParameterDefaultRefused[defaultIntSlice](t, "/items", "Values")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, tc.run)
	}
}

type parameterDefaultAccepted struct {
	Low     int8   `query:"low" default:"-128"`
	High    int8   `query:"high" default:"127"`
	Text    string `query:"text" default:""`
	Flag    bool   `query:"flag" default:"1"`
	Count   *int64 `query:"count" default:"7"`
	Enabled *bool  `query:"enabled" default:"true"`
}

// TestAnAcceptedParameterDefaultIsNotRefused checks that accepted defaults are admitted by
// every entry point.
func TestAnAcceptedParameterDefaultIsNotRefused(t *testing.T) {
	const operationID = "the.module.defaults.accepted"
	responses := []Response{{Status: nethttp.StatusNoContent, Description: "No content"}}
	check := func(name string, run func()) {
		t.Helper()
		defer func() {
			if recovered := recover(); recovered != nil {
				t.Errorf("%s panicked on an accepted default: %v", name, recovered)
			}
		}()
		run()
	}
	check("NewOperation", func() {
		NewOperation[parameterDefaultAccepted, struct{}](operationID, nethttp.MethodGet, "/items", "", "", nil, responses)
	})
	check("NewReplyOperation", func() {
		NewReplyOperation[parameterDefaultAccepted](operationID, nethttp.MethodGet, "/items", "", "", nil, responses)
	})
	operation := Operation[parameterDefaultAccepted, struct{}]{
		ID:        operationID,
		Method:    nethttp.MethodGet,
		Path:      "/items",
		Responses: responses,
	}
	check("Operation.Descriptor", func() { operation.Descriptor() })
	check("Operation.Handle", func() {
		operation.Handle(func(context.Context, parameterDefaultAccepted) (struct{}, error) { return struct{}{}, nil })
	})
	reply := ReplyOperation[parameterDefaultAccepted]{
		ID:        operationID,
		Method:    nethttp.MethodGet,
		Path:      "/items",
		Responses: responses,
	}
	check("ReplyOperation.Descriptor", func() { reply.Descriptor() })
	check("ReplyOperation.Handle", func() {
		reply.Handle(func(context.Context, parameterDefaultAccepted, *Meta) (Reply, error) {
			return EmptyReply(nethttp.StatusNoContent), nil
		})
	})
}
