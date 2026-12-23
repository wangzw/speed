package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/log"
)

// The media types an operation's request body may declare.
const (
	requestMediaTypeJSON        = "application/json"
	requestMediaTypeForm        = "application/x-www-form-urlencoded"
	requestMediaTypeMultipart   = "multipart/form-data"
	requestMediaTypeOctetStream = "application/octet-stream"
)

const multipartMemory = 32 << 20

// Failure is an error that names the status a handler wants answered.
type Failure interface {
	error
	// StatusCode is the response status the failure belongs to.
	StatusCode() int
}

// bind builds the entry point's handler for one declared operation: it binds the declared input from the request, calls the handler and writes the declared success response. A handler never sees the request, so a parameter the declaration does not carry cannot be read and a body field it does not describe cannot be decoded.
func bind[In, Out any](
	handle func(context.Context, In) (Out, error),
	operationID string,
	input reflect.Type,
	request *RequestBody,
	responses []Response,
	catchAll string,
) gin.HandlerFunc {
	status := successStatus(responses)
	if status == 0 {
		panic("http: an operation must declare exactly one 2xx response")
	}
	checkResponseBodies(responses)
	if noBodyStatus(status) && bodyType[Out]() != nil {
		panic(fmt.Sprintf(
			"http: the success response %d carries no body, but the handler returns one; use an empty Out type",
			status,
		))
	}
	success, ok := responseOf(responses, status)
	if !ok {
		panic("http: the declared success response is missing from the response set")
	}
	// The simple form always answers its success body as JSON, so a
	// declaration of any other media type would publish a contract the entry
	// point cannot keep. An empty media type defaults to JSON.
	if success.Body != nil {
		if mediaType := normaliseMediaType(success.Body.MediaType); mediaType != "" && mediaType != requestMediaTypeJSON {
			panic(fmt.Sprintf(
				"http: a simple operation's success response must be application/json, not %q; use ReplyOperation to answer another media type",
				success.Body.MediaType,
			))
		}
	}
	binding := newRequestBinding(input, request, catchAll)
	return func(c *gin.Context) {
		writeOperationID(c.Request.Context(), operationID)
		c.Set(declaredFailuresContextKey, declaredResponses(responses))
		in, err := bindInput[In](c, binding)
		if err != nil {
			refuseBinding(c, responses, err)
			return
		}
		out, err := handle(c.Request.Context(), in)
		if err != nil {
			writeFailure(c, operationID, responses, err)
			return
		}
		for _, header := range success.Headers {
			c.Header(header.Name, header.Value)
		}
		if success.Status == http.StatusNoContent {
			c.Status(success.Status)
			c.Writer.WriteHeaderNow()
			return
		}
		c.JSON(success.Status, out)
	}
}

type requestBinding struct {
	input     reflect.Type
	mediaType string
	required  bool
	json      map[string]int
	form      map[string]int
	file      map[string]int
	raw       int
	catchAll  string
}

// newRequestBinding reads an operation's request declaration and panics on a
// declaration no request could ever be bound against. The check is at handler
// build time because it is a defect in the declaration, not in a request.
func newRequestBinding(input reflect.Type, request *RequestBody, catchAll string) requestBinding {
	requestMediaType := ""
	required := false
	if request != nil {
		requestMediaType = request.MediaType
		required = request.Required
	}
	binding := requestBinding{
		input:     input,
		mediaType: normaliseMediaType(requestMediaType),
		required:  required,
		raw:       -1,
		catchAll:  catchAll,
	}
	for i := 0; input != nil && i < input.NumField(); i++ {
		field := input.Field(i)
		if field.PkgPath != "" {
			continue
		}
		if field.Tag.Get("raw") == "true" {
			if binding.raw != -1 {
				panic("http: the input carries more than one raw-tagged field")
			}
			if !isBytes(field.Type) {
				panic(fmt.Sprintf("http: the raw-tagged field %q must be []byte", field.Name))
			}
			binding.raw = i
		}
		if name := field.Tag.Get("file"); name != "" && !isBytes(field.Type) {
			panic(fmt.Sprintf("http: the file-tagged field %q must be []byte", field.Name))
		}
	}
	binding.json = jsonFields(input)
	binding.form = taggedFields(input, "form")
	binding.file = taggedFields(input, "file")

	// A file-tagged field is bound by the multipart reader only. Under any
	// other media type the field would be declared and never read, so the
	// declaration is refused here rather than silently ignored.
	if len(binding.file) > 0 && binding.mediaType != requestMediaTypeMultipart {
		panic("http: a file-tagged field requires the multipart/form-data media type")
	}

	switch binding.mediaType {
	case "":
		if binding.raw != -1 {
			panic("http: a raw-tagged field requires the application/octet-stream media type")
		}
		// A body-tagged field under an empty media type would be declared and
		// never read. A file-tagged field is refused above, with the media
		// type it requires.
		if len(binding.json) > 0 || len(binding.form) > 0 {
			panic("http: the input carries body-tagged fields but the operation declares no request media type")
		}
	case requestMediaTypeJSON:
		if binding.raw != -1 {
			panic("http: a raw-tagged field requires the application/octet-stream media type")
		}
		if len(binding.form) > 0 {
			panic("http: a form-tagged field requires the application/x-www-form-urlencoded or multipart/form-data media type")
		}
		if len(binding.json) == 0 {
			panic("http: a request body media type is declared but the input carries no json-tagged field")
		}
	case requestMediaTypeForm:
		if binding.raw != -1 {
			panic("http: a raw-tagged field requires the application/octet-stream media type")
		}
		if len(binding.json) > 0 {
			panic("http: a json-tagged field requires the application/json media type")
		}
		if len(binding.form) == 0 {
			panic("http: a form media type is declared but the input carries no form-tagged field")
		}
	case requestMediaTypeMultipart:
		if binding.raw != -1 {
			panic("http: a raw-tagged field requires the application/octet-stream media type")
		}
		if len(binding.json) > 0 {
			panic("http: a json-tagged field requires the application/json media type")
		}
		if len(binding.form)+len(binding.file) == 0 {
			panic("http: a multipart media type is declared but the input carries no form-tagged or file-tagged field")
		}
	case requestMediaTypeOctetStream:
		if binding.raw == -1 {
			panic("http: the application/octet-stream media type requires exactly one raw-tagged field")
		}
		if len(binding.json) > 0 {
			panic("http: a json-tagged field requires the application/json media type")
		}
		if len(binding.form) > 0 {
			panic("http: a form-tagged field requires the application/x-www-form-urlencoded or multipart/form-data media type")
		}
	default:
		panic(fmt.Sprintf("http: unsupported request media type %q", requestMediaType))
	}
	return binding
}

func isBytes(t reflect.Type) bool {
	return t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8
}

func bindInput[In any](c *gin.Context, binding requestBinding) (In, error) {
	var in In
	if binding.input != nil {
		value := reflect.ValueOf(&in).Elem()
		if err := bindParameters(c, value, binding.input, binding.catchAll); err != nil {
			return in, err
		}
		if binding.mediaType != "" {
			if err := binding.bindBody(c, value); err != nil {
				return in, err
			}
		}
	}
	if err := validateInput(in); err != nil {
		return in, &bindingError{status: http.StatusUnprocessableEntity, reason: err.Error()}
	}
	return in, nil
}

// validateInput runs the input's own check, when it has one. Both the value and
// its address are tried, because a Validate with a pointer receiver does not
// belong to the value's method set.
func validateInput[In any](in In) error {
	if validator, ok := any(&in).(interface{ Validate() error }); ok {
		return validator.Validate()
	}
	if validator, ok := any(in).(interface{ Validate() error }); ok {
		return validator.Validate()
	}
	return nil
}

func refuseBinding(c *gin.Context, responses []Response, err error) {
	status := statusOf(err)
	problem := Problem{Status: status}
	if response, ok := responseOf(responses, status); ok {
		problem.Type = response.ProblemType
	}
	if status == http.StatusUnprocessableEntity {
		problem.Detail = err.Error()
	}
	Fail(c, problem)
}

func normaliseMediaType(value string) string {
	mediaType, _, err := mime.ParseMediaType(value)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(value))
	}
	return strings.ToLower(mediaType)
}

func contentTypeMatches(header, declared string) bool {
	mediaType, params, err := mime.ParseMediaType(header)
	if err != nil {
		return false
	}
	if !strings.EqualFold(mediaType, declared) {
		return false
	}
	if declared != requestMediaTypeJSON {
		return true
	}
	for name, value := range params {
		if !strings.EqualFold(name, "charset") || !strings.EqualFold(value, "utf-8") {
			return false
		}
	}
	return true
}

func requiredBodyError() error {
	return &bindingError{status: http.StatusBadRequest, reason: "http: the request body is required"}
}

func responseOf(responses []Response, status int) (Response, bool) {
	for _, response := range responses {
		if response.Status == status {
			return response, true
		}
	}
	return Response{}, false
}

// checkResponseBodies refuses a declaration that gives a body to a status that
// carries none. Such a body could never be written, so the declaration would
// publish a contract the entry point cannot keep.
func checkResponseBodies(responses []Response) {
	for _, response := range responses {
		if response.Body != nil && noBodyStatus(response.Status) {
			panic(fmt.Sprintf(
				"http: the response %d declares a body, but a %d response carries none",
				response.Status, response.Status,
			))
		}
	}
}

func noBodyStatus(status int) bool {
	return status == http.StatusNoContent || status == http.StatusNotModified
}

func statusOf(err error) int {
	var failure Failure
	if errors.As(err, &failure) {
		return failure.StatusCode()
	}
	return http.StatusBadRequest
}

type bindingError struct {
	status int
	reason string
}

func (e *bindingError) Error() string   { return e.reason }
func (e *bindingError) StatusCode() int { return e.status }

func bindParameters(c *gin.Context, value reflect.Value, input reflect.Type, catchAll string) error {
	for i := 0; i < input.NumField(); i++ {
		field := input.Field(i)
		if field.PkgPath != "" {
			continue
		}
		target := value.Field(i)
		name, source := parameterOf(field)
		if name == "" {
			continue
		}
		var raw string
		var present bool
		switch source {
		case "path":
			raw = c.Param(name)
			if name == catchAll {
				remaining, ok := catchAllParameter(raw)
				if !ok {
					return &bindingError{
						status: http.StatusBadRequest,
						reason: fmt.Sprintf("http: the path parameter %q cannot be empty or contain an empty, \".\" or \"..\" segment", name),
					}
				}
				raw = remaining
				present = true
			} else {
				present = raw != ""
			}
		case "query":
			values := c.QueryArray(name)
			if len(values) > 0 {
				raw, present = values[0], true
			}
		case "header":
			raw = c.GetHeader(name)
			present = raw != ""
		case "cookie":
			cookie, err := c.Request.Cookie(name)
			if err == nil {
				raw = cookie.Value
				present = true
			}
		default:
			return &bindingError{
				status: http.StatusInternalServerError,
				reason: fmt.Sprintf("http: the field %q names an unsupported parameter source %q", field.Name, source),
			}
		}
		// An empty query value means the parameter is absent unless the field holds text:
		// "?limit=" is how a client leaves an integer or a boolean unset, while "?q=" is a
		// real empty string. An absent required parameter is refused, and an absent
		// parameter takes the field's default when one is declared.
		if source == "query" && present && raw == "" && !textual(target.Type()) {
			present = false
		}
		if !present {
			if required, _ := strconv.ParseBool(field.Tag.Get("required")); source != "path" && required {
				return &bindingError{
					status: http.StatusBadRequest,
					reason: fmt.Sprintf("http: the required parameter %q is missing", name),
				}
			}
			defaultValue, ok := parameterDefault(field, source)
			if !ok {
				continue
			}
			raw = defaultValue
		}
		if target.Kind() == reflect.Slice && source == "query" {
			if err := setValues(target, c.QueryArray(name)); err != nil {
				return &bindingError{
					status: http.StatusBadRequest,
					reason: fmt.Sprintf("http: the parameter %q is not a valid %s", name, target.Type().Elem()),
				}
			}
			continue
		}
		// A pointer query field points to the parsed value when the parameter is present,
		// and to the declared default when it is absent or empty. It is nil only when the
		// parameter is absent or empty and no default is declared. This branch must stay
		// after the empty-value skip: an empty query value leaves the pointer nil rather
		// than reaching setScalar.
		if source == "query" && target.Kind() == reflect.Pointer && pointerScalar(target.Type().Elem()) {
			elem := reflect.New(target.Type().Elem())
			if err := setScalar(elem.Elem(), raw); err != nil {
				return &bindingError{
					status: http.StatusBadRequest,
					reason: fmt.Sprintf("http: the parameter %q is not a valid %s", name, target.Type().Elem()),
				}
			}
			target.Set(elem)
			continue
		}
		// A scalar field holds one value, so a repeated parameter fills it from the first
		// one; a slice field above reads every value.
		if err := setScalar(target, raw); err != nil {
			return &bindingError{
				status: http.StatusBadRequest,
				reason: fmt.Sprintf("http: the parameter %q is not a valid %s", name, target.Kind()),
			}
		}
	}
	return nil
}

func catchAllParameter(raw string) (string, bool) {
	value := strings.TrimPrefix(raw, "/")
	if value == "" {
		return "", false
	}
	for segment := range strings.SplitSeq(value, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return "", false
		}
	}
	return value, true
}

func parameterOf(field reflect.StructField) (string, string) {
	for _, source := range []string{"path", "query", "header", "cookie"} {
		if name := field.Tag.Get(source); name != "" {
			return name, source
		}
	}
	return "", ""
}

func parameterDefault(field reflect.StructField, source string) (string, bool) {
	if source != "query" && source != "header" && source != "cookie" {
		return "", false
	}
	return field.Tag.Lookup("default")
}

// validateOperationInput refuses a pointer parameter or a parameter default the entry point
// cannot bind, and a request body default that binding cannot honour. A pointer parameter is
// only supported on an optional query parameter and only points to a signed integer or a
// boolean.
func validateOperationInput(operationID string, input reflect.Type) {
	if input == nil {
		return
	}
	for i := 0; i < input.NumField(); i++ {
		field := input.Field(i)
		if field.PkgPath != "" {
			continue
		}
		name, source := parameterOf(field)
		if name == "" {
			continue
		}
		if field.Type.Kind() == reflect.Pointer {
			if source != "query" {
				panic(fmt.Sprintf(
					"http: the operation %q declares the %s parameter %q as the pointer field %q; a pointer parameter is only supported on query",
					operationID, source, name, field.Name,
				))
			}
			if required, _ := strconv.ParseBool(field.Tag.Get("required")); required {
				panic(fmt.Sprintf(
					"http: the operation %q declares the required parameter %q as the pointer field %q; a pointer parameter is optional",
					operationID, name, field.Name,
				))
			}
			if !pointerScalar(field.Type.Elem()) {
				panic(fmt.Sprintf(
					"http: the operation %q declares the query parameter %q as the pointer field %q of type %s; a pointer parameter must point to a signed integer or a boolean",
					operationID, name, field.Name, field.Type,
				))
			}
		}
		if defaultValue, ok := field.Tag.Lookup("default"); ok {
			validateParameterDefault(operationID, field, source, name, defaultValue)
		}
	}
	validateBodyDefaults(operationID, input)
}

func validateBodyDefaults(operationID string, input reflect.Type) {
	for i := 0; i < input.NumField(); i++ {
		field := input.Field(i)
		if field.PkgPath != "" {
			continue
		}
		if tag, ok := field.Tag.Lookup("json"); ok && tag != "-" {
			if _, hasDefault := field.Tag.Lookup("default"); hasDefault {
				panic(fmt.Sprintf(
					"http: the operation %q declares the JSON body field %q with a default tag; a JSON body default cannot be applied",
					operationID, field.Name,
				))
			}
			validateJSONDefaults(operationID, field, field.Type, map[reflect.Type]bool{})
		}
		if taggedFieldName(field, "form") != "" {
			if defaultValue, hasDefault := field.Tag.Lookup("default"); hasDefault {
				if required, _ := strconv.ParseBool(field.Tag.Get("required")); required {
					panic(fmt.Sprintf(
						"http: the operation %q declares the required form field %q with a default tag; a required field cannot carry a default",
						operationID, field.Name,
					))
				}
				if field.Type.Kind() == reflect.Slice {
					panic(fmt.Sprintf(
						"http: the operation %q declares the slice form field %q with a default tag; a slice default cannot be applied",
						operationID, field.Name,
					))
				}
				zero := reflect.New(field.Type).Elem()
				if err := setScalar(zero, defaultValue); err != nil {
					panic(fmt.Sprintf(
						"http: the operation %q declares the form field %q with the default %q, which does not parse as %s",
						operationID, field.Name, defaultValue, field.Type,
					))
				}
			}
		}
		if taggedFieldName(field, "file") != "" {
			if _, hasDefault := field.Tag.Lookup("default"); hasDefault {
				panic(fmt.Sprintf(
					"http: the operation %q declares the file field %q with a default tag; a file default cannot be applied",
					operationID, field.Name,
				))
			}
		}
	}
}

func validateJSONDefaults(operationID string, top reflect.StructField, t reflect.Type, seen map[reflect.Type]bool) {
	if t == nil || seen[t] {
		return
	}
	seen[t] = true
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		validateJSONDefaults(operationID, top, t.Elem(), seen)
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			field := t.Field(i)
			if tag, ok := field.Tag.Lookup("json"); ok && tag == "-" {
				continue
			}
			if field.PkgPath != "" {
				embedded := field.Type
				if embedded.Kind() == reflect.Pointer {
					embedded = embedded.Elem()
				}
				if !field.Anonymous || embedded.Kind() != reflect.Struct {
					continue
				}
			}
			if _, hasDefault := field.Tag.Lookup("default"); hasDefault {
				panic(fmt.Sprintf(
					"http: the operation %q declares the JSON body field %q whose type %s field %q carries a default tag; a JSON body default cannot be applied",
					operationID, top.Name, t.String(), field.Name,
				))
			}
			validateJSONDefaults(operationID, top, field.Type, seen)
		}
	}
}

func taggedFieldName(field reflect.StructField, tag string) string {
	name := strings.Split(field.Tag.Get(tag), ",")[0]
	if name == "-" {
		return ""
	}
	return name
}

func validateParameterDefault(operationID string, field reflect.StructField, source, name, defaultValue string) {
	if field.Type.Kind() == reflect.Slice {
		panic(fmt.Sprintf(
			"http: the operation %q declares the default %q on the %s parameter %q as the field %q, but a slice parameter cannot have a default",
			operationID, defaultValue, source, name, field.Name,
		))
	}
	if source == "path" {
		panic(fmt.Sprintf(
			"http: the operation %q declares the default %q on the path parameter %q as the field %q, but a required parameter cannot have a default",
			operationID, defaultValue, name, field.Name,
		))
	}
	if required, _ := strconv.ParseBool(field.Tag.Get("required")); required {
		panic(fmt.Sprintf(
			"http: the operation %q declares the default %q on the required %s parameter %q as the field %q, but a required parameter cannot have a default",
			operationID, defaultValue, source, name, field.Name,
		))
	}
	var target reflect.Value
	if field.Type.Kind() == reflect.Pointer {
		target = reflect.New(field.Type.Elem()).Elem()
	} else {
		target = reflect.New(field.Type).Elem()
	}
	if err := setScalar(target, defaultValue); err != nil {
		panic(fmt.Sprintf(
			"http: the operation %q declares the default %q on the %s parameter %q as the field %q, but it does not parse as %s",
			operationID, defaultValue, source, name, field.Name, field.Type,
		))
	}
}

// pointerScalar reports whether t may be the element a query parameter field points to.
func pointerScalar(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Bool:
		return true
	}
	return false
}

func textual(t reflect.Type) bool {
	if t.Kind() == reflect.Slice {
		return t.Elem().Kind() == reflect.String
	}
	return t.Kind() == reflect.String
}

func setScalar(target reflect.Value, raw string) error {
	switch target.Kind() {
	case reflect.String:
		target.SetString(raw)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(raw, 10, target.Type().Bits())
		if err != nil {
			return err
		}
		target.SetInt(n)
	case reflect.Bool:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return err
		}
		target.SetBool(b)
	default:
		return fmt.Errorf("unsupported parameter kind")
	}
	return nil
}

func setValues(target reflect.Value, values []string) error {
	if target.Kind() != reflect.Slice {
		if len(values) == 0 {
			return nil
		}
		return setScalar(target, values[0])
	}
	if target.Type().Elem().Kind() == reflect.String {
		slice := reflect.MakeSlice(target.Type(), len(values), len(values))
		for i, value := range values {
			slice.Index(i).SetString(value)
		}
		target.Set(slice)
		return nil
	}
	slice := reflect.MakeSlice(target.Type(), 0, len(values))
	for _, value := range values {
		item := reflect.New(target.Type().Elem()).Elem()
		if err := setScalar(item, value); err != nil {
			return err
		}
		slice = reflect.Append(slice, item)
	}
	target.Set(slice)
	return nil
}

func taggedFields(input reflect.Type, tag string) map[string]int {
	fields := map[string]int{}
	if input == nil {
		return fields
	}
	for i := 0; i < input.NumField(); i++ {
		field := input.Field(i)
		if field.PkgPath != "" {
			continue
		}
		name := strings.Split(field.Tag.Get(tag), ",")[0]
		if name == "" || name == "-" {
			continue
		}
		fields[name] = i
	}
	return fields
}

func jsonFields(input reflect.Type) map[string]int {
	return taggedFields(input, "json")
}

// bindBody reads the request body into the input's fields for the declared media type. A Content-Type that is not the declared one is refused before the body is read, so a handler never sees a body decoded by a reader the declaration did not ask for.
func (b requestBinding) bindBody(c *gin.Context, value reflect.Value) error {
	if !contentTypeMatches(c.GetHeader("Content-Type"), b.mediaType) {
		return &bindingError{
			status: http.StatusUnsupportedMediaType,
			reason: fmt.Sprintf("http: the request body must be %s", b.mediaType),
		}
	}
	switch b.mediaType {
	case requestMediaTypeJSON:
		return b.bindJSON(c, value)
	case requestMediaTypeForm:
		return b.bindForm(c, value)
	case requestMediaTypeMultipart:
		return b.bindMultipart(c, value)
	case requestMediaTypeOctetStream:
		return b.bindRaw(c, value)
	}
	return nil
}

// bindJSON reads a JSON object into the input's json-tagged fields. Unknown members are refused, so a body carrying an undescribed field is a 400 rather than a silently dropped value; an empty body is the zero input when the declaration does not require one, and a 400 when it does.
func (b requestBinding) bindJSON(c *gin.Context, value reflect.Value) error {
	raw, err := readRequestBody(c)
	if err != nil {
		return err
	}
	if len(raw) == 0 {
		if b.required {
			return requiredBodyError()
		}
		return nil
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil {
		return &bindingError{status: http.StatusBadRequest, reason: "http: the request body is not a JSON object"}
	}
	// A literal null decodes into a nil map without an error and binds as the empty
	// object, which is how the declaration reads an absent body.
	for name, member := range members {
		index, ok := b.jsonField(name)
		if !ok {
			return &bindingError{
				status: http.StatusBadRequest,
				reason: fmt.Sprintf("http: the request body carries the unknown member %q", name),
			}
		}
		if err := json.Unmarshal(member, value.Field(index).Addr().Interface()); err != nil {
			return &bindingError{
				status: http.StatusBadRequest,
				reason: fmt.Sprintf("http: the request body member %q has the wrong shape", name),
			}
		}
	}
	return nil
}

func (b requestBinding) jsonField(name string) (int, bool) {
	if index, ok := b.json[name]; ok {
		return index, true
	}
	folded := strings.ToLower(name)
	for field, index := range b.json {
		if strings.ToLower(field) == folded {
			return index, true
		}
	}
	return 0, false
}

func (b requestBinding) bindForm(c *gin.Context, value reflect.Value) error {
	raw, err := readRequestBody(c)
	if err != nil {
		return err
	}
	if len(raw) == 0 {
		if b.required {
			return requiredBodyError()
		}
		return setFormValues(nil, value, b.form)
	}
	values, err := url.ParseQuery(string(raw))
	if err != nil {
		return &bindingError{status: http.StatusBadRequest, reason: "http: the request body is not valid form data"}
	}
	return setFormValues(values, value, b.form)
}

// bindMultipart reads a multipart body into the input's form- and file-tagged fields. The endpoint's body limit is already on the request's body, so the parser's own read ends with a *http.MaxBytesError when the upload is over it.
func (b requestBinding) bindMultipart(c *gin.Context, value reflect.Value) error {
	if err := c.Request.ParseMultipartForm(multipartMemory); err != nil {
		return multipartError(err)
	}
	if c.Request.MultipartForm == nil ||
		len(c.Request.MultipartForm.Value)+len(c.Request.MultipartForm.File) == 0 {
		if b.required {
			return requiredBodyError()
		}
		return setFormValues(nil, value, b.form)
	}
	if err := setFormValues(url.Values(c.Request.MultipartForm.Value), value, b.form); err != nil {
		return err
	}
	for name, headers := range c.Request.MultipartForm.File {
		index, ok := b.file[name]
		if !ok {
			return &bindingError{
				status: http.StatusBadRequest,
				reason: fmt.Sprintf("http: the request body carries the unknown part %q", name),
			}
		}
		if len(headers) > 1 {
			return &bindingError{
				status: http.StatusBadRequest,
				reason: fmt.Sprintf("http: the multipart part %q is repeated", name),
			}
		}
		content, err := readFilePart(headers)
		if err != nil {
			return err
		}
		value.Field(index).SetBytes(content)
	}
	return nil
}

// setFormValues stores every form value in its declared field and refuses a
// key the declaration does not carry, and a repeated value for a field that is
// not a slice.
func setFormValues(values url.Values, value reflect.Value, fields map[string]int) error {
	for name, items := range values {
		index, ok := fields[name]
		if !ok {
			return &bindingError{
				status: http.StatusBadRequest,
				reason: fmt.Sprintf("http: the request body carries the unknown key %q", name),
			}
		}
		field := value.Field(index)
		if field.Kind() != reflect.Slice && len(items) > 1 {
			return &bindingError{
				status: http.StatusBadRequest,
				reason: fmt.Sprintf("http: the form field %q is repeated but the field is not a slice", name),
			}
		}
		if err := setValues(field, items); err != nil {
			return &bindingError{
				status: http.StatusBadRequest,
				reason: fmt.Sprintf("http: the form field %q has the wrong shape", name),
			}
		}
	}
	// A key the body leaves out takes the field's `default`.
	for name, index := range fields {
		if _, present := values[name]; present {
			continue
		}
		defaultValue, ok := value.Type().Field(index).Tag.Lookup("default")
		if !ok {
			continue
		}
		if err := setValues(value.Field(index), []string{defaultValue}); err != nil {
			return &bindingError{
				status: http.StatusBadRequest,
				reason: fmt.Sprintf("http: the form field %q has the wrong shape", name),
			}
		}
	}
	return nil
}

func readFilePart(headers []*multipart.FileHeader) ([]byte, error) {
	if len(headers) == 0 {
		return nil, nil
	}
	file, err := headers[0].Open()
	if err != nil {
		return nil, &bindingError{status: http.StatusBadRequest, reason: "http: a multipart part could not be read"}
	}
	defer func() { _ = file.Close() }()
	content, err := io.ReadAll(file)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, &bindingError{status: http.StatusRequestEntityTooLarge, reason: "http: the request body is over the endpoint's limit"}
		}
		return nil, &bindingError{status: http.StatusBadRequest, reason: "http: a multipart part could not be read"}
	}
	return content, nil
}

func multipartError(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return &bindingError{status: http.StatusRequestEntityTooLarge, reason: "http: the request body is over the endpoint's limit"}
	}
	return &bindingError{status: http.StatusBadRequest, reason: "http: the request body is not valid multipart data"}
}

func (b requestBinding) bindRaw(c *gin.Context, value reflect.Value) error {
	raw, err := readRequestBody(c)
	if err != nil {
		return err
	}
	if b.required && len(raw) == 0 {
		return requiredBodyError()
	}
	value.Field(b.raw).SetBytes(raw)
	return nil
}

func readRequestBody(c *gin.Context) ([]byte, error) {
	if c.Request.Body == nil {
		return nil, nil
	}
	raw, err := io.ReadAll(c.Request.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, &bindingError{status: http.StatusRequestEntityTooLarge, reason: "http: the request body is over the endpoint's limit"}
		}
		return nil, &bindingError{status: http.StatusBadRequest, reason: "http: the request body could not be read"}
	}
	return raw, nil
}

func writeFailure(c *gin.Context, operationID string, responses []Response, err error) {
	status := http.StatusInternalServerError
	problem := Problem{Status: status}
	matched := Response{}
	declared := false
	var failure Failure
	if errors.As(err, &failure) {
		if response, ok := responseOf(responses, failure.StatusCode()); ok {
			status = failure.StatusCode()
			problem = Problem{Status: status}
			matched, declared = response, true
		}
	}
	var carrier interface{ Problem() Problem }
	if errors.As(err, &carrier) {
		if named := carrier.Problem(); named.Status == status {
			problem = named
		}
	}
	if problem.Cause == nil {
		problem.Cause = err
	}
	if !declared {
		problem.Extensions = nil
	} else {
		fault, isFault := faultOf(err)
		if isFault {
			if reason := checkDynamicHeaders(fault.Headers, matched); reason != "" {
				replyDefect(c, operationID, reason)
				return
			}
		}
		if reason := checkProblemExtensions(problem.Extensions, matched); reason != "" {
			replyDefect(c, operationID, reason)
			return
		}
		if isFault {
			for _, header := range fault.Headers {
				c.Header(header.Name, header.Value)
			}
		}
	}
	recordReturnedFailure(c, operationID, status, declared, err)
	Fail(c, problem)
}

type returnedFailureDefect struct{}

func (returnedFailureDefect) Error() string {
	return "the operation handler returned an error its declaration does not answer"
}

func recordReturnedFailure(c *gin.Context, operationID string, status int, declared bool, err error) {
	ctx := c.Request.Context()
	ctxErr := ctx.Err()
	logger := log.FromContext(ctx)
	attrs := []any{"operation", operationID, "status", status, "error", err}
	failure := ReturnedFailure{Operation: operationID, Status: status, Declared: declared, Err: err}
	var level slog.Level
	var record bool
	if grader := failureGraderFrom(ctx); grader != nil {
		level, record = grader.GradeFailure(ctx, failure)
	} else {
		level, record = gradeReturnedFailure(ctxErr, failure)
	}
	if record {
		logger.Log(context.Background(), level, returnedFailureMessage(ctxErr, status, declared, err), attrs...)
	}
	if !declared && !returnedFailureAfterEnd(ctxErr, err) {
		_ = c.Error(returnedFailureDefect{})
	}
}

func returnedFailureAfterEnd(ctxErr error, err error) bool {
	return ctxErr != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded))
}

func returnedFailureMessage(ctxErr error, status int, declared bool, err error) string {
	switch {
	case returnedFailureAfterEnd(ctxErr, err):
		return "an operation's handler returned after its request context ended"
	case !declared:
		return "an operation's handler failed with an error its declaration does not answer, and the entry point answered 500"
	case status == http.StatusServiceUnavailable && errors.Is(err, ErrDraining):
		return "an operation's handler returned after the endpoint began to drain"
	case status >= http.StatusInternalServerError:
		return "an operation's handler failed with a declared server error"
	default:
		return "an operation's handler failed with a declared status below 500"
	}
}

const declaredFailuresContextKey = "speed.http.declared-failures"

func declaredResponses(responses []Response) map[int]Response {
	declared := make(map[int]Response, len(responses))
	for _, response := range responses {
		if _, exists := declared[response.Status]; !exists {
			declared[response.Status] = response
		}
	}
	return declared
}
