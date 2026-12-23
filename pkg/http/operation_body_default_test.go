package http

import (
	"context"
	"errors"
	"mime/multipart"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type formDefaultsInput struct {
	Limit int    `form:"limit" default:"20"`
	Small int8   `form:"small" default:"-128"`
	Flag  bool   `form:"flag" default:"t"`
	Name  string `form:"name" default:"anon"`
	Note  string `form:"note" default:""`
}

func urlencodedRequest(body string) *nethttp.Request {
	request := httptest.NewRequest(nethttp.MethodPost, "/items", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return request
}

func multipartDefaultsRequest(t *testing.T, build func(*multipart.Writer)) *nethttp.Request {
	t.Helper()
	body, contentType := multipartBody(t, build)
	request := httptest.NewRequest(nethttp.MethodPost, "/items", body)
	request.Header.Set("Content-Type", contentType)
	return request
}

func serveFormDefaults(t *testing.T, reply bool, mediaType string, request *nethttp.Request) (int, formDefaultsInput, bool) {
	t.Helper()
	var (
		seen formDefaultsInput
		ran  bool
	)
	responses := []Response{{Status: nethttp.StatusNoContent, Description: "No content"}}
	if reply {
		operation := NewReplyOperation[formDefaultsInput](
			"the.module.form.defaults", nethttp.MethodPost, "/items", "", "",
			requestBody(mediaType), responses,
		)
		handler := operation.Handle(func(_ context.Context, in formDefaultsInput, _ *Meta) (Reply, error) {
			seen, ran = in, true
			return EmptyReply(nethttp.StatusNoContent), nil
		})
		recorder := serve(t, nethttp.MethodPost, "/items", handler, request)
		return recorder.Code, seen, ran
	}
	operation := NewOperation[formDefaultsInput, struct{}](
		"the.module.form.defaults", nethttp.MethodPost, "/items", "", "",
		requestBody(mediaType), responses,
	)
	handler := operation.Handle(func(_ context.Context, in formDefaultsInput) (struct{}, error) {
		seen, ran = in, true
		return struct{}{}, nil
	})
	recorder := serve(t, nethttp.MethodPost, "/items", handler, request)
	return recorder.Code, seen, ran
}

// TestAFormFieldDefaultIsAppliedWhenTheBodyLeavesItsKeyOut checks form binding on urlencoded and
// multipart bodies: an omitted key takes the field's default, a present key (empty included) wins,
// and an empty value on a non-string field is still a 400.
func TestAFormFieldDefaultIsAppliedWhenTheBodyLeavesItsKeyOut(t *testing.T) {
	defaults := formDefaultsInput{Limit: 20, Small: -128, Flag: true, Name: "anon"}
	cases := []struct {
		name       string
		mediaType  string
		request    func(t *testing.T) *nethttp.Request
		wantStatus int
		want       formDefaultsInput
	}{
		{
			name:       "urlencoded empty body",
			mediaType:  requestMediaTypeForm,
			request:    func(*testing.T) *nethttp.Request { return urlencodedRequest("") },
			wantStatus: nethttp.StatusNoContent,
			want:       defaults,
		},
		{
			name:       "urlencoded body without most keys",
			mediaType:  requestMediaTypeForm,
			request:    func(*testing.T) *nethttp.Request { return urlencodedRequest("name=bob") },
			wantStatus: nethttp.StatusNoContent,
			want:       formDefaultsInput{Limit: 20, Small: -128, Flag: true, Name: "bob"},
		},
		{
			name:      "urlencoded explicit values",
			mediaType: requestMediaTypeForm,
			request: func(*testing.T) *nethttp.Request {
				return urlencodedRequest("limit=0&small=5&flag=false&name=bob")
			},
			wantStatus: nethttp.StatusNoContent,
			want:       formDefaultsInput{Limit: 0, Small: 5, Flag: false, Name: "bob"},
		},
		{
			name:      "urlencoded empty value for a string field",
			mediaType: requestMediaTypeForm,
			request: func(*testing.T) *nethttp.Request {
				return urlencodedRequest("name=")
			},
			wantStatus: nethttp.StatusNoContent,
			want:       formDefaultsInput{Limit: 20, Small: -128, Flag: true, Name: ""},
		},
		{
			name:       "urlencoded empty value for a non-string field",
			mediaType:  requestMediaTypeForm,
			request:    func(*testing.T) *nethttp.Request { return urlencodedRequest("limit=") },
			wantStatus: nethttp.StatusBadRequest,
		},
		{
			name:      "multipart body with no part",
			mediaType: requestMediaTypeMultipart,
			request: func(t *testing.T) *nethttp.Request {
				return multipartDefaultsRequest(t, func(*multipart.Writer) {})
			},
			wantStatus: nethttp.StatusNoContent,
			want:       defaults,
		},
		{
			name:      "multipart body without most keys",
			mediaType: requestMediaTypeMultipart,
			request: func(t *testing.T) *nethttp.Request {
				return multipartDefaultsRequest(t, func(writer *multipart.Writer) {
					if err := writer.WriteField("name", "bob"); err != nil {
						t.Fatalf("writing the form field: %v", err)
					}
				})
			},
			wantStatus: nethttp.StatusNoContent,
			want:       formDefaultsInput{Limit: 20, Small: -128, Flag: true, Name: "bob"},
		},
		{
			name:      "multipart explicit values",
			mediaType: requestMediaTypeMultipart,
			request: func(t *testing.T) *nethttp.Request {
				return multipartDefaultsRequest(t, func(writer *multipart.Writer) {
					for _, pair := range [][2]string{{"limit", "0"}, {"small", "5"}, {"flag", "false"}, {"name", "bob"}} {
						if err := writer.WriteField(pair[0], pair[1]); err != nil {
							t.Fatalf("writing the form field: %v", err)
						}
					}
				})
			},
			wantStatus: nethttp.StatusNoContent,
			want:       formDefaultsInput{Limit: 0, Small: 5, Flag: false, Name: "bob"},
		},
		{
			name:      "multipart empty value for a string field",
			mediaType: requestMediaTypeMultipart,
			request: func(t *testing.T) *nethttp.Request {
				return multipartDefaultsRequest(t, func(writer *multipart.Writer) {
					if err := writer.WriteField("name", ""); err != nil {
						t.Fatalf("writing the form field: %v", err)
					}
				})
			},
			wantStatus: nethttp.StatusNoContent,
			want:       formDefaultsInput{Limit: 20, Small: -128, Flag: true, Name: ""},
		},
		{
			name:      "multipart empty value for a non-string field",
			mediaType: requestMediaTypeMultipart,
			request: func(t *testing.T) *nethttp.Request {
				return multipartDefaultsRequest(t, func(writer *multipart.Writer) {
					if err := writer.WriteField("limit", ""); err != nil {
						t.Fatalf("writing the form field: %v", err)
					}
				})
			},
			wantStatus: nethttp.StatusBadRequest,
		},
	}
	for _, kind := range []string{"operation", "reply"} {
		for _, testCase := range cases {
			t.Run(kind+"/"+testCase.name, func(t *testing.T) {
				code, seen, ran := serveFormDefaults(t, kind == "reply", testCase.mediaType, testCase.request(t))
				if code != testCase.wantStatus {
					t.Fatalf("the operation answered %d, want %d", code, testCase.wantStatus)
				}
				if testCase.wantStatus != nethttp.StatusNoContent {
					return
				}
				if !ran {
					t.Fatal("the handler did not run")
				}
				if seen != testCase.want {
					t.Errorf("the handler saw %+v, want %+v", seen, testCase.want)
				}
			})
		}
	}
}

type validatedFormDefaultsInput struct {
	Limit int `form:"limit" default:"20"`
}

func (in validatedFormDefaultsInput) Validate() error {
	if in.Limit == 0 {
		return errors.New("limit must not be zero")
	}
	return nil
}

// TestAFormDefaultIsVisibleToValidate checks that Validate sees the applied default, so an input
// refusing a zero limit answers a body without the key with success.
func TestAFormDefaultIsVisibleToValidate(t *testing.T) {
	for _, kind := range []string{"operation", "reply"} {
		for _, mediaType := range []string{requestMediaTypeForm, requestMediaTypeMultipart} {
			t.Run(kind+"/"+mediaType+"/without the key", func(t *testing.T) {
				code, seen, ran := serveValidatedFormDefaults(t, kind == "reply", mediaType, false)
				if code != nethttp.StatusNoContent {
					t.Fatalf("the operation answered %d, want 204", code)
				}
				if !ran || seen.Limit != 20 {
					t.Errorf("the handler saw %+v (ran=%v), want limit 20", seen, ran)
				}
			})
			t.Run(kind+"/"+mediaType+"/with zero", func(t *testing.T) {
				code, _, ran := serveValidatedFormDefaults(t, kind == "reply", mediaType, true)
				if code != nethttp.StatusUnprocessableEntity {
					t.Errorf("a refused value answered %d, want 422", code)
				}
				if ran {
					t.Error("the handler ran with a value its own Validate refused")
				}
			})
		}
	}
}

func serveValidatedFormDefaults(t *testing.T, reply bool, mediaType string, withLimit bool) (int, validatedFormDefaultsInput, bool) {
	t.Helper()
	var (
		seen validatedFormDefaultsInput
		ran  bool
	)
	request := validatedFormDefaultsRequest(t, mediaType, withLimit)
	responses := []Response{{Status: nethttp.StatusNoContent, Description: "No content"}}
	if reply {
		operation := NewReplyOperation[validatedFormDefaultsInput](
			"the.module.form.validated", nethttp.MethodPost, "/items", "", "",
			requestBody(mediaType), responses,
		)
		handler := operation.Handle(func(_ context.Context, in validatedFormDefaultsInput, _ *Meta) (Reply, error) {
			seen, ran = in, true
			return EmptyReply(nethttp.StatusNoContent), nil
		})
		return serve(t, nethttp.MethodPost, "/items", handler, request).Code, seen, ran
	}
	operation := NewOperation[validatedFormDefaultsInput, struct{}](
		"the.module.form.validated", nethttp.MethodPost, "/items", "", "",
		requestBody(mediaType), responses,
	)
	handler := operation.Handle(func(_ context.Context, in validatedFormDefaultsInput) (struct{}, error) {
		seen, ran = in, true
		return struct{}{}, nil
	})
	return serve(t, nethttp.MethodPost, "/items", handler, request).Code, seen, ran
}

func validatedFormDefaultsRequest(t *testing.T, mediaType string, withLimit bool) *nethttp.Request {
	t.Helper()
	if mediaType == requestMediaTypeMultipart {
		return multipartDefaultsRequest(t, func(writer *multipart.Writer) {
			if !withLimit {
				return
			}
			if err := writer.WriteField("limit", "0"); err != nil {
				t.Fatalf("writing the form field: %v", err)
			}
		})
	}
	if !withLimit {
		return urlencodedRequest("")
	}
	return urlencodedRequest("limit=0")
}

type jsonTopDefaultInput struct {
	LimitValue int `json:"limit" default:"20"`
}

type jsonNestedValue struct {
	HiddenSize int `json:"size" default:"5"`
}

type jsonNestedDefaultInput struct {
	NestedBody jsonNestedValue `json:"nested"`
}

type jsonPointerNestedInput struct {
	PointerBody *jsonNestedValue `json:"body"`
}

type jsonSliceNestedInput struct {
	SliceBody []jsonNestedValue `json:"body"`
}

type jsonMapNestedInput struct {
	MapBody map[string]jsonNestedValue `json:"body"`
}

type embeddedDefaultValue struct {
	EmbeddedSize int `json:"size" default:"1"`
}

type jsonEmbeddedHolder struct {
	embeddedDefaultValue
}

type jsonEmbeddedInput struct {
	EmbeddedBody jsonEmbeddedHolder `json:"embedded"`
}

type formRequiredDefaultInput struct {
	NameValue string `form:"name" required:"true" default:"anon"`
}

type formSliceDefaultInput struct {
	TagValue []string `form:"tag" default:"a"`
}

type formInt8OverflowDefaultInput struct {
	SmallValue int8 `form:"small" default:"300"`
}

type formIntEmptyDefaultInput struct {
	LimitValue int `form:"limit" default:""`
}

type formIntFractionDefaultInput struct {
	LimitValue int `form:"limit" default:"1.5"`
}

type formBoolBadDefaultInput struct {
	FlagValue bool `form:"flag" default:"yes"`
}

type formPointerDefaultInput struct {
	CountValue *int `form:"count" default:"1"`
}

type formDefaultStructValue struct {
	X int
}

type formStructDefaultInput struct {
	InnerValue formDefaultStructValue `form:"inner" default:"x"`
}

type fileDefaultInput struct {
	UploadValue []byte `file:"upload" default:"x"`
}

type refusedCall struct {
	name string
	call func()
}

func refusalCalls[In any](mediaType string) []refusedCall {
	const operationID = "the.module.defaults"
	responses := []Response{{Status: nethttp.StatusNoContent, Description: "No content"}}
	return []refusedCall{
		{
			name: "NewOperation",
			call: func() {
				NewOperation[In, struct{}](
					operationID, nethttp.MethodPost, "/items", "", "", requestBody(mediaType), responses,
				)
			},
		},
		{
			name: "NewReplyOperation",
			call: func() {
				NewReplyOperation[In](
					operationID, nethttp.MethodPost, "/items", "", "", requestBody(mediaType), responses,
				)
			},
		},
		{
			name: "Operation.Descriptor",
			call: func() {
				Operation[In, struct{}]{
					ID: operationID, Method: nethttp.MethodPost, Path: "/items",
					Request: requestBody(mediaType), Responses: responses,
				}.Descriptor()
			},
		},
		{
			name: "Operation.Handle",
			call: func() {
				Operation[In, struct{}]{
					ID: operationID, Method: nethttp.MethodPost, Path: "/items",
					Request: requestBody(mediaType), Responses: responses,
				}.Handle(func(context.Context, In) (struct{}, error) { return struct{}{}, nil })
			},
		},
		{
			name: "ReplyOperation.Descriptor",
			call: func() {
				ReplyOperation[In]{
					ID: operationID, Method: nethttp.MethodPost, Path: "/items",
					Request: requestBody(mediaType), Responses: responses,
				}.Descriptor()
			},
		},
		{
			name: "ReplyOperation.Handle",
			call: func() {
				ReplyOperation[In]{
					ID: operationID, Method: nethttp.MethodPost, Path: "/items",
					Request: requestBody(mediaType), Responses: responses,
				}.Handle(func(context.Context, In, *Meta) (Reply, error) {
					return EmptyReply(nethttp.StatusNoContent), nil
				})
			},
		},
	}
}

// TestABodyDefaultBindingCannotHonourPanicsAtDeclaration checks that every refused body default
// panics in all six entry points, naming the operation and the Go field.
func TestABodyDefaultBindingCannotHonourPanicsAtDeclaration(t *testing.T) {
	const operationID = "the.module.defaults"
	cases := []struct {
		name  string
		calls []refusedCall
		want  []string
	}{
		{
			name:  "json top-level default",
			calls: refusalCalls[jsonTopDefaultInput]("application/json"),
			want:  []string{operationID, "LimitValue"},
		},
		{
			name:  "json nested struct default",
			calls: refusalCalls[jsonNestedDefaultInput]("application/json"),
			want:  []string{operationID, "NestedBody", "jsonNestedValue", "HiddenSize"},
		},
		{
			name:  "json pointer to struct default",
			calls: refusalCalls[jsonPointerNestedInput]("application/json"),
			want:  []string{operationID, "PointerBody", "jsonNestedValue", "HiddenSize"},
		},
		{
			name:  "json slice element default",
			calls: refusalCalls[jsonSliceNestedInput]("application/json"),
			want:  []string{operationID, "SliceBody", "jsonNestedValue", "HiddenSize"},
		},
		{
			name:  "json map value default",
			calls: refusalCalls[jsonMapNestedInput]("application/json"),
			want:  []string{operationID, "MapBody", "jsonNestedValue", "HiddenSize"},
		},
		{
			name:  "json embedded struct default",
			calls: refusalCalls[jsonEmbeddedInput]("application/json"),
			want:  []string{operationID, "EmbeddedBody", "EmbeddedSize"},
		},
		{
			name:  "form required field default",
			calls: refusalCalls[formRequiredDefaultInput](requestMediaTypeForm),
			want:  []string{operationID, "NameValue"},
		},
		{
			name:  "form slice field default",
			calls: refusalCalls[formSliceDefaultInput](requestMediaTypeForm),
			want:  []string{operationID, "TagValue", "slice"},
		},
		{
			name:  "form int8 overflow default",
			calls: refusalCalls[formInt8OverflowDefaultInput](requestMediaTypeForm),
			want:  []string{operationID, "SmallValue"},
		},
		{
			name:  "form empty integer default",
			calls: refusalCalls[formIntEmptyDefaultInput](requestMediaTypeForm),
			want:  []string{operationID, "LimitValue"},
		},
		{
			name:  "form fractional integer default",
			calls: refusalCalls[formIntFractionDefaultInput](requestMediaTypeForm),
			want:  []string{operationID, "LimitValue"},
		},
		{
			name:  "form malformed bool default",
			calls: refusalCalls[formBoolBadDefaultInput](requestMediaTypeForm),
			want:  []string{operationID, "FlagValue"},
		},
		{
			name:  "form pointer field default",
			calls: refusalCalls[formPointerDefaultInput](requestMediaTypeForm),
			want:  []string{operationID, "CountValue"},
		},
		{
			name:  "form struct field default",
			calls: refusalCalls[formStructDefaultInput](requestMediaTypeForm),
			want:  []string{operationID, "InnerValue"},
		},
		{
			name:  "file field default",
			calls: refusalCalls[fileDefaultInput](requestMediaTypeMultipart),
			want:  []string{operationID, "UploadValue"},
		},
	}
	for _, testCase := range cases {
		for _, entry := range testCase.calls {
			t.Run(testCase.name+"/"+entry.name, func(t *testing.T) {
				defer func() {
					thrown := recover()
					if thrown == nil {
						t.Fatalf("%s did not panic on a body default binding cannot honour", entry.name)
					}
					message := errString(thrown)
					for _, part := range testCase.want {
						if !strings.Contains(message, part) {
							t.Errorf("the panic reads %q, want it to name %q", message, part)
						}
					}
				}()
				entry.call()
			})
		}
	}
}

type acceptedFormDefaultsInput struct {
	High  int8   `form:"high" default:"127"`
	Low   int8   `form:"low" default:"-128"`
	Empty string `form:"empty" default:""`
	Flag  bool   `form:"flag" default:"1"`
}

type recursiveDefaultFreeValue struct {
	Children []recursiveDefaultFreeValue `json:"children"`
	At       time.Time                   `json:"at"`
	Parent   *recursiveDefaultFreeValue  `json:"parent"`
}

type recursiveDefaultFreeInput struct {
	Root  recursiveDefaultFreeValue `json:"root"`
	Other recursiveDefaultFreeValue `json:"other"`
}

type jsonIgnoredDefaultValue struct {
	Skipped int `json:"-" default:"1"`
	Kept    int `json:"kept"`
}

type jsonIgnoredDefaultInput struct {
	Body jsonIgnoredDefaultValue `json:"body"`
}

// TestAcceptedBodyDefaultsBuildWithoutPanicking checks the accepted edges: form defaults that
// parse and fit their type, and a default-free recursive JSON type including time.Time.
func TestAcceptedBodyDefaultsBuildWithoutPanicking(t *testing.T) {
	acceptedForm := NewOperation[acceptedFormDefaultsInput, struct{}](
		"the.module.form.accepted", nethttp.MethodPost, "/items", "", "",
		requestBody(requestMediaTypeForm),
		[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
	)
	acceptedForm.Descriptor()
	var observed acceptedFormDefaultsInput
	handler := acceptedForm.Handle(func(_ context.Context, in acceptedFormDefaultsInput) (struct{}, error) {
		observed = in
		return struct{}{}, nil
	})
	if code := serve(t, nethttp.MethodPost, "/items", handler, urlencodedRequest("")).Code; code != nethttp.StatusNoContent {
		t.Fatalf("the accepted form operation answered %d, want 204", code)
	}
	want := acceptedFormDefaultsInput{High: 127, Low: -128, Empty: "", Flag: true}
	if observed != want {
		t.Errorf("the handler saw %+v, want %+v", observed, want)
	}
	acceptedReply := NewReplyOperation[acceptedFormDefaultsInput](
		"the.module.form.accepted", nethttp.MethodPost, "/items", "", "",
		requestBody(requestMediaTypeForm),
		[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
	)
	acceptedReply.Descriptor()
	acceptedReply.Handle(func(context.Context, acceptedFormDefaultsInput, *Meta) (Reply, error) {
		return EmptyReply(nethttp.StatusNoContent), nil
	})

	ignoredJSON := NewOperation[jsonIgnoredDefaultInput, struct{}](
		"the.module.json.ignored", nethttp.MethodPost, "/items", "", "",
		requestBody("application/json"),
		[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
	)
	ignoredJSON.Descriptor()
	ignoredJSON.Handle(func(context.Context, jsonIgnoredDefaultInput) (struct{}, error) {
		return struct{}{}, nil
	})

	done := make(chan any, 1)
	go func() {
		defer func() { done <- recover() }()
		operation := NewOperation[recursiveDefaultFreeInput, struct{}](
			"the.module.json.recursive", nethttp.MethodPost, "/items", "", "",
			requestBody("application/json"),
			[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
		)
		operation.Descriptor()
		operation.Handle(func(context.Context, recursiveDefaultFreeInput) (struct{}, error) {
			return struct{}{}, nil
		})
		reply := NewReplyOperation[recursiveDefaultFreeInput](
			"the.module.json.recursive", nethttp.MethodPost, "/items", "", "",
			requestBody("application/json"),
			[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
		)
		reply.Descriptor()
		reply.Handle(func(context.Context, recursiveDefaultFreeInput, *Meta) (Reply, error) {
			return EmptyReply(nethttp.StatusNoContent), nil
		})
	}()
	select {
	case thrown := <-done:
		if thrown != nil {
			t.Fatalf("building a default-free recursive JSON operation panicked: %v", thrown)
		}
	case <-time.After(waitDeadline()):
		t.Fatal("building a default-free recursive JSON operation did not finish")
	}
}
