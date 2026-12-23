package http

import (
	"context"
	nethttp "net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

type int8RangeQueryInput struct {
	Value int8 `query:"value"`
}

type int16RangeQueryInput struct {
	Value int16 `query:"value"`
}

type int32RangeQueryInput struct {
	Value int32 `query:"value"`
}

type int64RangeQueryInput struct {
	Value int64 `query:"value"`
}

type intRangeQueryInput struct {
	Value int `query:"value"`
}

type int8RangePointerQueryInput struct {
	Value *int8 `query:"value"`
}

type int16RangePointerQueryInput struct {
	Value *int16 `query:"value"`
}

type int32RangePointerQueryInput struct {
	Value *int32 `query:"value"`
}

type int64RangePointerQueryInput struct {
	Value *int64 `query:"value"`
}

type int8RangePathInput struct {
	Value int8 `path:"value"`
}

type int32RangePathInput struct {
	Value int32 `path:"value"`
}

type int16RangeHeaderInput struct {
	Value int16 `header:"X-Value"`
}

type int64RangeHeaderInput struct {
	Value int64 `header:"X-Value"`
}

type int8RangeCookieInput struct {
	Value int8 `cookie:"value"`
}

type int16RangeFormInput struct {
	Value int16 `form:"value"`
}

func observedInteger[In any](in In) string {
	value := reflect.ValueOf(in).Field(0)
	if value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return "nil"
		}
		value = value.Elem()
	}
	return strconv.FormatInt(value.Int(), 10)
}

func serveIntegerRange[In any](t *testing.T, source, raw string) (code int, saw string, ran bool, problemType string) {
	t.Helper()
	const (
		operationID = "the.module.integer.range"
		badType     = "urn:test:bad-integer"
	)
	responses := []Response{
		{Status: nethttp.StatusNoContent, Description: "No content"},
		{Status: nethttp.StatusBadRequest, Description: "Bad parameter", ProblemType: badType},
	}
	pattern := "/items"
	method := nethttp.MethodGet
	var declaredRequest *RequestBody
	var makeRequest func() *nethttp.Request
	switch source {
	case "query":
		makeRequest = func() *nethttp.Request {
			return httptest.NewRequest(nethttp.MethodGet, "/items?value="+url.QueryEscape(raw), nil)
		}
	case "path":
		pattern = "/items/:value"
		makeRequest = func() *nethttp.Request {
			return httptest.NewRequest(nethttp.MethodGet, "/items/"+raw, nil)
		}
	case "header":
		makeRequest = func() *nethttp.Request {
			request := httptest.NewRequest(nethttp.MethodGet, "/items", nil)
			request.Header.Set("X-Value", raw)
			return request
		}
	case "cookie":
		makeRequest = func() *nethttp.Request {
			request := httptest.NewRequest(nethttp.MethodGet, "/items", nil)
			request.AddCookie(&nethttp.Cookie{Name: "value", Value: raw})
			return request
		}
	case "form":
		method = nethttp.MethodPost
		declaredRequest = requestBody(requestMediaTypeForm)
		makeRequest = func() *nethttp.Request {
			request := httptest.NewRequest(nethttp.MethodPost, "/items", strings.NewReader("value="+url.QueryEscape(raw)))
			request.Header.Set("Content-Type", requestMediaTypeForm)
			return request
		}
	default:
		t.Fatalf("unknown parameter source %q", source)
		return 0, "", false, ""
	}
	operation := NewOperation[In, struct{}](
		operationID, method, pattern, "", "", declaredRequest, responses,
	)
	handler := operation.Handle(func(_ context.Context, in In) (struct{}, error) {
		ran = true
		saw = observedInteger(in)
		return struct{}{}, nil
	})
	recorder := serve(t, method, pattern, handler, makeRequest())
	if recorder.Code == nethttp.StatusBadRequest {
		if value, ok := problemBodyOf(t, recorder)["type"].(string); ok {
			problemType = value
		}
	}
	return recorder.Code, saw, ran, problemType
}

func queryIntegerRange[In any](t *testing.T, raw string) (int, string, bool, string) {
	return serveIntegerRange[In](t, "query", raw)
}

func pathIntegerRange[In any](t *testing.T, raw string) (int, string, bool, string) {
	return serveIntegerRange[In](t, "path", raw)
}

func headerIntegerRange[In any](t *testing.T, raw string) (int, string, bool, string) {
	return serveIntegerRange[In](t, "header", raw)
}

func cookieIntegerRange[In any](t *testing.T, raw string) (int, string, bool, string) {
	return serveIntegerRange[In](t, "cookie", raw)
}

func formIntegerRange[In any](t *testing.T, raw string) (int, string, bool, string) {
	return serveIntegerRange[In](t, "form", raw)
}

func intRangeBounds() (min, max, below, above string) {
	if strconv.IntSize == 64 {
		return "-9223372036854775808", "9223372036854775807", "-9223372036854775809", "9223372036854775808"
	}
	return "-2147483648", "2147483647", "-2147483649", "2147483648"
}

type integerRangeField struct {
	name  string
	min   string
	max   string
	below string
	above string
	extra []string
	serve func(t *testing.T, raw string) (int, string, bool, string)
}

// TestAnIntegerParameterOutsideItsFieldsRangeIsRefused holds the range rule: the minimum and the
// maximum of each signed integer width bind unchanged, and a value one past either end, or any
// other value the field cannot hold, is refused with 400 and the declared problem type before the
// handler runs, the same answer a non-numeric value gets.
func TestAnIntegerParameterOutsideItsFieldsRangeIsRefused(t *testing.T) {
	const badType = "urn:test:bad-integer"
	intMin, intMax, intBelow, intAbove := intRangeBounds()
	fields := []integerRangeField{
		{"query int8", "-128", "127", "-129", "128", []string{"300"}, queryIntegerRange[int8RangeQueryInput]},
		{"query int16", "-32768", "32767", "-32769", "32768", nil, queryIntegerRange[int16RangeQueryInput]},
		{"query int32", "-2147483648", "2147483647", "-2147483649", "2147483648", nil, queryIntegerRange[int32RangeQueryInput]},
		{"query int64", "-9223372036854775808", "9223372036854775807", "-9223372036854775809", "9223372036854775808", nil, queryIntegerRange[int64RangeQueryInput]},
		{"query int", intMin, intMax, intBelow, intAbove, nil, queryIntegerRange[intRangeQueryInput]},
		{"query *int8", "-128", "127", "-129", "128", nil, queryIntegerRange[int8RangePointerQueryInput]},
		{"query *int16", "-32768", "32767", "-32769", "32768", nil, queryIntegerRange[int16RangePointerQueryInput]},
		{"query *int32", "-2147483648", "2147483647", "-2147483649", "2147483648", nil, queryIntegerRange[int32RangePointerQueryInput]},
		{"query *int64", "-9223372036854775808", "9223372036854775807", "-9223372036854775809", "9223372036854775808", nil, queryIntegerRange[int64RangePointerQueryInput]},
		{"path int8", "-128", "127", "-129", "128", nil, pathIntegerRange[int8RangePathInput]},
		{"path int32", "-2147483648", "2147483647", "-2147483649", "2147483648", nil, pathIntegerRange[int32RangePathInput]},
		{"header int16", "-32768", "32767", "-32769", "32768", nil, headerIntegerRange[int16RangeHeaderInput]},
		{"header int64", "-9223372036854775808", "9223372036854775807", "-9223372036854775809", "9223372036854775808", nil, headerIntegerRange[int64RangeHeaderInput]},
		{"cookie int8", "-128", "127", "-129", "128", nil, cookieIntegerRange[int8RangeCookieInput]},
		{"form int16", "-32768", "32767", "-32769", "32768", nil, formIntegerRange[int16RangeFormInput]},
	}
	for _, field := range fields {
		t.Run(field.name, func(t *testing.T) {
			for _, raw := range []string{field.min, field.max} {
				code, saw, ran, _ := field.serve(t, raw)
				if code != nethttp.StatusNoContent {
					t.Errorf("%s answered %d, want 204", raw, code)
				}
				if !ran {
					t.Errorf("%s: the handler did not run", raw)
				}
				if saw != raw {
					t.Errorf("%s: the handler saw %q, want %q", raw, saw, raw)
				}
			}
			for _, raw := range append([]string{field.below, field.above}, field.extra...) {
				code, saw, ran, problemType := field.serve(t, raw)
				if code != nethttp.StatusBadRequest {
					t.Errorf("%s answered %d, want 400 (the handler saw %q)", raw, code, saw)
				}
				if ran {
					t.Errorf("%s: the handler ran with %q", raw, saw)
				}
				if problemType != badType {
					t.Errorf("%s: the problem type = %q, want %q", raw, problemType, badType)
				}
			}
		})
	}
}
