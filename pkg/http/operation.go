package http

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
)

// PathRemainderExtensionKey is the OpenAPI parameter extension that marks a path parameter whose value may contain `/`.
const PathRemainderExtensionKey = "x-speed-path-remainder"

// Operations is the resource type a module declares its API operations as.
type Operations []Declared

// Declared is one operation as the generator reads it: the descriptor, without the
// handler's type parameters.
type Declared interface {
	// Descriptor is the operation's declared shape.
	Descriptor() OperationDescriptor
}

// OperationDescriptor is one operation's declared shape, as the generator reads it.
type OperationDescriptor struct {
	// ID is the OpenAPI operationId.
	ID string
	// Method is the HTTP method.
	Method string
	// Path is the route, relative to the API root, in gin's form.
	Path string
	// Summary is the one-line description.
	Summary string
	// Description explains the operation's behaviour.
	Description string
	// Input is the handler's input type, or nil when it takes none.
	Input reflect.Type
	// Request is the declared request body, or nil when the operation takes none.
	Request *RequestBody
	// SuccessStatus is the status of the one 2xx response.
	SuccessStatus int
	// SuccessBody is the success response's body type.
	SuccessBody reflect.Type
	// Simple is true for the simple form. Only its success response writes the declared headers: the handler cannot build the other answers, which are problem documents written without them. A reply operation sets it false, because its handler builds each declared answer with that answer's declared headers.
	Simple bool
	// Access is the level of caller identity the route admits.
	Access Access
	// Tool is the MCP tool export, or nil when the operation is not exported.
	Tool *Tool
	// Responses is the closed set of answers, the success one included.
	Responses []Response
}

// RouteOperation registers op's declared route on e: the descriptor's method and the
// path s.ResolvePath gives for its path, with handlers handed to e.Route. It panics
// when e or op is nil or the descriptor's method or path is empty; every other
// refusal is Route's own. It compares nothing else: not s.Endpoint with e, not the
// handlers with op, and it does not require every declared operation to be
// registered.
func RouteOperation(e Endpoint, s Spec, op Declared, handlers ...gin.HandlerFunc) {
	if op == nil {
		panic("http: RouteOperation was given a nil operation, which has no operation ID")
	}
	d := op.Descriptor()
	if e == nil {
		panic(fmt.Sprintf("http: RouteOperation was given a nil endpoint to register operation %q on", d.ID))
	}
	if d.Method == "" {
		panic(fmt.Sprintf("http: RouteOperation cannot register operation %q: its descriptor has an empty method", d.ID))
	}
	if d.Path == "" {
		panic(fmt.Sprintf("http: RouteOperation cannot register operation %q: its descriptor has an empty path", d.ID))
	}
	e.Route(d.Method, s.ResolvePath(d.Path), handlers...)
}

// Operation is one operation a module serves, bound to its handler's types: In is
// the handler's input and Out its success body.
type Operation[In, Out any] struct {
	// ID is the operation's identifier in the generated document.
	ID string
	// Method is the HTTP method the route answers.
	Method string
	// Path is the route's path relative to the API root. The last segment may be a
	// catch-all written *name; the name is non-empty, made of letters, digits and
	// underscores and not starting with a digit, and it does not repeat a :name
	// parameter of the path.
	Path string
	// Summary is the one-line summary published for the operation.
	Summary string
	// Description is the longer description published for the operation.
	Description string
	// Request is the declared request body, or nil when the operation takes no body.
	Request *RequestBody
	// Access is the level of caller identity the route admits. Its zero value
	// admits only an identified caller.
	Access Access
	// Tool is the MCP tool export, or nil when the operation is not exported.
	Tool *Tool
	// Responses is the closed set of answers. Exactly one must be 2xx, and
	// that one's body is Out.
	Responses []Response
}

// RequestBody is one operation's declared request body: the media type the entry point
// binds its input's body fields by, the description the contract publishes for the
// body, and whether a request must carry one.
type RequestBody struct {
	// MediaType is the media type the body is read and published with.
	MediaType string
	// Description explains the body to a client.
	Description string
	// Required reports whether a request must carry a body.
	Required bool
	// Name publishes the body's schema as a named component of the fragment under this
	// name, referenced by the operation.
	Name string
}

// NewOperation builds an operation declaration. Its handler is bound later with Handle;
// the declaration itself is a static resource the generator reads. It panics on a
// malformed catch-all or a catch-all name that repeats a path parameter's name, on a
// refused pointer parameter: one on a required, path, header or cookie parameter, or to a
// type other than a signed integer or a boolean, and on a parameter default that binding
// cannot honour, and on a request body default that binding cannot honour.
func NewOperation[In, Out any](
	id, method, path, summary, description string,
	request *RequestBody,
	responses []Response,
	opts ...OperationOption,
) Operation[In, Out] {
	validateOperationPath(id, path)
	validateOperationInput(id, inputType[In]())
	options := resolveOptions(opts)
	return Operation[In, Out]{
		ID:          id,
		Method:      method,
		Path:        path,
		Summary:     summary,
		Description: description,
		Request:     request,
		Access:      options.access,
		Tool:        options.tool,
		Responses:   responses,
	}
}

// OperationOption sets one thing about an operation beyond its shape: the access level
// its route admits or the MCP tool it exports.
type OperationOption func(*operationOptions)

func resolveOptions(opts []OperationOption) operationOptions {
	var options operationOptions
	for _, option := range opts {
		option(&options)
	}
	if !options.access.Valid() {
		panic(fmt.Sprintf("http: the operation declares the access level %d, which is not one of the declared levels", options.access))
	}
	validateTool(options.tool)
	return options
}

// Descriptor returns the operation's shape for the generator. It panics on a malformed
// catch-all or a catch-all name that repeats a path parameter's name, on a refused
// pointer parameter: one on a required, path, header or cookie parameter, or to a type
// other than a signed integer or a boolean, and on a parameter default that binding
// cannot honour, and on a request body default that binding cannot honour.
func (o Operation[In, Out]) Descriptor() OperationDescriptor {
	validateOperationPath(o.ID, o.Path)
	validateOperationInput(o.ID, inputType[In]())
	status := successStatus(o.Responses)
	body := bodyType[Out]()
	if noBodyStatus(status) && body != nil {
		panic(fmt.Sprintf(
			"http: the success response %d carries no body, but the handler returns one; use an empty Out type",
			status,
		))
	}
	// An empty Out is still a body: the entry point answers every success status but a no-
	// body one with a JSON body, which for an empty Out is {}.
	if body == nil && status != 0 && !noBodyStatus(status) {
		body = outType[Out]()
	}
	return OperationDescriptor{
		ID:            o.ID,
		Method:        o.Method,
		Path:          o.Path,
		Summary:       o.Summary,
		Description:   o.Description,
		Input:         inputType[In](),
		Request:       o.Request,
		SuccessStatus: status,
		SuccessBody:   body,
		Simple:        true,
		Access:        o.Access,
		Tool:          cloneToolPtr(o.Tool),
		Responses:     o.Responses,
	}
}

// Handle binds a handler to the declaration and returns the entry point's handler. It
// panics on a malformed catch-all or a catch-all name that repeats a path parameter's
// name, on a refused pointer parameter: one on a required, path, header or cookie
// parameter, or to a type other than a signed integer or a boolean, and on a parameter
// default that binding cannot honour, and on a request body default that binding
// cannot honour.
func (o Operation[In, Out]) Handle(handle func(context.Context, In) (Out, error)) gin.HandlerFunc {
	validateOperationPath(o.ID, o.Path)
	validateOperationInput(o.ID, inputType[In]())
	return bind(handle, o.ID, inputType[In](), o.Request, o.Responses, catchAllName(o.Path))
}

// ReplyOperation is one operation whose handler builds its own answer from the reply
// constructors.
type ReplyOperation[In any] struct {
	// ID is the operation's identifier in the generated document.
	ID string
	// Method is the HTTP method the route answers.
	Method string
	// Path is the route's path relative to the API root. The last segment may be a
	// catch-all written *name; the name is non-empty, made of letters, digits and
	// underscores and not starting with a digit, and it does not repeat a :name
	// parameter of the path.
	Path string
	// Summary is the one-line summary published for the operation.
	Summary string
	// Description is the longer description published for the operation.
	Description string
	// Request is the declared request body, or nil when the operation takes no body.
	Request *RequestBody
	// Access is the level of caller identity the route admits. Its zero value
	// admits only an identified caller.
	Access Access
	// Tool is the MCP tool export, or nil when the operation is not exported.
	Tool *Tool
	// Responses is the closed set of answers.
	Responses []Response
}

// NewReplyOperation builds a reply operation declaration. Its handler is bound later
// with Handle; the declaration itself is a static resource the generator reads. It
// panics on a malformed catch-all or a catch-all name that repeats a path parameter's
// name, on a refused pointer parameter: one on a required, path, header or cookie
// parameter, or to a type other than a signed integer or a boolean, and on a parameter
// default that binding cannot honour, and on a request body default that binding
// cannot honour.
func NewReplyOperation[In any](
	id, method, path, summary, description string,
	request *RequestBody,
	responses []Response,
	opts ...OperationOption,
) ReplyOperation[In] {
	validateOperationPath(id, path)
	validateOperationInput(id, inputType[In]())
	options := resolveOptions(opts)
	return ReplyOperation[In]{
		ID:          id,
		Method:      method,
		Path:        path,
		Summary:     summary,
		Description: description,
		Request:     request,
		Access:      options.access,
		Tool:        options.tool,
		Responses:   responses,
	}
}

// Descriptor returns the operation's shape for the generator. The success body is nil:
// a reply operation's body is whatever its handler builds, and each response's own
// Structure describes it. It panics on a malformed catch-all or a catch-all name that
// repeats a path parameter's name, on a refused pointer parameter: one on a required,
// path, header or cookie parameter, or to a type other than a signed integer or a
// boolean, and on a parameter default that binding cannot honour, and on a request
// body default that binding cannot honour.
func (o ReplyOperation[In]) Descriptor() OperationDescriptor {
	validateOperationPath(o.ID, o.Path)
	validateOperationInput(o.ID, inputType[In]())
	return OperationDescriptor{
		ID:            o.ID,
		Method:        o.Method,
		Path:          o.Path,
		Summary:       o.Summary,
		Description:   o.Description,
		Input:         inputType[In](),
		Request:       o.Request,
		SuccessStatus: successStatus(o.Responses),
		SuccessBody:   nil,
		Simple:        false,
		Access:        o.Access,
		Tool:          cloneToolPtr(o.Tool),
		Responses:     o.Responses,
	}
}

// Handle binds a handler to the declaration and returns the entry point's handler. It
// panics on a malformed catch-all or a catch-all name that repeats a path parameter's
// name, on a refused pointer parameter: one on a required, path, header or cookie
// parameter, or to a type other than a signed integer or a boolean, and on a parameter
// default that binding cannot honour, and on a request body default that binding
// cannot honour.
func (o ReplyOperation[In]) Handle(handle func(context.Context, In, *Meta) (Reply, error)) gin.HandlerFunc {
	validateOperationPath(o.ID, o.Path)
	validateOperationInput(o.ID, inputType[In]())
	return replyBind(handle, o.ID, inputType[In](), o.Request, o.Responses, catchAllName(o.Path))
}

func validateOperationPath(id, path string) {
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		if !strings.HasPrefix(segment, "*") {
			continue
		}
		if i != len(segments)-1 || !validCatchAllName(segment[1:]) {
			panic(fmt.Sprintf(
				"http: the operation %q declares the path %q; a catch-all segment may appear only as the last segment of the path and must name it with letters, digits or underscores, not starting with a digit",
				id, path,
			))
		}
		name := segment[1:]
		for _, other := range segments {
			if strings.HasPrefix(other, ":") && other[1:] == name {
				panic(fmt.Sprintf(
					"http: the operation %q declares the path %q; the catch-all name %q repeats a path parameter of the path",
					id, path, name,
				))
			}
		}
	}
}

func validCatchAllName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		b := name[i]
		switch {
		case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b == '_':
		case i > 0 && b >= '0' && b <= '9':
		default:
			return false
		}
	}
	return true
}

func catchAllName(path string) string {
	segment := path
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		segment = path[i+1:]
	}
	if len(segment) > 1 && segment[0] == '*' {
		return segment[1:]
	}
	return ""
}

func inputType[In any]() reflect.Type {
	var zero In
	t := reflect.TypeOf(&zero).Elem()
	if t.Kind() == reflect.Struct && t.NumField() == 0 {
		return nil
	}
	return t
}

func bodyType[Out any]() reflect.Type {
	t := outType[Out]()
	if t.Kind() == reflect.Struct && t.NumField() == 0 {
		return nil
	}
	return t
}

func outType[Out any]() reflect.Type {
	var zero Out
	return reflect.TypeOf(&zero).Elem()
}

func successStatus(responses []Response) int {
	status := 0
	for _, response := range responses {
		if response.Status >= 200 && response.Status < 300 {
			if status != 0 {
				return 0
			}
			status = response.Status
		}
	}
	return status
}

// Body is one message body: the media type and, for a declared answer that is not the
// handler's success type, the Go type describing its shape.
type Body struct {
	// MediaType is the content type the body is written with.
	MediaType string
	// Structure names the Go type of the body.
	Structure reflect.Type
}

// Response is one answer an operation writes.
type Response struct {
	// Status is the HTTP status code.
	Status int
	// Description explains the answer to a client.
	Description string
	// Headers are the answer's headers.
	Headers []Header
	// Body is the answer body; its Structure is nil for the success response, whose body
	// is the operation's Out type.
	Body *Body
	// ProblemType is the RFC 9457 problem type the entry point writes when it answers this
	// status itself, before the handler runs: a request-binding refusal.
	ProblemType string
}

// Header is one response header.
type Header struct {
	// Name is the header field name.
	Name string
	// Description explains the header to a client.
	Description string
	// Value is the value the entry point writes on the success response.
	Value string
}

// ProblemDocument is the shape of the RFC 9457 problem document the entry point writes
// when a handler fails, and the reader for decoding one. UnmarshalJSON sets the five
// reserved fields from the top-level members named type, title, status, detail and
// instance, compared case-sensitively, and keeps every other top-level member raw in
// Extensions; MarshalJSON writes the five fields followed by Extensions in ascending
// key order, skipping reserved names. A host-declared error shape must not embed
// ProblemDocument: the promoted JSON methods would hide the host's own members.
type ProblemDocument struct {
	_ struct{} `additionalProperties:"true" description:"An RFC 9457 problem document. Beside the members listed here it may carry extension members, top-level members whose names and meaning the problem type defines; a client ignores those it does not know. This is the entry point's default error shape, which a host-supplied ErrorResponder may replace."`

	// Type is the machine-readable problem code.
	Type string `json:"type" required:"true" description:"The machine-readable code identifying the kind of problem. A module that sets none gets the RFC 9457 default about:blank; codes this platform defines are URNs of the form urn:speed:<capability>:<code>."`
	// Title is a short summary of the kind of problem.
	Title string `json:"title" description:"A short summary of the kind of problem. A module that sets none gets the standard English status text for the status code."`
	// Status is the HTTP status code.
	Status int `json:"status" required:"true" description:"The HTTP status code the response is written with, repeated from the status line."`
	// Detail explains this occurrence.
	Detail string `json:"detail" description:"A longer explanation of this occurrence, present only when the answering module has one to give. It may be a sentence rendered in the request language or a language-neutral token such as \"forbidden\", so clients must not parse it."`
	// Instance identifies this occurrence.
	Instance string `json:"instance" description:"A URI identifying this occurrence; absent when there is none to give."`
	// Extensions holds the problem document's top-level members other than the five
	// reserved ones, raw; nil or empty means none. MarshalJSON writes them beside the
	// reserved members and skips names that collide with one.
	Extensions map[string]json.RawMessage `json:"-"`
}

// MarshalJSON writes the five reserved members and then the extension members in
// ascending key order. Extension members named like a reserved member are skipped,
// and an extension value that is not valid JSON returns an error.
func (p ProblemDocument) MarshalJSON() ([]byte, error) {
	type reserved struct {
		Type     string `json:"type"`
		Title    string `json:"title"`
		Status   int    `json:"status"`
		Detail   string `json:"detail"`
		Instance string `json:"instance"`
	}
	encoded, err := json.Marshal(reserved{
		Type:     p.Type,
		Title:    p.Title,
		Status:   p.Status,
		Detail:   p.Detail,
		Instance: p.Instance,
	})
	if err != nil {
		return nil, err
	}
	encoded = bytes.TrimSuffix(encoded, []byte("}"))
	names := make([]string, 0, len(p.Extensions))
	for name := range p.Extensions {
		if !isReservedProblemMember(name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		value := p.Extensions[name]
		if !json.Valid(value) {
			return nil, fmt.Errorf("http: problem extension member %q is not valid JSON", name)
		}
		encodedValue, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("http: problem extension member %q: %w", name, err)
		}
		encodedName, err := json.Marshal(name)
		if err != nil {
			return nil, err
		}
		encoded = append(encoded, ',')
		encoded = append(encoded, encodedName...)
		encoded = append(encoded, ':')
		encoded = append(encoded, encodedValue...)
	}
	encoded = append(encoded, '}')
	return encoded, nil
}

// UnmarshalJSON decodes an object's reserved members into the five fields, compared
// case-sensitively, and keeps every other top-level member raw in Extensions. Null
// leaves the document unchanged; any other non-object value returns an error.
func (p *ProblemDocument) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil {
		return err
	}
	var next ProblemDocument
	for _, member := range []struct {
		name  string
		value any
	}{
		{name: "type", value: &next.Type},
		{name: "title", value: &next.Title},
		{name: "status", value: &next.Status},
		{name: "detail", value: &next.Detail},
		{name: "instance", value: &next.Instance},
	} {
		raw, present := members[member.name]
		if !present {
			continue
		}
		if err := json.Unmarshal(raw, member.value); err != nil {
			return fmt.Errorf("http: decoding problem document member %q: %w", member.name, err)
		}
		delete(members, member.name)
	}
	if len(members) > 0 {
		next.Extensions = members
	}
	*p = next
	return nil
}
