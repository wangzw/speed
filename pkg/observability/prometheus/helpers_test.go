package prometheus_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	nethttp "net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/observability/otel"
	"github.com/vislake/speed/pkg/observability/prometheus"
)

const (
	probeCounterName   = "prom_probe_requests"
	probeCounterExport = "prom_probe_requests_total"
)

type endpointSpec struct {
	listener string
	prefixes []string
}

func singleEndpointBody(prometheusConfig map[string]any) string {
	return makeBody(
		map[string]string{"ops": "127.0.0.1:0"},
		map[string]endpointSpec{"ops": {listener: "ops"}},
		prometheusConfig,
	)
}

func makeBody(
	listeners map[string]string,
	endpoints map[string]endpointSpec,
	prometheusConfig map[string]any,
) string {
	httpConfig := map[string]any{
		"listeners": map[string]any{},
		"endpoints": map[string]any{},
	}
	listenerEntries := httpConfig["listeners"].(map[string]any)
	for name, address := range listeners {
		listenerEntries[name] = map[string]any{"address": address}
	}
	endpointEntries := httpConfig["endpoints"].(map[string]any)
	for name, endpoint := range endpoints {
		entry := map[string]any{"listener": endpoint.listener}
		if endpoint.prefixes != nil {
			entry["prefixes"] = endpoint.prefixes
		}
		endpointEntries[name] = entry
	}
	body, err := json.Marshal(map[string]any{
		"http":          httpConfig,
		"observability": map[string]any{"prometheus": prometheusConfig},
	})
	if err != nil {
		panic(err)
	}
	return string(body)
}

type discardLogger struct{ lg *slog.Logger }

func (l discardLogger) Named(string) *slog.Logger { return l.lg }
func (discardLogger) Redaction() log.Redaction    { return nil }

type assemblySpec struct {
	depth          core.Stage
	extraModules   []core.Module
	extraNames     []string
	withoutHTTP    bool
	withoutOTel    bool
	suppliedOTel   any
	suppliedReader sdkmetric.Reader
	wrapReader     func(config.Reader) config.Reader
	action         func(context.Context, *core.Registry) error
}

func driveAssembly(t *testing.T, body string, spec assemblySpec) error {
	t.Helper()
	loader := core.New()
	loader.Register(jsonformat.Module())
	loader.Register(filesource.Module())
	host := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(host, []byte(body), 0o600); err != nil {
		t.Fatalf("writing the primary config source: %v", err)
	}
	loader.Register(core.Module{
		Name: "host",
		Resources: []any{config.HostIdentity{
			Prefix:         "SPEEDPROMTEST",
			DefaultLocator: (&url.URL{Scheme: "file", Path: host}).String(),
		}},
	})
	for _, module := range append([]core.Module{
		prometheus.Module(), otel.Module(), speedhttp.Module(),
	}, spec.extraModules...) {
		loader.Register(module)
	}
	reader, err := config.Load(t.Context(), loader, nil)
	if err != nil {
		t.Fatalf("loading the configuration: %v", err)
	}
	if spec.wrapReader != nil {
		reader = spec.wrapReader(reader)
	}

	reg := core.New()
	reg.Register(config.Module())
	reg.Register(log.Module())
	if !spec.withoutHTTP {
		reg.Register(speedhttp.Module())
	}
	if !spec.withoutOTel {
		reg.Register(otel.Module())
	}
	reg.Register(prometheus.Module())
	for _, module := range spec.extraModules {
		reg.Register(module)
	}
	reg.Supply(reader, config.ModuleName)
	reg.Supply(discardLogger{lg: slog.New(slog.NewTextHandler(io.Discard, nil))}, log.ModuleName)
	if spec.suppliedOTel != nil {
		reg.Supply(spec.suppliedOTel, otel.ModuleName)
	}
	if spec.suppliedReader != nil {
		reg.Supply(spec.suppliedReader, prometheus.ModuleName)
	}

	participants := make([]string, 0, 3+len(spec.extraNames))
	if !spec.withoutHTTP {
		participants = append(participants, speedhttp.ModuleName)
	}
	if !spec.withoutOTel {
		participants = append(participants, otel.ModuleName)
	}
	participants = append(participants, prometheus.ModuleName)
	participants = append(participants, spec.extraNames...)
	return reg.Drive(t.Context(), core.Drive{
		Depth:        spec.depth,
		Participants: participants,
		Action:       spec.action,
	})
}

func listenerBase(t *testing.T, reg *core.Registry, listener string) string {
	t.Helper()
	router, err := core.Resolve[speedhttp.Router](reg)
	if err != nil {
		t.Fatalf("resolving the router: %v", err)
	}
	addresses, ok := router.(speedhttp.ListenerAddresses)
	if !ok {
		t.Fatalf("the router %T does not report its listening addresses", router)
	}
	address, err := addresses.ListenAddr(listener)
	if err != nil {
		t.Fatalf("reading the address of listener %q: %v", listener, err)
	}
	return "http://" + address
}

func newClient() *nethttp.Client {
	return &nethttp.Client{
		Timeout:   5 * time.Second,
		Transport: &nethttp.Transport{DisableKeepAlives: true},
	}
}

func get(t *testing.T, client *nethttp.Client, target string) (int, nethttp.Header, string) {
	t.Helper()
	req, err := nethttp.NewRequestWithContext(t.Context(), nethttp.MethodGet, target, nil)
	if err != nil {
		t.Fatalf("building the request: %v", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading the response of GET %s: %v", target, err)
	}
	return resp.StatusCode, resp.Header, string(body)
}

func metricValue(body, name string) (string, bool) {
	for line := range strings.SplitSeq(body, "\n") {
		if !strings.HasPrefix(line, name) {
			continue
		}
		rest := line[len(name):]
		if rest != "" && rest[0] != '{' && rest[0] != ' ' {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			return fields[len(fields)-1], true
		}
	}
	return "", false
}

func metricSamples(body string) []string {
	var samples []string
	for line := range strings.SplitSeq(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		samples = append(samples, trimmed)
	}
	return samples
}
