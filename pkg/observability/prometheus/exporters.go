package prometheus

import (
	"context"
	"fmt"
	nethttp "net/http"
	"slices"

	"github.com/gin-gonic/gin"
	promclient "github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	otelprom "go.opentelemetry.io/otel/exporters/prometheus"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/http"
)

// product embeds the upstream reader because the reader interface carries
// unexported methods and cannot be implemented outside the SDK.
type product struct {
	sdkmetric.Reader
	handler   nethttp.Handler
	endpoints []string
	path      string
}

func newProduct(_ context.Context, reg *core.Registry) (any, error) {
	cfg, err := read(reg)
	if err != nil {
		return nil, err
	}
	registry := promclient.NewRegistry()
	exporter, err := otelprom.New(otelprom.WithRegisterer(registry))
	if err != nil {
		return nil, fmt.Errorf("%s: building the Prometheus exporter: %w", ModuleName, err)
	}
	return &product{
		Reader:    exporter,
		handler:   promhttp.HandlerFor(registry, promhttp.HandlerOpts{}),
		endpoints: slices.Clone(cfg.Endpoints),
		path:      cfg.Path,
	}, nil
}

func initProduct(_ context.Context, reg *core.Registry, instance any) error {
	p, ok := instance.(*product)
	if !ok || p == nil {
		return nil
	}
	router, err := core.Resolve[http.Router](reg)
	if err != nil {
		return fmt.Errorf("%s: taking up the router: %w", ModuleName, err)
	}
	handler := gin.WrapH(p.handler)
	seen := make(map[string]struct{}, len(p.endpoints))
	for _, name := range p.endpoints {
		if _, duplicate := seen[name]; duplicate {
			continue
		}
		seen[name] = struct{}{}
		endpoint, err := router.Endpoint(name)
		if err != nil {
			return fmt.Errorf("%s: %s.%s names %q: %w", ModuleName, ModuleName, endpointsItem, name, err)
		}
		endpoint.Route(nethttp.MethodGet, p.path, handler)
	}
	return nil
}
