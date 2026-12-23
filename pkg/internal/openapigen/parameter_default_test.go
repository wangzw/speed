package openapigen

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"

	speedhttp "github.com/vislake/speed/pkg/http"
)

type defaultedParameterInput struct {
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

type defaultedParameterObservation struct {
	N       int
	Small   int8
	Flag    bool
	Name    string
	Count   *int64
	Enabled *bool
	Header  string
	Limit   int
	Cookie  string
	TTL     int
}

// TestAPublishedParameterDefaultEqualsTheValueBindingApplies holds the contract between the
// fragment and the handler: for each parameter, the schema default decoded from JSON equals the
// value the handler observes when the request leaves the parameter out, and a pointer query
// parameter publishes its element type rather than a nullable schema.
func TestAPublishedParameterDefaultEqualsTheValueBindingApplies(t *testing.T) {
	operation := speedhttp.NewOperation[defaultedParameterInput, struct{}](
		"the.module.defaults", http.MethodGet, "/items", "", "", nil,
		[]speedhttp.Response{{Status: http.StatusNoContent, Description: "No content"}},
	)
	doc := generate(t, speedhttp.Operations{operation})
	parameters := parametersOf(t, operationOf(t, doc))

	var observed defaultedParameterObservation
	handler := operation.Handle(func(_ context.Context, in defaultedParameterInput) (struct{}, error) {
		observed = defaultedParameterObservation(in)
		return struct{}{}, nil
	})
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Handle(http.MethodGet, "/items", handler)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/items", nil))
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("the request answered %d, want %d: %s",
			recorder.Code, http.StatusNoContent, recorder.Body.String())
	}

	values := map[string]any{
		"n":       observed.N,
		"small":   observed.Small,
		"flag":    observed.Flag,
		"name":    observed.Name,
		"count":   observed.Count,
		"enabled": observed.Enabled,
		"X-Name":  observed.Header,
		"X-Limit": observed.Limit,
		"token":   observed.Cookie,
		"ttl":     observed.TTL,
	}
	for name, value := range values {
		parameter, ok := parameters[name]
		if !ok {
			t.Errorf("the operation publishes no %q parameter: %v", name, parameters)
			continue
		}
		schema, ok := parameter["schema"].(map[string]any)
		if !ok {
			t.Errorf("the %q parameter schema reads %v", name, parameter["schema"])
			continue
		}
		published, ok := schema["default"]
		if !ok {
			t.Errorf("the %q parameter schema carries no default: %v", name, schema)
			continue
		}
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("encoding the observed %q value: %v", name, err)
		}
		var applied any
		if err := json.Unmarshal(raw, &applied); err != nil {
			t.Fatalf("decoding the observed %q value: %v", name, err)
		}
		if !reflect.DeepEqual(published, applied) {
			t.Errorf("the %q parameter publishes default %v (%T), but the handler observes %v (%T)",
				name, published, published, applied, applied)
		}
	}
	for name, wantType := range map[string]string{"count": "integer", "enabled": "boolean"} {
		parameter := parameters[name]
		schema := parameter["schema"].(map[string]any)
		if schema["type"] != wantType {
			t.Errorf("the %q pointer parameter schema reads %v, want type %s", name, schema, wantType)
		}
		if _, nullable := schema["nullable"]; nullable {
			t.Errorf("the %q pointer parameter schema is marked nullable: %v", name, schema)
		}
	}
}
