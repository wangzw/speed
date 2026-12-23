package prometheus_test

import (
	"context"
	"errors"
	"fmt"
	nethttp "net/http"
	"strings"
	"testing"

	metricnoop "go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/observability"
)

// suppliedOTelProviders is a foreign assembler instance for the otel module.
type suppliedOTelProviders struct {
	tracenoop.TracerProvider
	metricnoop.MeterProvider
}

func recordAndCheckScrape(t *testing.T, ctx context.Context, reg *core.Registry, value int64) error {
	t.Helper()
	mp, err := core.Resolve[observability.MeterProvider](reg)
	if err != nil {
		return err
	}
	counter, err := mp.Meter("prom.test").Int64Counter(probeCounterName)
	if err != nil {
		return err
	}
	counter.Add(ctx, value)
	return checkScrape(t, reg, value)
}

func checkScrape(t *testing.T, reg *core.Registry, want int64) error {
	t.Helper()
	status, header, respBody := get(t, newClient(), listenerBase(t, reg, "ops")+"/metrics")
	if status != nethttp.StatusOK {
		return fmt.Errorf("GET /metrics answered %d, want 200", status)
	}
	contentType := header.Get("Content-Type")
	if !strings.HasPrefix(contentType, "text/plain") || !strings.Contains(contentType, "version=") {
		return fmt.Errorf("GET /metrics answered content type %q, want a Prometheus text type", contentType)
	}
	value, ok := metricValue(respBody, probeCounterExport)
	if !ok {
		return fmt.Errorf("the exposition %q carries no %s sample", respBody, probeCounterExport)
	}
	if wantText := fmt.Sprintf("%d", want); value != wantText {
		return fmt.Errorf("%s is %q in the exposition, want %s", probeCounterExport, value, wantText)
	}
	return nil
}

// TestThePrometheusExitServesTheMetricsOnTheDefaultPath checks that a real
// assembly answers GET /metrics with the Prometheus text format carrying a
// counter recorded through the delivered meter provider.
func TestThePrometheusExitServesTheMetricsOnTheDefaultPath(t *testing.T) {
	body := singleEndpointBody(map[string]any{"endpoints": []string{"ops"}})
	err := driveAssembly(t, body, assemblySpec{
		depth: core.StageServe,
		action: func(ctx context.Context, reg *core.Registry) error {
			return recordAndCheckScrape(t, ctx, reg, 3)
		},
	})
	if err != nil {
		t.Fatalf("driving the assembly: %v", err)
	}
}

// TestConfigurationMovesThePrometheusRoute checks that the endpoints list and
// the path decide which listener and path answer the scrape.
func TestConfigurationMovesThePrometheusRoute(t *testing.T) {
	body := makeBody(
		map[string]string{"ops": "127.0.0.1:0", "admin": "127.0.0.1:0"},
		map[string]endpointSpec{
			"ops":   {listener: "ops"},
			"admin": {listener: "admin"},
		},
		map[string]any{"endpoints": []string{"admin"}, "path": "/scrape"},
	)
	err := driveAssembly(t, body, assemblySpec{
		depth: core.StageServe,
		action: func(_ context.Context, reg *core.Registry) error {
			client := newClient()
			admin := listenerBase(t, reg, "admin")
			ops := listenerBase(t, reg, "ops")
			if status, _, _ := get(t, client, admin+"/scrape"); status != nethttp.StatusOK {
				return fmt.Errorf("GET %s/scrape answered %d, want 200", admin, status)
			}
			if status, _, _ := get(t, client, admin+"/metrics"); status != nethttp.StatusNotFound {
				return fmt.Errorf("GET %s/metrics answered %d, want 404", admin, status)
			}
			if status, _, _ := get(t, client, ops+"/scrape"); status != nethttp.StatusNotFound {
				return fmt.Errorf("GET %s/scrape answered %d, want 404 on the unnamed endpoint", ops, status)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("driving the assembly: %v", err)
	}
}

// TestAnUndeclaredEndpointNameFailsStartup checks that an undeclared name and
// the wildcard both fail startup with ErrUnknownEndpoint and name the key.
func TestAnUndeclaredEndpointNameFailsStartup(t *testing.T) {
	for _, name := range []string{"missing", "*"} {
		t.Run(name, func(t *testing.T) {
			body := singleEndpointBody(map[string]any{"endpoints": []string{name}})
			err := driveAssembly(t, body, assemblySpec{depth: core.StageInit})
			if err == nil {
				t.Fatalf("startup accepted the endpoint name %q", name)
			}
			if !errors.Is(err, speedhttp.ErrUnknownEndpoint) {
				t.Errorf("the failure %v does not wrap %v", err, speedhttp.ErrUnknownEndpoint)
			}
			for _, want := range []string{"observability.prometheus.endpoints", name} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the failure %q does not name %q", err, want)
				}
			}
		})
	}
}

// TestADuplicatedEndpointNameMountsOnce checks that a repeated endpoint name
// still starts and serves the route.
func TestADuplicatedEndpointNameMountsOnce(t *testing.T) {
	body := singleEndpointBody(map[string]any{"endpoints": []string{"ops", "ops"}})
	err := driveAssembly(t, body, assemblySpec{
		depth: core.StageServe,
		action: func(_ context.Context, reg *core.Registry) error {
			if status, _, _ := get(t, newClient(), listenerBase(t, reg, "ops")+"/metrics"); status != nethttp.StatusOK {
				return fmt.Errorf("GET /metrics answered %d, want 200", status)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("driving the assembly: %v", err)
	}
}

// TestTwoAssembliesInOneProcessDoNotCollide checks that two assemblies online
// at the same time each serve only the metrics recorded through their own
// meter provider.
func TestTwoAssembliesInOneProcessDoNotCollide(t *testing.T) {
	body := singleEndpointBody(map[string]any{"endpoints": []string{"ops"}})
	err := driveAssembly(t, body, assemblySpec{
		depth: core.StageServe,
		action: func(ctx context.Context, outer *core.Registry) error {
			if err := recordAndCheckScrape(t, ctx, outer, 3); err != nil {
				return fmt.Errorf("the first assembly: %w", err)
			}
			err := driveAssembly(t, body, assemblySpec{
				depth: core.StageServe,
				action: func(ctx context.Context, inner *core.Registry) error {
					if err := recordAndCheckScrape(t, ctx, inner, 5); err != nil {
						return fmt.Errorf("the second assembly: %w", err)
					}
					if err := checkScrape(t, outer, 3); err != nil {
						return fmt.Errorf("the first assembly while the second is online: %w", err)
					}
					return nil
				},
			})
			if err != nil {
				return fmt.Errorf("the second assembly: %w", err)
			}
			return checkScrape(t, outer, 3)
		},
	})
	if err != nil {
		t.Fatalf("driving the assemblies: %v", err)
	}
}

// TestASuppliedAssemblerAnswersWithNoMetricSample checks that when the host
// supplied the otel assembler instance, the route answers 200 with no metric
// sample because no meter provider attaches the reader.
func TestASuppliedAssemblerAnswersWithNoMetricSample(t *testing.T) {
	body := singleEndpointBody(map[string]any{"endpoints": []string{"ops"}})
	err := driveAssembly(t, body, assemblySpec{
		depth:        core.StageServe,
		suppliedOTel: suppliedOTelProviders{},
		action: func(_ context.Context, reg *core.Registry) error {
			status, _, respBody := get(t, newClient(), listenerBase(t, reg, "ops")+"/metrics")
			if status != nethttp.StatusOK {
				return fmt.Errorf("GET /metrics answered %d, want 200", status)
			}
			if samples := metricSamples(respBody); len(samples) != 0 {
				return fmt.Errorf("GET /metrics answered %q, want no metric sample", respBody)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("driving the assembly: %v", err)
	}
}

// TestWithoutTheAssemblerTheRouteAnswersWithNoMetricSample checks that the
// route still answers when no meter provider attaches the reader, with no
// metric sample in the body.
func TestWithoutTheAssemblerTheRouteAnswersWithNoMetricSample(t *testing.T) {
	body := singleEndpointBody(map[string]any{"endpoints": []string{"ops"}})
	err := driveAssembly(t, body, assemblySpec{
		depth:       core.StageServe,
		withoutOTel: true,
		action: func(_ context.Context, reg *core.Registry) error {
			status, _, respBody := get(t, newClient(), listenerBase(t, reg, "ops")+"/metrics")
			if status != nethttp.StatusOK {
				return fmt.Errorf("GET /metrics answered %d, want 200", status)
			}
			if samples := metricSamples(respBody); len(samples) != 0 {
				return fmt.Errorf("GET /metrics answered %q, want no metric sample", respBody)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("driving the assembly: %v", err)
	}
}

// TestASuppliedForeignInstanceMountsNothing checks that an instance the host
// supplied for the module leaves the route unmounted.
func TestASuppliedForeignInstanceMountsNothing(t *testing.T) {
	body := singleEndpointBody(map[string]any{"endpoints": []string{"ops"}})
	err := driveAssembly(t, body, assemblySpec{
		depth:          core.StageServe,
		suppliedReader: sdkmetric.NewManualReader(),
		action: func(_ context.Context, reg *core.Registry) error {
			if status, _, _ := get(t, newClient(), listenerBase(t, reg, "ops")+"/metrics"); status != nethttp.StatusNotFound {
				return fmt.Errorf("GET /metrics answered %d, want 404 for a foreign instance", status)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("driving the assembly: %v", err)
	}
}

// TestARouteOutsideTheClaimedPrefixFailsStartup checks that the entry module
// refuses a route its endpoint's prefixes never select.
func TestARouteOutsideTheClaimedPrefixFailsStartup(t *testing.T) {
	body := makeBody(
		map[string]string{"ops": "127.0.0.1:0"},
		map[string]endpointSpec{"ops": {listener: "ops", prefixes: []string{"/internal"}}},
		map[string]any{"endpoints": []string{"ops"}, "path": "/metrics"},
	)
	err := driveAssembly(t, body, assemblySpec{
		depth:  core.StageServe,
		action: func(context.Context, *core.Registry) error { return nil },
	})
	if !errors.Is(err, speedhttp.ErrUnclaimedRoute) {
		t.Errorf("the drive ended with %v, want one wrapping %v", err, speedhttp.ErrUnclaimedRoute)
	}
}
