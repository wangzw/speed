package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/credential"
	speedhttp "github.com/vislake/speed/pkg/http"
)

type sentinelCase struct {
	err    error
	status int
	code   string
}

func sentinelCases() map[string]sentinelCase {
	return map[string]sentinelCase{
		"ErrNotFound":          {credential.ErrNotFound, 404, "not-found"},
		"ErrNotPermitted":      {credential.ErrNotPermitted, 404, "not-found"},
		"ErrUnavailable":       {credential.ErrUnavailable, 404, "not-found"},
		"ErrInvalidUse":        {credential.ErrInvalidUse, 400, "invalid"},
		"ErrInvalidSpec":       {credential.ErrInvalidSpec, 400, "invalid"},
		"ErrUnknownKind":       {credential.ErrUnknownKind, 400, "invalid"},
		"ErrUnknownKey":        {credential.ErrUnknownKey, 400, "invalid"},
		"ErrNameTaken":         {credential.ErrNameTaken, 409, "name-taken"},
		"ErrIDTaken":           {credential.ErrIDTaken, 409, "id-taken"},
		"ErrInUse":             {credential.ErrInUse, 409, "in-use"},
		"ErrQuotaExceeded":     {credential.ErrQuotaExceeded, 409, "quota-exceeded"},
		"ErrAccountChange":     {credential.ErrAccountChange, 409, "account-changed"},
		"ErrPending":           {credential.ErrPending, 409, "authorization-busy"},
		"ErrAuthFailed":        {credential.ErrAuthFailed, 409, "authorization-failed"},
		"ErrAddressNotAllowed": {credential.ErrAddressNotAllowed, 502, "address-not-allowed"},
		"ErrUpstream":          {credential.ErrUpstream, 502, "upstream"},
		"ErrRejected":          {credential.ErrRejected, 502, "upstream"},
		"ErrBadParams":         {credential.ErrBadParams, 502, "upstream"},
		"ErrUnsupported":       {credential.ErrUnsupported, 501, "unsupported"},
	}
}

// declaredSentinels reads the credential package's sources and returns the
// name of every Err variable it declares.
func declaredSentinels(t *testing.T) []string {
	t.Helper()
	dir := ".."
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("reading the credential package: %v", err)
	}
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, name), nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", name, err)
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.VAR {
				continue
			}
			for _, spec := range gen.Specs {
				for _, ident := range spec.(*ast.ValueSpec).Names {
					if strings.HasPrefix(ident.Name, "Err") {
						names = append(names, ident.Name)
					}
				}
			}
		}
	}
	slices.Sort(names)
	return names
}

// answerOf writes the fault inside err as the entry point would and returns the
// status and the decoded problem document.
func answerOf(t *testing.T, err error) (int, map[string]any) {
	t.Helper()
	var fault speedhttp.Fault
	if !errors.As(err, &fault) {
		t.Fatalf("%v is not a fault", err)
	}
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	speedhttp.Fail(c, fault.Problem())
	var document map[string]any
	if decodeErr := json.Unmarshal(recorder.Body.Bytes(), &document); decodeErr != nil {
		t.Fatalf("decoding the answer %q: %v", recorder.Body.String(), decodeErr)
	}
	return recorder.Code, document
}

func discardLogger() *slog.Logger { return slog.New(slog.DiscardHandler) }

// TestErrorMappingCoversSentinels checks that every sentinel the credential
// package declares maps to the documented status and error class, and that the
// mapping table names no sentinel the package no longer has.
func TestErrorMappingCoversSentinels(t *testing.T) {
	cases := sentinelCases()
	declared := declaredSentinels(t)
	if len(declared) != 19 {
		t.Errorf("the credential package declares %d sentinels, want 19: %v", len(declared), declared)
	}
	for _, name := range declared {
		c, mapped := cases[name]
		if !mapped {
			t.Errorf("%s has no mapping in this test; map it in the admin error table and here", name)
			continue
		}
		fault, ok := faultOf(c.err)
		if !ok {
			t.Errorf("%s is not covered by the error table", name)
			continue
		}
		status, document := answerOf(t, failureOf(discardLogger(), "test", c.err))
		wantType := "urn:speed:credential:" + c.code
		if fault.Status != c.status || fault.Type != wantType || status != c.status || document["type"] != wantType {
			t.Errorf("%s answers %d %v (fault %d %q), want %d %s", name, status, document["type"], fault.Status, fault.Type, c.status, wantType)
		}
	}
	for name := range cases {
		if !slices.Contains(declared, name) {
			t.Errorf("the test maps %s, which the credential package does not declare", name)
		}
	}

	classes := map[string]bool{}
	for _, c := range cases {
		if c.code != "id-taken" {
			classes[c.code] = true
		}
	}
	classes["user-required"] = true
	if len(classes) != 12 {
		t.Errorf("the mapping reaches %d error classes, want the 12 of the contract: %v", len(classes), classes)
	}
	status, document := answerOf(t, userRequired())
	if status != http.StatusForbidden || document["type"] != "urn:speed:credential:user-required" {
		t.Errorf("user-required answers %d %v", status, document["type"])
	}
	status, document = answerOf(t, invalidRequest())
	if status != http.StatusBadRequest || document["type"] != "urn:speed:credential:invalid" {
		t.Errorf("an invalid request answers %d %v", status, document["type"])
	}
}

// TestErrorMappingUnwrapsWrapped checks that a sentinel wrapped by the core, by
// fmt.Errorf or by errors.Join maps like the bare sentinel, and that a fault
// already built by a handler is passed through unchanged.
func TestErrorMappingUnwrapsWrapped(t *testing.T) {
	for name, c := range sentinelCases() {
		for label, wrapped := range map[string]error{
			"fmt":  fmt.Errorf("creating the credential: %w", c.err),
			"join": errors.Join(errors.New("context"), c.err),
			"deep": fmt.Errorf("outer: %w", fmt.Errorf("inner: %w", c.err)),
		} {
			status, document := answerOf(t, failureOf(discardLogger(), "test", wrapped))
			if status != c.status || document["type"] != "urn:speed:credential:"+c.code {
				t.Errorf("%s wrapped by %s answers %d %v, want %d %s", name, label, status, document["type"], c.status, c.code)
			}
		}
	}

	existing := speedhttp.Fault{Status: http.StatusServiceUnavailable}
	if got := failureOf(discardLogger(), "test", fmt.Errorf("audit: %w", existing)); !reflect.DeepEqual(got, existing) {
		t.Errorf("a wrapped fault became %v, want it unchanged", got)
	}
}

// TestErrorMappingPrefersIDTakenOverInvalidSpec checks that an error wrapping
// both ErrIDTaken and ErrInvalidSpec, as the manager answers a reused ID,
// is a 409 id-taken and not a 400 invalid.
func TestErrorMappingPrefersIDTakenOverInvalidSpec(t *testing.T) {
	both := fmt.Errorf("%w: the ID x is still referenced: %w", credential.ErrIDTaken, credential.ErrInvalidSpec)
	status, document := answerOf(t, failureOf(discardLogger(), "test", both))
	if status != http.StatusConflict || document["type"] != "urn:speed:credential:id-taken" {
		t.Errorf("an error wrapping ErrIDTaken and ErrInvalidSpec answers %d %v, want 409 id-taken", status, document["type"])
	}
}

// TestUnmappedErrorIs500WithoutCause checks that an error outside the table is
// answered as a bare 500 whose cause reaches the log and not the answer.
func TestUnmappedErrorIs500WithoutCause(t *testing.T) {
	const cause = "dial tcp 10.9.8.7:5432: password=hunter2"
	var logged bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logged, nil))

	err := failureOf(logger, "creating a credential", errors.New(cause))
	status, document := answerOf(t, err)
	if status != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", status)
	}
	if document["type"] != "about:blank" {
		t.Errorf("type = %v, want no class", document["type"])
	}
	raw, marshalErr := json.Marshal(document)
	if marshalErr != nil {
		t.Fatalf("encoding the answer: %v", marshalErr)
	}
	for _, text := range []string{err.Error(), string(raw)} {
		if strings.Contains(text, "hunter2") || strings.Contains(text, "10.9.8.7") {
			t.Errorf("the cause reaches the answer: %s", text)
		}
	}
	if !strings.Contains(logged.String(), cause) || !strings.Contains(logged.String(), "creating a credential") {
		t.Errorf("the log lacks the operation or the cause: %s", logged.String())
	}

	logged.Reset()
	_ = failureOf(logger, "reading", credential.ErrNotFound)
	if logged.Len() != 0 {
		t.Errorf("a mapped error was logged as a failure: %s", logged.String())
	}
}
