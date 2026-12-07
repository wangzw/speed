package authorize

import (
	"context"
	"encoding/pem"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/internal/grant"
	granttestpkg "github.com/vislake/speed/pkg/authn/internal/grant/granttest"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	"github.com/vislake/speed/pkg/authn/internal/mount/mounttest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/internal/routecontract"
	"github.com/vislake/speed/pkg/kv"
	speedlog "github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/observability"
	"github.com/vislake/speed/pkg/settings"
)

type openGate struct{}

func (openGate) Exempt(string, string, string)       {}
func (openGate) Optional(string, string, string)     {}
func (openGate) Impersonable(string, string, string) {}

const assemblyConfig = `{
	"authn": {
		"gate": {"mount": {"public-url": "https://app.example.com"}},
		"token": {"issuer": "https://issuer.example.com"},
		"authorize": {"clients": [
			{"id": "cli", "name": "Example CLI", "redirect-uris": ["http://127.0.0.1/callback"]}
		]}
	}
}`

type standInSessions struct{ authn.Sessions }

type standInTokens struct{ authn.Tokens }

type standInAccounts struct{ authn.Accounts }

type standInMemberships struct{ authn.Memberships }

func standIn(name string, instance any, token core.Token) core.Module {
	return core.Module{
		Name:     name,
		Provides: []core.Provision{{Token: token, Exclusive: true}},
		New:      func(context.Context, *core.Registry) (any, error) { return instance, nil },
	}
}

// The config reader is built over the smallest schemas that declare the keys
// tokenaddr.Resolve reads, so the case carries no other module's defaults.
type tokenConfig struct {
	Issuer   string   `config:"issuer"`
	Audience []string `config:"audience"`
}

type gateMountConfig struct {
	PublicURL string `config:"public-url"`
}

func configReader(t *testing.T, body string) config.Reader {
	t.Helper()
	return authntest.ConfigReaderAll(t, body, Module(),
		core.Module{Name: "test.token", Resources: []any{config.Schema{
			Namespace: "authn.token",
			Mounts:    []config.Mount{{Value: &tokenConfig{}}},
			Items: map[string]config.Item{
				"issuer":   {Description: "the issuer"},
				"audience": {Description: "the audience"},
			},
		}}},
		core.Module{Name: "test.gate", Resources: []any{config.Schema{
			Namespace: "authn.gate",
			Mounts:    []config.Mount{{Path: "mount", Value: &gateMountConfig{}}},
			Items: map[string]config.Item{
				"mount.public-url": {Description: "the public address"},
			},
		}}},
	)
}

// The descriptor names the module and its required and optional capabilities.
func TestTheDescriptorNamesWhatItRequires(t *testing.T) {
	m := Module()
	if m.Name != ModuleName || ModuleName != "authn.authorize" {
		t.Errorf("module name = %q (constant %q), want authn.authorize", m.Name, ModuleName)
	}
	if len(m.Provides) != 0 {
		t.Errorf("Provides = %+v, want nothing: the module only mounts routes and registers a grant", m.Provides)
	}
	wantRequired := []core.Token{
		(*mount.Mounter)(nil), (*grant.Registrar)(nil), (*kv.KV)(nil),
		(*authn.Sessions)(nil), (*authn.Tokens)(nil), (*authn.Accounts)(nil), (*authn.Memberships)(nil),
	}
	var required []core.Token
	for _, r := range m.Requires {
		if !r.Optional {
			required = append(required, r.Token)
		}
	}
	if len(required) != len(wantRequired) {
		t.Fatalf("Requires = %+v, want the required capabilities %v", m.Requires, wantRequired)
	}
	for i, token := range wantRequired {
		if required[i] != token {
			t.Errorf("Requires[%d] = %v, want %v", i, required[i], token)
		}
	}
	if len(m.Requires) != len(wantRequired)+7 {
		t.Fatalf("Requires = %+v, want the optional dependencies beside the required ones", m.Requires)
	}
	for _, r := range m.Requires[len(wantRequired):] {
		if !r.Optional {
			t.Errorf("the dependency %v is not optional", r.Token)
		}
	}
}

// Importing the package registers the module with the process registry.
func TestImportingThePackageRegistersTheModuleWithTheProcess(t *testing.T) {
	got, ok := core.ProcessRegistry.Lookup(ModuleName)
	if !ok {
		t.Fatalf("the process registry holds no module named %s", ModuleName)
	}
	if got.Name != ModuleName {
		t.Errorf("the registered module is %q, want %q", got.Name, ModuleName)
	}
}

// A real registry builds the module and registers the code grant.
func TestARealRegistryBuildsTheModule(t *testing.T) {
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(Module())
	names := []string{ModuleName}
	reg.Supply(configReader(t, assemblyConfig), config.ModuleName)
	reg.Register(standIn("stand-in.mounter", mounttest.New(t), (*mount.Mounter)(nil)))
	names = append(names, "stand-in.mounter")
	registrar := granttestpkg.New()
	reg.Register(standIn("stand-in.grant", registrar, (*grant.Registrar)(nil)))
	names = append(names, "stand-in.grant")
	reg.Register(standIn("stand-in.kv", memoryKV(t), (*kv.KV)(nil)))
	names = append(names, "stand-in.kv")
	reg.Register(standIn("stand-in.sessions", &standInSessions{}, (*authn.Sessions)(nil)))
	names = append(names, "stand-in.sessions")
	reg.Register(standIn("stand-in.tokens", &standInTokens{}, (*authn.Tokens)(nil)))
	names = append(names, "stand-in.tokens")
	reg.Register(standIn("stand-in.accounts", &standInAccounts{}, (*authn.Accounts)(nil)))
	names = append(names, "stand-in.accounts")
	reg.Register(standIn("stand-in.memberships", &standInMemberships{}, (*authn.Memberships)(nil)))
	names = append(names, "stand-in.memberships")
	router := routecontract.NewRouter("main")
	reg.Register(router.Module())
	names = append(names, "stand-in.router")
	reg.Register(standIn("stand-in.gate", openGate{}, (*authn.Gate)(nil)))
	names = append(names, "stand-in.gate")

	if err := reg.Drive(t.Context(), core.Drive{Depth: core.StageInit, Participants: names}); err != nil {
		t.Fatalf("building the module through a real registry: %v", err)
	}
	if _, ok := registrar.Handler(grant.AuthorizationCode); !ok {
		t.Fatal("the module registered no authorization_code handler")
	}
}

// A registry with no grant registrar fails before construction.
func TestARegistryWithoutTheGrantRegistrarFailsBeforeConstruction(t *testing.T) {
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(Module())
	names := []string{ModuleName}
	reg.Supply(configReader(t, assemblyConfig), config.ModuleName)
	reg.Register(standIn("stand-in.mounter", mounttest.New(t), (*mount.Mounter)(nil)))
	names = append(names, "stand-in.mounter")
	reg.Register(standIn("stand-in.kv", memoryKV(t), (*kv.KV)(nil)))
	names = append(names, "stand-in.kv")
	reg.Register(standIn("stand-in.sessions", &standInSessions{}, (*authn.Sessions)(nil)))
	names = append(names, "stand-in.sessions")
	reg.Register(standIn("stand-in.tokens", &standInTokens{}, (*authn.Tokens)(nil)))
	names = append(names, "stand-in.tokens")
	reg.Register(standIn("stand-in.accounts", &standInAccounts{}, (*authn.Accounts)(nil)))
	names = append(names, "stand-in.accounts")
	reg.Register(standIn("stand-in.memberships", &standInMemberships{}, (*authn.Memberships)(nil)))
	names = append(names, "stand-in.memberships")

	if err := reg.Drive(t.Context(), core.Drive{Depth: core.StageNew, Participants: names}); err == nil {
		t.Fatal("an assembly with no grant registrar built the module, want core.ErrMissingProvider")
	}
}

type recordingBus struct {
	mu       sync.Mutex
	handlers map[string][]event.Handler
}

func newRecordingBus() *recordingBus {
	return &recordingBus{handlers: make(map[string][]event.Handler)}
}

func (b *recordingBus) Subscribe(eventType, _ string, h event.Handler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.handlers[eventType] = append(b.handlers[eventType], h)
}

func (b *recordingBus) Publish(ctx context.Context, evt event.Event) error {
	b.mu.Lock()
	handlers := append([]event.Handler(nil), b.handlers[evt.Type]...)
	b.mu.Unlock()
	for _, h := range handlers {
		if err := h(ctx, evt); err != nil {
			return err
		}
	}
	return nil
}

type deliveredLogger struct{ logger *slog.Logger }

func (l deliveredLogger) Named(string) *slog.Logger { return l.logger }
func (l deliveredLogger) Redaction() speedlog.Redaction {
	return nil
}

func assembleAuthorize(t *testing.T, body string, extras ...core.Module) (*mounttest.Mounter, error) {
	t.Helper()
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(Module())
	names := []string{ModuleName}
	reg.Supply(configReader(t, body), config.ModuleName)
	mounter := mounttest.New(t)
	reg.Register(standIn("stand-in.mounter", mounter, (*mount.Mounter)(nil)))
	names = append(names, "stand-in.mounter")
	reg.Register(standIn("stand-in.grant", granttestpkg.New(), (*grant.Registrar)(nil)))
	names = append(names, "stand-in.grant")
	reg.Register(standIn("stand-in.kv", memoryKV(t), (*kv.KV)(nil)))
	names = append(names, "stand-in.kv")
	reg.Register(standIn("stand-in.sessions", &standInSessions{}, (*authn.Sessions)(nil)))
	names = append(names, "stand-in.sessions")
	reg.Register(standIn("stand-in.tokens", &standInTokens{}, (*authn.Tokens)(nil)))
	names = append(names, "stand-in.tokens")
	reg.Register(standIn("stand-in.accounts", &standInAccounts{}, (*authn.Accounts)(nil)))
	names = append(names, "stand-in.accounts")
	reg.Register(standIn("stand-in.memberships", &standInMemberships{}, (*authn.Memberships)(nil)))
	names = append(names, "stand-in.memberships")
	for _, extra := range extras {
		reg.Register(extra)
		names = append(names, extra.Name)
	}
	router := routecontract.NewRouter("main")
	reg.Register(router.Module())
	names = append(names, "stand-in.router")
	reg.Register(standIn("stand-in.gate", openGate{}, (*authn.Gate)(nil)))
	names = append(names, "stand-in.gate")
	err := reg.Drive(t.Context(), core.Drive{Depth: core.StageInit, Participants: names})
	return mounter, err
}

// The document source is built from the module's configuration: the loopback
// switch and the extra root are what admit a loopback TLS document server, and
// the client-metadata setting gates the fetch.
func TestTheDocumentClientIsAssembledFromConfiguration(t *testing.T) {
	var id string
	srv := newClientDocumentServer(t, func(w http.ResponseWriter, _ *http.Request) {
		writeDocument(w, id, "")
	})
	id = srv.URL + "/client.json"
	rootCA := filepath.Join(t.TempDir(), "ca.pem")
	encoded := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(rootCA, encoded, 0o600); err != nil {
		t.Fatalf("writing the certificate file: %v", err)
	}
	query := url.Values{
		"response_type":         {"code"},
		"client_id":             {id},
		"redirect_uri":          {"https://client.example.com/cb"},
		"code_challenge":        {validChallenge},
		"code_challenge_method": {"S256"},
	}
	run := func(t *testing.T, authorizeJSON string, switchOn bool) (*httptest.ResponseRecorder, int32) {
		t.Helper()
		body := fmt.Sprintf(`{
			"authn": {
				"gate": {"mount": {"public-url": "https://app.example.com"}},
				"token": {"issuer": "https://issuer.example.com"},
				"authorize": {%s}
			}
		}`, authorizeJSON)
		store := stubSettings{values: map[string]any{
			clientMetadataPath:                     switchOn,
			ConfigNamespace + "." + consentPathKey: "/oauth/consent",
		}}
		mounter, err := assembleAuthorize(t, body, standIn("stand-in.settings", store, (*settings.Store)(nil)))
		if err != nil {
			t.Fatalf("assembling the module: %v", err)
		}
		before := srv.hits.Load()
		rec := mounter.Do(httptest.NewRequest(http.MethodGet,
			mounter.BaseIn("")+authorizePath+"?"+query.Encode(), nil))
		return rec, srv.hits.Load() - before
	}

	t.Run("the switch off admits no fetch", func(t *testing.T) {
		rec, hits := run(t, fmt.Sprintf(`"allow-loopback": true, "root-ca-file": %q, "clients": []`, rootCA), false)
		if u := parseLocation(t, rec); u.Fragment != "authn_error=client-unknown" {
			t.Errorf("fragment = %q, want client-unknown", u.Fragment)
		}
		if hits != 0 {
			t.Errorf("the switch-off assembly made %d requests, want none", hits)
		}
	})
	t.Run("the loopback switch gates the address", func(t *testing.T) {
		rec, hits := run(t, fmt.Sprintf(`"root-ca-file": %q, "clients": []`, rootCA), true)
		if u := parseLocation(t, rec); u.Fragment != "authn_error=client-unknown" {
			t.Errorf("fragment = %q, want client-unknown", u.Fragment)
		}
		if hits != 0 {
			t.Errorf("the loopback-refusing assembly made %d requests, want none", hits)
		}
	})
	t.Run("the extra root is required", func(t *testing.T) {
		rec, hits := run(t, `"allow-loopback": true, "clients": []`, true)
		if u := parseLocation(t, rec); u.Fragment != "authn_error=client-unknown" {
			t.Errorf("fragment = %q, want client-unknown", u.Fragment)
		}
		if hits != 0 {
			t.Errorf("the untrusted assembly made %d requests, want none", hits)
		}
	})
	t.Run("the assembled source admits the document", func(t *testing.T) {
		rec, hits := run(t, fmt.Sprintf(`"allow-loopback": true, "root-ca-file": %q, "clients": []`, rootCA), true)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", rec.Code)
		}
		u := parseLocation(t, rec)
		if u.Host != "app.example.com" || u.Path != "/oauth/consent" {
			t.Fatalf("landed on %s, want the consent page", u)
		}
		if hits != 1 {
			t.Errorf("the document was fetched %d times, want 1", hits)
		}
	})
}

// Init subscribes to the settings bus, and only a global move of the
// client-metadata key to true writes the Warn and the audit row.
func TestTheRelaxationWatchIsWiredThroughInit(t *testing.T) {
	logger, buf := captureLogger()
	recorder := &capturingAudit{}
	bus := newRecordingBus()
	store := stubSettings{values: map[string]any{
		clientMetadataPath:                     false,
		ConfigNamespace + "." + consentPathKey: "/oauth/consent",
	}}
	if _, err := assembleAuthorize(t, assemblyConfig,
		standIn("stand-in.bus", bus, (*event.Bus)(nil)),
		standIn("stand-in.settings", store, (*settings.Store)(nil)),
		standIn("stand-in.audit", recorder, (*audit.Audit)(nil)),
		standIn("stand-in.log", deliveredLogger{logger: logger}, (*speedlog.Logger)(nil)),
	); err != nil {
		t.Fatalf("assembling the module: %v", err)
	}
	publish := func(evt event.Event) {
		t.Helper()
		if err := bus.Publish(t.Context(), evt); err != nil {
			t.Fatalf("publishing %+v: %v", evt, err)
		}
	}

	publish(event.Event{
		Type:    settings.ChangedEventType,
		Payload: settings.Change{Key: clientMetadataPath, Old: "false", New: "true"},
	})
	if !strings.Contains(buf.String(), "checks less than before") {
		t.Errorf("the change to true wrote no Warn:\n%s", buf.String())
	}
	if len(recorder.entries) != 1 || recorder.entries[0].Action != relaxedAction {
		t.Errorf("the audit saw %+v, want one %s row", recorder.entries, relaxedAction)
	}

	buf.Reset()
	recorder.entries = nil
	for _, evt := range []event.Event{
		{
			Type:    settings.ChangedEventType,
			Payload: settings.Change{Key: "authn.authorize.other", Old: "false", New: "true"},
		},
		{
			Type: settings.ChangedEventType, TenantID: "acme",
			Payload: settings.Change{Key: clientMetadataPath, Old: "false", New: "true"},
		},
	} {
		publish(evt)
	}
	if buf.Len() != 0 || len(recorder.entries) != 0 {
		t.Errorf("a change the watch must ignore was reported: log %s, audit %+v", buf.String(), recorder.entries)
	}
}

// A failed best-effort audit write from the assembled module counts on the
// meter provider the registry supplied.
func TestAFailedAuditWriteThroughTheRegistryCounts(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutting the meter provider down: %v", err)
		}
	})
	bus := newRecordingBus()
	store := stubSettings{values: map[string]any{
		clientMetadataPath:                     false,
		ConfigNamespace + "." + consentPathKey: "/oauth/consent",
	}}
	if _, err := assembleAuthorize(t, assemblyConfig,
		standIn("stand-in.bus", bus, (*event.Bus)(nil)),
		standIn("stand-in.settings", store, (*settings.Store)(nil)),
		standIn("stand-in.audit", failingAudit{}, (*audit.Audit)(nil)),
		standIn("stand-in.meters", provider, (*observability.MeterProvider)(nil)),
	); err != nil {
		t.Fatalf("assembling the module: %v", err)
	}
	if err := bus.Publish(t.Context(), event.Event{
		Type:    settings.ChangedEventType,
		Payload: settings.Change{Key: clientMetadataPath, Old: "false", New: "true"},
	}); err != nil {
		t.Fatalf("publishing the relaxing change: %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collecting the metrics: %v", err)
	}
	var got int64
	for _, scope := range rm.ScopeMetrics {
		for _, instrument := range scope.Metrics {
			if instrument.Name != auditFailuresInstrument {
				continue
			}
			sum, ok := instrument.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s is not an int64 counter", auditFailuresInstrument)
			}
			for _, point := range sum.DataPoints {
				mandatory, _ := point.Attributes.Value(attribute.Key(mandatoryAttribute))
				if !mandatory.AsBool() {
					got += point.Value
				}
			}
		}
	}
	if got != 1 {
		t.Errorf("authn.audit.write-failures{mandatory=false} = %d, want 1", got)
	}
}
