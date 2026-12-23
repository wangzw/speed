package manifest

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
)

// TestAPathRemainderMarkerBuildsAToolWithTheTrailingParameter checks that the
// marked trailing path parameter sets PathRemainder, keeps PathParams in
// template order, and leaves the input schema unchanged, while an unmarked
// operation leaves PathRemainder empty.
func TestAPathRemainderMarkerBuildsAToolWithTheTrailingParameter(t *testing.T) {
	build := func(marker bool) Tool {
		t.Helper()
		target := pathParameter("target")
		if marker {
			target[speedhttp.PathRemainderExtensionKey] = true
		}
		document := fragmentDocument(t, map[string]any{
			"/{tenant}/files/{target}": map[string]any{
				"get": unexportedOperation("files.read",
					[]any{pathParameter("tenant"), target},
					jsonResponses(map[string]any{"type": "object"})),
			},
		})
		built, err := BuildOperation([]core.Resource[speedhttp.Spec]{
			specResource("test.files", "api", speedhttp.ScopeTenants, document),
		}, "files.read", Options{DeclaredEndpoints: []string{"api"}})
		if err != nil {
			t.Fatalf("BuildOperation with marker %v returned %v", marker, err)
		}
		return built
	}
	marked := build(true)
	if marked.PathRemainder != "target" {
		t.Errorf("PathRemainder is %q, want target", marked.PathRemainder)
	}
	if !slices.Equal(marked.PathParams, []string{"tenant", "target"}) {
		t.Errorf("PathParams are %v, want [tenant target]", marked.PathParams)
	}
	if want := "/api/v1/tenants/{tenant}/files/{target}"; marked.Path != want {
		t.Errorf("Path is %q, want %q", marked.Path, want)
	}
	plain := build(false)
	if plain.PathRemainder != "" {
		t.Errorf("PathRemainder of an unmarked operation is %q, want empty", plain.PathRemainder)
	}
	if got, want := canonicalJSON(t, marked.Definition.InputSchema),
		canonicalJSON(t, plain.Definition.InputSchema); got != want {
		t.Errorf("the marker changed the input schema:\n%s\nwant\n%s", got, want)
	}
	if marked.Tenanted != plain.Tenanted || marked.Body != plain.Body ||
		marked.SuccessMediaType != plain.SuccessMediaType {
		t.Errorf("the marker changed the tool facts beyond PathRemainder: %+v vs %+v",
			marked, plain)
	}
}

// TestAMalformedPathRemainderMarkerIsUnsupported checks that a marker on a
// non-path or non-final parameter, a marker value other than true, more than one
// marker, and a marker on a tenant-addressed operation's tenant parameter make
// the operation unsupported.
func TestAMalformedPathRemainderMarkerIsUnsupported(t *testing.T) {
	pathWithMarker := func(name string, value any) map[string]any {
		parameter := pathParameter(name)
		parameter[speedhttp.PathRemainderExtensionKey] = value
		return parameter
	}
	queryWithMarker := func(name string, value any) map[string]any {
		parameter := queryParameter(name)
		parameter[speedhttp.PathRemainderExtensionKey] = value
		return parameter
	}
	cases := []struct {
		name       string
		path       string
		scope      speedhttp.Scope
		parameters []any
		want       string
	}{
		{
			name:       "on a query parameter",
			path:       "/items/{item}",
			scope:      speedhttp.ScopeSystem,
			parameters: []any{pathParameter("item"), queryWithMarker("filter", true)},
			want:       "not a path parameter",
		},
		{
			name:       "not the last segment",
			path:       "/files/{target}/{tail}",
			scope:      speedhttp.ScopeSystem,
			parameters: []any{pathWithMarker("target", true), pathParameter("tail")},
			want:       "last segment",
		},
		{
			name:       "value false",
			path:       "/files/{target}",
			scope:      speedhttp.ScopeSystem,
			parameters: []any{pathWithMarker("target", false)},
			want:       "other than",
		},
		{
			name:       "value string",
			path:       "/files/{target}",
			scope:      speedhttp.ScopeSystem,
			parameters: []any{pathWithMarker("target", "true")},
			want:       "other than",
		},
		{
			name:       "value null",
			path:       "/files/{target}",
			scope:      speedhttp.ScopeSystem,
			parameters: []any{pathWithMarker("target", nil)},
			want:       "other than",
		},
		{
			name:       "two markers",
			path:       "/files/{first}/{second}",
			scope:      speedhttp.ScopeSystem,
			parameters: []any{pathWithMarker("first", true), pathWithMarker("second", true)},
			want:       "more than one",
		},
		{
			name:       "the tenant parameter",
			path:       "/files/{tenant}",
			scope:      speedhttp.ScopeTenants,
			parameters: []any{pathWithMarker("tenant", true)},
			want:       "tenant",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			document := fragmentDocument(t, map[string]any{
				c.path: map[string]any{"get": unexportedOperation("files.read", c.parameters,
					jsonResponses(map[string]any{"type": "object"}))},
			})
			_, err := BuildOperation([]core.Resource[speedhttp.Spec]{
				specResource("test.files", "api", c.scope, document),
			}, "files.read", Options{DeclaredEndpoints: []string{"api"}})
			if !errors.Is(err, ErrUnsupportedOperation) {
				t.Fatalf("BuildOperation returned %v, want ErrUnsupportedOperation", err)
			}
			for _, want := range []string{`"files.read"`, `"test.files"`, c.want} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the error %q does not name %s", err, want)
				}
			}
		})
	}
}
