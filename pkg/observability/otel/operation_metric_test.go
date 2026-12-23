package otel

import (
	"context"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	speedhttp "github.com/vislake/speed/pkg/http"
)

// operationMetricAttributes returns the attributes of the single data point the
// named histogram carries.
func operationMetricAttributes(t *testing.T, reader *sdkmetric.ManualReader, name string) attribute.Set {
	t.Helper()
	m, ok := metricOf(t, reader, name)
	if !ok {
		t.Fatalf("no %s was recorded", name)
	}
	switch data := m.Data.(type) {
	case metricdata.Histogram[float64]:
		if len(data.DataPoints) != 1 {
			t.Fatalf("%s has %d data points, want 1", name, len(data.DataPoints))
		}
		return data.DataPoints[0].Attributes
	case metricdata.Histogram[int64]:
		if len(data.DataPoints) != 1 {
			t.Fatalf("%s has %d data points, want 1", name, len(data.DataPoints))
		}
		return data.DataPoints[0].Attributes
	default:
		t.Fatalf("%s carries %T, want a histogram", name, m.Data)
		return attribute.Set{}
	}
}

// operationRoute registers an operation route that declares operationID at
// path and runs handle, when given, inside the bound operation handler.
func operationRoute(operationID, path string, handle func()) func(speedhttp.Endpoint) {
	operation := speedhttp.NewOperation[struct{}, struct{}](
		operationID, http.MethodGet, path, "", "", nil,
		[]speedhttp.Response{{Status: http.StatusNoContent, Description: "No content"}},
	)
	return func(ep speedhttp.Endpoint) {
		ep.Route(operation.Method, operation.Path, operation.Handle(func(context.Context, struct{}) (struct{}, error) {
			if handle != nil {
				handle()
			}
			return struct{}{}, nil
		}))
	}
}

func requestMetricNames() []string {
	return []string{requestDurationName, requestBodySizeName, responseBodySizeName}
}

// TestTheRequestMetricsCarryTheOperationIDFromTheRoute pins that every request
// histogram records the operation ID declared by the matched operation route.
func TestTheRequestMetricsCarryTheOperationIDFromTheRoute(t *testing.T) {
	const id = "orders.read"
	p, rec, reader := layerUnderTest(t)
	serve(t, p, operationRoute(id, "/orders", nil), func(h *entryHost) {
		if got := h.status(t, http.MethodGet, "/orders"); got != http.StatusNoContent {
			t.Fatalf("the operation answered %d, want 204", got)
		}
	})

	for _, name := range requestMetricNames() {
		attrs := operationMetricAttributes(t, reader, name)
		got, ok := attrs.Value(attribute.Key("speed.operation.id"))
		if !ok {
			t.Errorf("%s carries no speed.operation.id, want %q: %v", name, id, attrs.ToSlice())
			continue
		}
		if got.AsString() != id {
			t.Errorf("%s records speed.operation.id=%q, want %q", name, got.AsString(), id)
		}
	}

	spans := rec.recorded()
	if len(spans) != 1 {
		t.Fatalf("the layer ended %d spans, want 1", len(spans))
	}
	spanAttrs := attribute.NewSet(spans[0].Attributes()...)
	if v, ok := spanAttrs.Value(attribute.Key("speed.operation.id")); ok {
		t.Errorf("the span carries speed.operation.id=%q, want the attribute on the request metrics only", v.AsString())
	}
}

// TestAPlainRouteRecordsNoOperationIDOnTheRequestMetrics pins that a route
// registered without an operation carries no operation ID.
func TestAPlainRouteRecordsNoOperationIDOnTheRequestMetrics(t *testing.T) {
	p, _, reader := layerUnderTest(t)
	serve(t, p, routes{
		{http.MethodGet, "/plain"}: func(c *gin.Context) { c.Status(http.StatusNoContent) },
	}.register, func(h *entryHost) {
		if got := h.status(t, http.MethodGet, "/plain"); got != http.StatusNoContent {
			t.Fatalf("the plain route answered %d, want 204", got)
		}
	})

	for _, name := range requestMetricNames() {
		attrs := operationMetricAttributes(t, reader, name)
		if v, ok := attrs.Value(attribute.Key("speed.operation.id")); ok {
			t.Errorf("%s records speed.operation.id=%q for a plain route, want the attribute absent", name, v.AsString())
		}
	}
}

// TestAnUnmatchedRouteRecordsNoOperationIDOnTheRequestMetrics pins that a
// request matching no route carries no operation ID.
func TestAnUnmatchedRouteRecordsNoOperationIDOnTheRequestMetrics(t *testing.T) {
	p, _, reader := layerUnderTest(t)
	serve(t, p, routes{{http.MethodGet, "/x"}: func(*gin.Context) {}}.register, func(h *entryHost) {
		if got := h.status(t, http.MethodGet, "/missing"); got != http.StatusNotFound {
			t.Fatalf("a request matching no route was answered %d, want 404", got)
		}
	})

	for _, name := range requestMetricNames() {
		attrs := operationMetricAttributes(t, reader, name)
		if v, ok := attrs.Value(attribute.Key("speed.operation.id")); ok {
			t.Errorf("%s records speed.operation.id=%q for an unmatched route, want the attribute absent", name, v.AsString())
		}
	}
}

// TestAPanickingOperationIsRecordedAs500WithTheOperationID pins that a request
// whose operation handler panics is still recorded under its operation ID.
func TestAPanickingOperationIsRecordedAs500WithTheOperationID(t *testing.T) {
	const id = "orders.explode"
	p, _, reader := layerUnderTest(t)
	serve(t, p, operationRoute(id, "/explode", func() { panic("boom") }), func(h *entryHost) {
		if got := h.status(t, http.MethodGet, "/explode"); got != http.StatusInternalServerError {
			t.Fatalf("the panicking operation answered %d, want 500", got)
		}
	})

	for _, name := range requestMetricNames() {
		attrs := operationMetricAttributes(t, reader, name)
		if got := attributeOf(t, attrs, "http.response.status_code"); got != "500" {
			t.Errorf("%s records status %q for a panicking operation, want 500", name, got)
		}
		got, ok := attrs.Value(attribute.Key("speed.operation.id"))
		if !ok || got.AsString() != id {
			t.Errorf("%s records speed.operation.id=%q (present=%t), want %q", name, got.AsString(), ok, id)
		}
	}
}

// TestADeclaredEmptyOperationIDIsRecordedAsAnEmptyValue pins that an operation
// declaring an empty ID writes the attribute with an empty value.
func TestADeclaredEmptyOperationIDIsRecordedAsAnEmptyValue(t *testing.T) {
	p, _, reader := layerUnderTest(t)
	serve(t, p, operationRoute("", "/empty", nil), func(h *entryHost) {
		if got := h.status(t, http.MethodGet, "/empty"); got != http.StatusNoContent {
			t.Fatalf("the operation answered %d, want 204", got)
		}
	})

	for _, name := range requestMetricNames() {
		attrs := operationMetricAttributes(t, reader, name)
		got, ok := attrs.Value(attribute.Key("speed.operation.id"))
		if !ok {
			t.Errorf("%s carries no speed.operation.id, want an empty value present", name)
			continue
		}
		if got.AsString() != "" {
			t.Errorf("%s records speed.operation.id=%q, want an empty value", name, got.AsString())
		}
	}
}
