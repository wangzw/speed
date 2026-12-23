package http

import (
	"context"
	"fmt"
	nethttp "net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

const badRequiredParameterType = "urn:test:bad-required-parameter"

type requiredParameterInput struct {
	QueryText  string   `query:"q" required:"true"`
	Count      int      `query:"n" required:"true"`
	Flag       bool     `query:"flag" required:"true"`
	Tags       []string `query:"tags" required:"true"`
	IDs        []int64  `query:"ids" required:"true"`
	HeaderText string   `header:"X-Text" required:"true"`
	HeaderInt  int      `header:"X-Int" required:"true"`
	CookieText string   `cookie:"ctext" required:"true"`
	CookieInt  int      `cookie:"cint" required:"true"`
	Optional   int      `query:"opt"`
	Explicit   int      `query:"explicit" required:"false"`
}

type requiredParameterObservation struct {
	ran bool
	in  requiredParameterInput
}

func baseRequiredParameterInput() requiredParameterInput {
	return requiredParameterInput{
		QueryText:  "text",
		Count:      7,
		Flag:       true,
		Tags:       []string{"a", "b"},
		IDs:        []int64{1, 2},
		HeaderText: "text",
		HeaderInt:  7,
		CookieText: "text",
		CookieInt:  7,
	}
}

func baseRequiredParameters() (url.Values, map[string]string, map[string]string) {
	return url.Values{
		"q":    {"text"},
		"n":    {"7"},
		"flag": {"true"},
		"tags": {"a", "b"},
		"ids":  {"1", "2"},
	}, map[string]string{
		"X-Text": "text",
		"X-Int":  "7",
	}, map[string]string{
		"ctext": "text",
		"cint":  "7",
	}
}

func requiredParameterRequest(t *testing.T, query url.Values, headers, cookies map[string]string) *nethttp.Request {
	t.Helper()
	target := "/items"
	if encoded := query.Encode(); encoded != "" {
		target += "?" + encoded
	}
	request := httptest.NewRequest(nethttp.MethodGet, target, nil)
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	if len(cookies) > 0 {
		names := make([]string, 0, len(cookies))
		for name := range cookies {
			names = append(names, name)
		}
		sort.Strings(names)
		parts := make([]string, 0, len(names))
		for _, name := range names {
			parts = append(parts, name+"="+cookies[name])
		}
		request.Header.Set("Cookie", strings.Join(parts, "; "))
	}
	return request
}

func serveRequiredParameters(t *testing.T, replyOperation, declareBadRequest bool,
	request *nethttp.Request,
) (*httptest.ResponseRecorder, requiredParameterObservation) {
	t.Helper()
	responses := []Response{{Status: nethttp.StatusNoContent, Description: "No content"}}
	if declareBadRequest {
		responses = append(responses, Response{
			Status:      nethttp.StatusBadRequest,
			Description: "Bad parameter",
			ProblemType: badRequiredParameterType,
		})
	}
	var observation requiredParameterObservation
	var handler gin.HandlerFunc
	if replyOperation {
		operation := NewReplyOperation[requiredParameterInput](
			"the.module.required", nethttp.MethodGet, "/items", "", "", nil, responses,
		)
		handler = operation.Handle(func(_ context.Context, in requiredParameterInput, _ *Meta) (Reply, error) {
			observation.ran = true
			observation.in = in
			return EmptyReply(nethttp.StatusNoContent), nil
		})
	} else {
		operation := NewOperation[requiredParameterInput, struct{}](
			"the.module.required", nethttp.MethodGet, "/items", "", "", nil, responses,
		)
		handler = operation.Handle(func(_ context.Context, in requiredParameterInput) (struct{}, error) {
			observation.ran = true
			observation.in = in
			return struct{}{}, nil
		})
	}
	return serve(t, nethttp.MethodGet, "/items", handler, request), observation
}

func assertSameRefusal(t *testing.T, got, want *httptest.ResponseRecorder) {
	t.Helper()
	if got.Code != want.Code {
		t.Fatalf("the refused request answered %d, want %d as the malformed value; body %q",
			got.Code, want.Code, got.Body.String())
	}
	gotBody, wantBody := problemBodyOf(t, got), problemBodyOf(t, want)
	if !reflect.DeepEqual(gotBody, wantBody) {
		t.Errorf("the refusal body is %v, want %v (the malformed value's answer)", gotBody, wantBody)
	}
}

// TestARequiredParameterLeftOutIsRefused holds the rule: a query, header or cookie
// parameter tagged required:"true" that the request leaves out is refused with the
// same 400 answer a malformed value gets, and the handler does not run; an empty
// string query, string array query or string cookie is present and binds the empty
// value, and optional parameters left out still bind the zero value.
func TestARequiredParameterLeftOutIsRefused(t *testing.T) {
	refused := []struct {
		name   string
		mutate func(query url.Values, headers, cookies map[string]string)
	}{
		{"query string absent", func(q url.Values, _ map[string]string, _ map[string]string) { q.Del("q") }},
		{"query int absent", func(q url.Values, _ map[string]string, _ map[string]string) { q.Del("n") }},
		{"query bool absent", func(q url.Values, _ map[string]string, _ map[string]string) { q.Del("flag") }},
		{"query string slice absent", func(q url.Values, _ map[string]string, _ map[string]string) { q.Del("tags") }},
		{"query int slice absent", func(q url.Values, _ map[string]string, _ map[string]string) { q.Del("ids") }},
		{"header string absent", func(_ url.Values, h, _ map[string]string) { delete(h, "X-Text") }},
		{"header int absent", func(_ url.Values, h, _ map[string]string) { delete(h, "X-Int") }},
		{"cookie string absent", func(_ url.Values, _ map[string]string, c map[string]string) { delete(c, "ctext") }},
		{"cookie int absent", func(_ url.Values, _ map[string]string, c map[string]string) { delete(c, "cint") }},
		{"query int empty", func(q url.Values, _ map[string]string, _ map[string]string) { q.Set("n", "") }},
		{"query bool empty", func(q url.Values, _ map[string]string, _ map[string]string) { q.Set("flag", "") }},
		{"query int slice empty", func(q url.Values, _ map[string]string, _ map[string]string) { q.Set("ids", "") }},
		{"header string empty", func(_ url.Values, h, _ map[string]string) { h["X-Text"] = "" }},
		{"header int empty", func(_ url.Values, h, _ map[string]string) { h["X-Int"] = "" }},
	}
	present := []struct {
		name   string
		mutate func(query url.Values, headers, cookies map[string]string)
		want   requiredParameterInput
	}{
		{
			name:   "query string empty",
			mutate: func(q url.Values, _ map[string]string, _ map[string]string) { q.Set("q", "") },
			want: func() requiredParameterInput {
				want := baseRequiredParameterInput()
				want.QueryText = ""
				return want
			}(),
		},
		{
			name:   "query string slice empty",
			mutate: func(q url.Values, _ map[string]string, _ map[string]string) { q.Set("tags", "") },
			want: func() requiredParameterInput {
				want := baseRequiredParameterInput()
				want.Tags = []string{""}
				return want
			}(),
		},
		{
			name:   "cookie string empty",
			mutate: func(_ url.Values, _ map[string]string, c map[string]string) { c["ctext"] = "" },
			want: func() requiredParameterInput {
				want := baseRequiredParameterInput()
				want.CookieText = ""
				return want
			}(),
		},
		{
			name:   "optional and required false absent",
			mutate: func(_ url.Values, _ map[string]string, _ map[string]string) {},
			want:   baseRequiredParameterInput(),
		},
	}
	for _, replyOperation := range []bool{false, true} {
		for _, declareBadRequest := range []bool{true, false} {
			form := "Operation"
			if replyOperation {
				form = "ReplyOperation"
			}
			t.Run(fmt.Sprintf("%s/declared400=%t", form, declareBadRequest), func(t *testing.T) {
				malformedQuery, malformedHeaders, malformedCookies := baseRequiredParameters()
				malformedQuery.Set("n", "x")
				malformed, malformedObservation := serveRequiredParameters(t, replyOperation, declareBadRequest,
					requiredParameterRequest(t, malformedQuery, malformedHeaders, malformedCookies))
				if malformed.Code != nethttp.StatusBadRequest {
					t.Fatalf("the malformed value answered %d, want 400", malformed.Code)
				}
				if malformedObservation.ran {
					t.Fatal("the handler ran for the malformed value")
				}
				wantType := "about:blank"
				if declareBadRequest {
					wantType = badRequiredParameterType
				}
				if got := problemBodyOf(t, malformed)["type"]; got != wantType {
					t.Errorf("the malformed value's problem type is %v, want %s", got, wantType)
				}
				for _, tc := range refused {
					t.Run(tc.name, func(t *testing.T) {
						query, headers, cookies := baseRequiredParameters()
						tc.mutate(query, headers, cookies)
						recorder, observation := serveRequiredParameters(t, replyOperation, declareBadRequest,
							requiredParameterRequest(t, query, headers, cookies))
						assertSameRefusal(t, recorder, malformed)
						if observation.ran {
							t.Error("the handler ran for a request that left out a required parameter")
						}
					})
				}
				for _, tc := range present {
					t.Run(tc.name, func(t *testing.T) {
						query, headers, cookies := baseRequiredParameters()
						tc.mutate(query, headers, cookies)
						recorder, observation := serveRequiredParameters(t, replyOperation, declareBadRequest,
							requiredParameterRequest(t, query, headers, cookies))
						if recorder.Code != nethttp.StatusNoContent {
							t.Fatalf("the request answered %d, want 204; body %q", recorder.Code, recorder.Body.String())
						}
						if !observation.ran {
							t.Fatal("the handler did not run")
						}
						if !reflect.DeepEqual(observation.in, tc.want) {
							t.Errorf("the handler saw %+v, want %+v", observation.in, tc.want)
						}
					})
				}
			})
		}
	}
}
