package mcp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	nethttp "net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/mcp/eventsclient"
)

const (
	streamHeartbeatDefault = 30 * time.Second
	streamHeartbeatMin     = 10 * time.Second
	streamHeartbeatMax     = 60 * time.Second

	streamMaxDurationMillis = int64((1<<63 - 1) / int64(time.Millisecond))
	streamMaxParsedDigits   = 15
)

// streamRequest is one events/stream request after its checks pass.
type streamRequest struct {
	id        jsonrpc.ID
	name      string
	arguments json.RawMessage // never empty
	cursor    *string         // nil starts from now
	maxAge    *time.Duration  // nil without a floor
	heartbeat time.Duration   // granted
}

// refusal is the answer to a request refused before any SSE output is written.
type refusal struct {
	status int
	text   string // a plain-text body, when err is nil
	err    *jsonrpc.Error
}

func isModern(r *nethttp.Request, message *jsonrpc.Request) bool {
	if r != nil {
		for _, version := range r.Header.Values(eventsclient.HeaderProtocolVersion) {
			if version >= eventsclient.ProtocolVersion {
				return true
			}
		}
	}
	if message == nil {
		return false
	}
	meta := streamRequestMeta(message.Params)
	raw, ok := meta[mcpsdk.MetaKeyProtocolVersion]
	if !ok {
		return false
	}
	version, ok := streamJSONString(raw)
	return ok && version >= eventsclient.ProtocolVersion
}

func checkStreamRequest(r *nethttp.Request, message *jsonrpc.Request,
	arguments func(name string) (*jsonschema.Resolved, bool),
) (streamRequest, *refusal) {
	request := streamRequest{id: message.ID}
	if baseMediaType(r.Header.Get("Content-Type")) != jsonMediaType {
		return request, &refusal{
			status: nethttp.StatusUnsupportedMediaType,
			text:   "Content-Type must be 'application/json'",
		}
	}
	if jsonOK, streamOK := streamAccepts(r.Header.Values("Accept")); !jsonOK || !streamOK {
		return request, &refusal{
			status: nethttp.StatusBadRequest,
			text:   "Accept must contain both 'application/json' and 'text/event-stream'",
		}
	}
	headerVersions := r.Header.Values(eventsclient.HeaderProtocolVersion)
	switch len(headerVersions) {
	case 0:
		return request, streamHeaderMismatch("the Mcp-Protocol-Version header is required")
	case 1:
		if headerVersions[0] == "" {
			return request, streamHeaderMismatch("the Mcp-Protocol-Version header is empty")
		}
	default:
		return request, streamHeaderMismatch(
			"the Mcp-Protocol-Version header must not be repeated")
	}
	headerVersion := headerVersions[0]

	var params streamRequestParams
	_ = json.Unmarshal(message.Params, &params)
	meta, metaOK := streamJSONObject(params.Meta)
	if !metaOK {
		return request, streamInvalidParams(
			fmt.Sprintf("missing or invalid _meta field %q", mcpsdk.MetaKeyProtocolVersion))
	}
	rawVersion, present := meta[mcpsdk.MetaKeyProtocolVersion]
	metaVersion, versionOK := streamJSONString(rawVersion)
	if !present || !versionOK || metaVersion == "" {
		return request, streamInvalidParams(
			fmt.Sprintf("missing or invalid _meta field %q", mcpsdk.MetaKeyProtocolVersion))
	}
	if headerVersion != metaVersion {
		return request, streamHeaderMismatch(fmt.Sprintf(
			"the Mcp-Protocol-Version header %q does not match _meta %s %q",
			headerVersion, mcpsdk.MetaKeyProtocolVersion, metaVersion))
	}
	if metaVersion != eventsclient.ProtocolVersion {
		data, _ := json.Marshal(mcpsdk.UnsupportedProtocolVersionData{
			Supported: []string{eventsclient.ProtocolVersion},
			Requested: metaVersion,
		})
		return request, refusalFor(&jsonrpc.Error{
			Code:    mcpsdk.CodeUnsupportedProtocolVersion,
			Message: fmt.Sprintf("protocol version %q is not supported", metaVersion),
			Data:    data,
		})
	}

	methodHeaders := r.Header.Values(eventsclient.HeaderMethod)
	switch len(methodHeaders) {
	case 0:
		return request, streamHeaderMismatch("the Mcp-Method header is required")
	case 1:
		if methodHeaders[0] != message.Method {
			return request, streamHeaderMismatch(fmt.Sprintf(
				"the Mcp-Method header %q does not match the method %q",
				methodHeaders[0], message.Method))
		}
	default:
		return request, streamHeaderMismatch("the Mcp-Method header must not be repeated")
	}

	if rawCapabilities, ok := meta[mcpsdk.MetaKeyClientCapabilities]; !ok ||
		!streamIsJSONObject(rawCapabilities) {
		return request, streamInvalidParams(fmt.Sprintf(
			"missing or invalid _meta field %q", mcpsdk.MetaKeyClientCapabilities))
	}
	if rawInfo, ok := meta[mcpsdk.MetaKeyClientInfo]; ok && !streamIsJSONObject(rawInfo) {
		return request, streamInvalidParams(fmt.Sprintf(
			"invalid _meta field %q", mcpsdk.MetaKeyClientInfo))
	}

	name, nameOK := streamJSONString(params.Name)
	if !nameOK {
		return request, streamInvalidParams("params.name must be a string")
	}
	request.name = name

	nameHeaders := r.Header.Values(eventsclient.HeaderName)
	switch len(nameHeaders) {
	case 0:
		return request, streamHeaderMismatch("the Mcp-Name header is required")
	case 1:
		decodedName, ok := streamDecodeHeaderValue(nameHeaders[0])
		if !ok {
			return request, streamHeaderMismatch(
				"the Mcp-Name header contains invalid Base64 encoding")
		}
		if decodedName != name {
			return request, streamHeaderMismatch(fmt.Sprintf(
				"the Mcp-Name header %q does not match params.name %q", decodedName, name))
		}
	default:
		return request, streamHeaderMismatch("the Mcp-Name header must not be repeated")
	}

	requestArguments, ok := streamArguments(params.Arguments)
	if !ok {
		return request, streamInvalidParams("params.arguments must be a JSON object")
	}
	cursor, ok := streamCursor(params.Cursor)
	if !ok {
		return request, streamInvalidParams(
			"params.cursor must be a string, null or absent")
	}
	maxAge, ok := streamMaxAge(params.MaxAgeMs)
	if !ok {
		return request, streamInvalidParams(
			"params.maxAgeMs must be an integer of at least 0")
	}
	heartbeat, ok := streamHeartbeat(params.HeartbeatMs)
	if !ok {
		return request, streamInvalidParams(
			"params.heartbeatMs must be an integer of at least 1")
	}

	var resolved *jsonschema.Resolved
	offered := false
	if arguments != nil {
		resolved, offered = arguments(name)
	}
	if !offered {
		return request, refusalFor(&jsonrpc.Error{
			Code:    eventsclient.CodeNotFound,
			Message: fmt.Sprintf("the server does not offer the event type %q", name),
			Data:    json.RawMessage(`{"kind":"event"}`),
		})
	}
	if resolved == nil {
		return request, refusalFor(&jsonrpc.Error{
			Code:    jsonrpc.CodeInternalError,
			Message: "the event type has no argument schema",
		})
	}
	var instance map[string]any
	if err := json.Unmarshal(requestArguments, &instance); err != nil {
		return request, streamInvalidParams(
			"the subscription arguments must be a JSON object")
	}
	if err := resolved.Validate(instance); err != nil {
		return request, streamInvalidParams(
			"the subscription arguments do not satisfy the event type's schema")
	}
	root := resolved.Schema()
	for name := range instance {
		if _, declared := root.Properties[name]; !declared {
			return request, streamInvalidParams(
				"the subscription arguments carry a property the event type does not declare")
		}
	}

	request.arguments = requestArguments
	request.cursor = cursor
	request.maxAge = maxAge
	request.heartbeat = heartbeat
	return request, nil
}

// refusalFor gives err's code its HTTP status.
func refusalFor(err *jsonrpc.Error) *refusal {
	if err == nil {
		return nil
	}
	status := nethttp.StatusOK
	switch err.Code {
	case mcpsdk.CodeHeaderMismatch, mcpsdk.CodeUnsupportedProtocolVersion,
		jsonrpc.CodeInvalidParams:
		status = nethttp.StatusBadRequest
	case eventsclient.CodeNotFound, eventsclient.CodeForbidden, jsonrpc.CodeInternalError:
		status = nethttp.StatusOK
	}
	return &refusal{status: status, err: err}
}

func (f *refusal) write(w nethttp.ResponseWriter, id jsonrpc.ID) {
	if f == nil {
		return
	}
	if f.err == nil {
		writeRefusalText(w, f.status, f.text)
		return
	}
	body, err := jsonrpc.EncodeMessage(&jsonrpc.Response{ID: id, Error: f.err})
	if err != nil {
		writeRefusalText(w, nethttp.StatusInternalServerError, "the refusal could not be encoded")
		return
	}
	w.Header().Set("Content-Type", jsonMediaType)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(f.status)
	_, _ = w.Write(body)
	flushRefusal(w)
}

func writeRefusalText(w nethttp.ResponseWriter, status int, text string) {
	body := text + "\n"
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
	flushRefusal(w)
}

func flushRefusal(w nethttp.ResponseWriter) {
	_ = nethttp.NewResponseController(w).Flush()
}

type streamRequestParams struct {
	Meta        json.RawMessage `json:"_meta"`
	Name        json.RawMessage `json:"name"`
	Arguments   json.RawMessage `json:"arguments"`
	Cursor      json.RawMessage `json:"cursor"`
	MaxAgeMs    json.RawMessage `json:"maxAgeMs"`
	HeartbeatMs json.RawMessage `json:"heartbeatMs"`
}

func streamRequestMeta(params json.RawMessage) map[string]json.RawMessage {
	var decoded struct {
		Meta json.RawMessage `json:"_meta"`
	}
	if json.Unmarshal(params, &decoded) != nil {
		return nil
	}
	meta, _ := streamJSONObject(decoded.Meta)
	return meta
}

func streamHeaderMismatch(message string) *refusal {
	return refusalFor(&jsonrpc.Error{Code: mcpsdk.CodeHeaderMismatch, Message: message})
}

func streamInvalidParams(message string) *refusal {
	return refusalFor(&jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: message})
}

func streamAccepts(values []string) (jsonOK, streamOK bool) {
	for _, value := range values {
		for _, raw := range strings.Split(value, ",") {
			token := strings.TrimSpace(raw)
			base, _, _ := strings.Cut(token, ";")
			switch strings.ToLower(strings.TrimSpace(base)) {
			case "application/json", "application/*":
				jsonOK = true
			case "text/event-stream", "text/*":
				streamOK = true
			case "*/*":
				jsonOK = true
				streamOK = true
			}
		}
	}
	return jsonOK, streamOK
}

func streamJSONObject(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &object); err != nil {
		return nil, false
	}
	return object, true
}

func streamIsJSONObject(raw json.RawMessage) bool {
	_, ok := streamJSONObject(raw)
	return ok
}

func streamJSONString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return "", false
	}
	return value, true
}

func streamDecodeHeaderValue(value string) (string, bool) {
	if rest, ok := strings.CutPrefix(value, "=?base64?"); ok {
		if payload, ok := strings.CutSuffix(rest, "?="); ok {
			decoded, err := base64.StdEncoding.DecodeString(payload)
			if err != nil {
				return "", false
			}
			return string(decoded), true
		}
	}
	return value, true
}

func streamArguments(raw json.RawMessage) (json.RawMessage, bool) {
	if len(raw) == 0 {
		return json.RawMessage(`{}`), true
	}
	if _, ok := streamJSONObject(raw); !ok {
		return nil, false
	}
	return raw, true
}

func streamCursor(raw json.RawMessage) (*string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, true
	}
	value, ok := streamJSONString(trimmed)
	if !ok {
		return nil, false
	}
	return &value, true
}

func streamMaxAge(raw json.RawMessage) (*time.Duration, bool) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, true
	}
	value, ok := streamJSONInteger(raw)
	if !ok || value.Sign() < 0 {
		return nil, false
	}
	ms := value.Int64()
	if ms > streamMaxDurationMillis {
		return nil, true
	}
	duration := time.Duration(ms) * time.Millisecond
	return &duration, true
}

func streamHeartbeat(raw json.RawMessage) (time.Duration, bool) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return streamHeartbeatDefault, true
	}
	value, ok := streamJSONInteger(raw)
	if !ok || value.Sign() <= 0 {
		return 0, false
	}
	ms := value.Int64()
	switch {
	case ms < int64(streamHeartbeatMin/time.Millisecond):
		return streamHeartbeatMin, true
	case ms > int64(streamHeartbeatMax/time.Millisecond):
		return streamHeartbeatMax, true
	default:
		return time.Duration(ms) * time.Millisecond, true
	}
}

// streamJSONInteger parses a JSON number whose mathematical value is an
// integer. Its magnitude is capped at 10^15, beyond every bound this file
// compares a value with, so a large exponent or digit string cannot allocate
// an arbitrarily large integer.
func streamJSONInteger(raw json.RawMessage) (*big.Int, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, false
	}
	number, ok := value.(json.Number)
	if !ok {
		return nil, false
	}
	return streamParseInteger(number.String())
}

func streamParseInteger(s string) (*big.Int, bool) {
	negative := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")

	exponent := int64(0)
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		var ok bool
		exponent, ok = streamParseExponent(s[i+1:])
		if !ok {
			return nil, false
		}
		s = s[:i]
	}

	intPart, fracPart, _ := strings.Cut(s, ".")
	digits := strings.TrimLeft(intPart+fracPart, "0")
	if digits == "" {
		return big.NewInt(0), true
	}
	scale := exponent - int64(len(fracPart))
	if scale < 0 {
		drop := -scale
		if drop > int64(len(digits)) {
			return nil, false
		}
		for _, digit := range digits[len(digits)-int(drop):] {
			if digit != '0' {
				return nil, false
			}
		}
		digits = digits[:len(digits)-int(drop)]
		scale = 0
	}
	if int64(len(digits))+scale > streamMaxParsedDigits {
		capped := big.NewInt(1_000_000_000_000_000)
		if negative {
			capped.Neg(capped)
		}
		return capped, true
	}
	full := digits
	if scale > 0 {
		full += strings.Repeat("0", int(scale))
	}
	value, ok := new(big.Int).SetString(full, 10)
	if !ok {
		return nil, false
	}
	if negative {
		value.Neg(value)
	}
	return value, true
}

func streamParseExponent(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	sign := int64(1)
	switch s[0] {
	case '+':
		s = s[1:]
	case '-':
		sign = -1
		s = s[1:]
	}
	if s == "" {
		return 0, false
	}
	var value int64
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		if value < 1_000_000_000 {
			value = value*10 + int64(s[i]-'0')
			if value > 1_000_000_000 {
				value = 1_000_000_000
			}
		}
	}
	return sign * value, true
}
