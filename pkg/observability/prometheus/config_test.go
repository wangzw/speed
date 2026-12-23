package prometheus_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/observability/prometheus"
)

// TestPrepareRejectsMalformedPaths checks that each path the route grammar
// cannot hold fails startup with ErrInvalidPath naming the key and the rule.
func TestPrepareRejectsMalformedPaths(t *testing.T) {
	cases := []struct {
		name string
		path string
		rule string
	}{
		{name: "an empty path", path: "", rule: `must begin with "/"`},
		{name: "no leading slash", path: "metrics", rule: `must begin with "/"`},
		{name: "a colon", path: "/met:rics", rule: "must not contain"},
		{name: "an asterisk", path: "/met*rics", rule: "must not contain"},
		{name: "a question mark", path: "/metrics?debug=1", rule: "must not contain"},
		{name: "a space", path: "/met rics", rule: "must not contain"},
		{name: "a tab", path: "/metrics\t", rule: "must not contain"},
		{name: "a newline", path: "/metrics\n", rule: "must not contain"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := singleEndpointBody(map[string]any{
				"endpoints": []string{"ops"},
				"path":      c.path,
			})
			err := driveAssembly(t, body, assemblySpec{depth: core.StagePrepare, withoutOTel: true})
			if err == nil {
				t.Fatalf("Prepare accepted path %q", c.path)
			}
			if !errors.Is(err, prometheus.ErrInvalidPath) {
				t.Errorf("the failure %v does not wrap %v", err, prometheus.ErrInvalidPath)
			}
			for _, want := range []string{"observability.prometheus.path", c.rule} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the failure %q does not name %q", err, want)
				}
			}
		})
	}
}

// TestPrepareRequiresEndpoints checks that configuration without an endpoint
// list or with an empty one fails startup with the missing-required sentinel
// and the key named.
func TestPrepareRequiresEndpoints(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{name: "no endpoints item", body: singleEndpointBody(map[string]any{"path": "/metrics"})},
		{name: "an empty endpoint list", body: singleEndpointBody(map[string]any{
			"endpoints": []string{},
			"path":      "/metrics",
		})},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := driveAssembly(t, c.body, assemblySpec{depth: core.StagePrepare, withoutOTel: true})
			if err == nil {
				t.Fatal("Prepare accepted configuration with no endpoints named")
			}
			if !errors.Is(err, config.ErrMissingRequired) {
				t.Errorf("the failure %v does not wrap %v", err, config.ErrMissingRequired)
			}
			if !strings.Contains(err.Error(), "observability.prometheus.endpoints") {
				t.Errorf("the failure %q does not name the key observability.prometheus.endpoints", err)
			}
		})
	}
}

// TestPrepareChecksEndpointsBeyondTheReadersOwnRequiredness checks that an
// absent endpoints field fails even when the supplied reader fills nothing.
func TestPrepareChecksEndpointsBeyondTheReadersOwnRequiredness(t *testing.T) {
	body := singleEndpointBody(map[string]any{"endpoints": []string{"ops"}})
	err := driveAssembly(t, body, assemblySpec{
		depth:       core.StagePrepare,
		withoutOTel: true,
		wrapReader: func(inner config.Reader) config.Reader {
			return hidingEndpointsReader{reader: inner}
		},
	})
	if err == nil {
		t.Fatal("Prepare accepted a configuration reader that gave no endpoints")
	}
	if !errors.Is(err, config.ErrMissingRequired) {
		t.Errorf("the failure %v does not wrap %v", err, config.ErrMissingRequired)
	}
	if !strings.Contains(err.Error(), "observability.prometheus.endpoints") {
		t.Errorf("the failure %q does not name the key observability.prometheus.endpoints", err)
	}
}

// TestAMissingConfigurationReaderFailsPrepare checks that Prepare reports the
// missing reader capability rather than starting without its configuration.
func TestAMissingConfigurationReaderFailsPrepare(t *testing.T) {
	standIn := core.Module{
		Name:     "test.router",
		Provides: []core.Provision{{Token: (*speedhttp.Router)(nil)}},
		New: func(context.Context, *core.Registry) (any, error) {
			return stubRouter{}, nil
		},
	}
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(prometheus.Module())
	reg.Register(standIn)

	err := reg.Drive(t.Context(), core.Drive{
		Depth:        core.StagePrepare,
		Participants: []string{prometheus.ModuleName, standIn.Name},
	})
	if !errors.Is(err, core.ErrMissingProvider) {
		t.Errorf("the drive ended with %v, want one wrapping %v", err, core.ErrMissingProvider)
	}
}

// TestAMissingRouterFailsStartup checks that the module cannot start without
// the endpoint registry it requires.
func TestAMissingRouterFailsStartup(t *testing.T) {
	body := singleEndpointBody(map[string]any{"endpoints": []string{"ops"}})
	err := driveAssembly(t, body, assemblySpec{
		depth:       core.StageInit,
		withoutHTTP: true,
		withoutOTel: true,
	})
	if !errors.Is(err, core.ErrMissingProvider) {
		t.Errorf("the drive ended with %v, want one wrapping %v", err, core.ErrMissingProvider)
	}
}

type hidingEndpointsReader struct{ reader config.Reader }

func (r hidingEndpointsReader) Decode(namespace string, target any) error {
	if namespace == prometheus.ModuleName {
		return nil
	}
	return r.reader.Decode(namespace, target)
}

type stubRouter struct{}

func (stubRouter) Endpoint(string) (speedhttp.Endpoint, error) {
	return nil, speedhttp.ErrUnknownEndpoint
}

func (stubRouter) Endpoints() []string { return nil }
