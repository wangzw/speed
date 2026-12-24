package serviceaccount

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/bearer"
	"github.com/vislake/speed/pkg/authn/internal/grant"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/observability"
)

type fakeBearerRegistrar struct {
	mu       sync.Mutex
	prefixes map[string]bearer.Handler
	calls    []string
}

func (f *fakeBearerRegistrar) HandlePrefix(prefix string, h bearer.Handler) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, prefix)
	if f.prefixes == nil {
		f.prefixes = make(map[string]bearer.Handler)
	}
	f.prefixes[prefix] = h
}

func (f *fakeBearerRegistrar) handler(prefix string) (bearer.Handler, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	h, ok := f.prefixes[prefix]
	return h, ok
}

// TestDirectPresentationRegistersOnlyWhenDirectIsAccepted checks that the prefix is registered only when config accepts direct use.
func TestDirectPresentationRegistersOnlyWhenDirectIsAccepted(t *testing.T) {
	for _, direct := range []bool{true, false} {
		registrar := &fakeBearerRegistrar{}
		p := newProduct(stubDatabase{dialect: "sqlite"}, uses{direct: direct})
		p.bearerReg = registrar
		p.registerHandlers()
		_, registered := registrar.handler(secretPrefix)
		if registered != direct {
			t.Errorf("direct=%v registered=%v, want %v", direct, registered, direct)
		}
		if direct && (len(registrar.calls) != 1 || registrar.calls[0] != secretPrefix) {
			t.Errorf("prefix registrations = %v, want one %s", registrar.calls, secretPrefix)
		}
	}
}

// TestDirectPresentationAndExchangeShareTheSameIdentity checks that direct presentation and exchange yield the same identity.
func TestDirectPresentationAndExchangeShareTheSameIdentity(t *testing.T) {
	r := newExchangeRig(t)
	r.addService("svc-a", tenantA, authn.StatusActive)
	expiry := r.clock.read().Add(time.Hour)
	secretID, secret, err := r.p.CreateServiceSecret(context.Background(), "svc-a", "", "shared", &expiry)
	if err != nil {
		t.Fatalf("creating secret: %v", err)
	}
	registrar := &fakeBearerRegistrar{}
	r.p.bearerReg = registrar
	r.p.uses = uses{exchange: true, direct: true}
	r.p.registerHandlers()
	h, ok := registrar.handler(secretPrefix)
	if !ok {
		t.Fatal("the direct presentation handler was not registered")
	}

	if _, callErr := r.p.handleClientCredentials(context.Background(), grant.Request{ClientID: "svc-a", ClientSecret: secret}); callErr != nil {
		t.Fatalf("exchange: %v", callErr)
	}
	presented, err := h(context.Background(), secret, authn.ClientInfo{IP: "192.0.2.1"})
	if err != nil {
		t.Fatalf("direct presentation: %v", err)
	}
	issued := r.tokens.issued[0]
	if presented.Account != issued.Account || presented.Session != issued.Session ||
		presented.BoundTenant != issued.BoundTenant || presented.BoundTenant != tenantA {
		t.Errorf("presented = %+v, exchanged = account %s session %s tenant %s, want the same identity",
			presented, issued.Account, issued.Session, issued.BoundTenant)
	}
	if presented.Session != authn.SessionID("session-"+secretID) {
		t.Errorf("presented session = %s, want the secret's session", presented.Session)
	}
}

// TestDirectPresentationCachesIdentityWithinCheckTTL checks the presentation cache within the check TTL.
func TestDirectPresentationCachesIdentityWithinCheckTTL(t *testing.T) {
	h := newHarness(t)
	h.addService("svc-a", tenantA, authn.StatusActive)
	secretID, secret, err := h.p.CreateServiceSecret(context.Background(), "svc-a", "", "cached", nil)
	if err != nil {
		t.Fatalf("creating secret: %v", err)
	}
	h.settings.set(checkTTLPath, 30*time.Second)
	ctx := context.Background()
	first, err := h.p.handlePresentedSecret(ctx, secret, authn.ClientInfo{})
	if err != nil {
		t.Fatalf("first presentation: %v", err)
	}
	if first.Account != "svc-a" || first.Session != authn.SessionID("session-"+secretID) ||
		first.BoundTenant != tenantA || len(h.sessions.forCalls) != 1 {
		t.Fatalf("first presentation = %+v calls=%d", first, len(h.sessions.forCalls))
	}
	getsAfterFirst := h.accounts.getCalls
	h.accounts.err = errors.New("directory down")
	h.sessions.forErr = errors.New("session store down")
	second, err := h.p.handlePresentedSecret(ctx, secret, authn.ClientInfo{})
	if err != nil || second != first {
		t.Fatalf("cached presentation = %+v, %v; want %+v", second, err, first)
	}
	if len(h.sessions.forCalls) != 1 || h.accounts.getCalls != getsAfterFirst {
		t.Errorf("a cache hit read the account (%d -> %d) or called ForCredential (%d)",
			getsAfterFirst, h.accounts.getCalls, len(h.sessions.forCalls))
	}
	h.clock.advance(31 * time.Second)
	if _, err := h.p.handlePresentedSecret(ctx, secret, authn.ClientInfo{}); !errors.Is(err, authn.ErrUnavailable) {
		t.Errorf("after the cache expired, an unavailable directory gave %v, want ErrUnavailable", err)
	}
	h.accounts.err = nil
	h.sessions.forErr = nil
	if _, err := h.p.handlePresentedSecret(ctx, secret, authn.ClientInfo{}); err != nil {
		t.Fatalf("after restoring the stores: %v", err)
	}
	if len(h.sessions.forCalls) != 2 {
		t.Errorf("ForCredential calls after the cache expired = %d, want 2", len(h.sessions.forCalls))
	}

	h2 := newHarness(t)
	h2.addService("svc-a", tenantA, authn.StatusActive)
	_, secret2, _ := h2.p.CreateServiceSecret(ctx, "svc-a", "", "uncached", nil)
	h2.settings.set(checkTTLPath, time.Duration(0))
	for range 2 {
		if _, err := h2.p.handlePresentedSecret(ctx, secret2, authn.ClientInfo{}); err != nil {
			t.Fatalf("presentation with check-ttl 0: %v", err)
		}
	}
	if len(h2.sessions.forCalls) != 2 {
		t.Errorf("check-ttl 0 served %d ForCredential calls, want 2", len(h2.sessions.forCalls))
	}
}

// TestDirectPresentationRefusals checks each direct-presentation refusal and its metric outcome.
func TestDirectPresentationRefusals(t *testing.T) {
	ctx := context.Background()
	t.Run("malformed credentials never reach the store", func(t *testing.T) {
		h := newHarness(t)
		if err := h.handle.Exec("DROP TABLE " + tableSecrets).Error; err != nil {
			t.Fatalf("dropping table: %v", err)
		}
		for _, credential := range []string{"", "spd_cs_short", strings.Repeat("x", secretLength), strings.Repeat("x", 2*secretLength)} {
			if _, err := h.p.handlePresentedSecret(ctx, credential, authn.ClientInfo{}); !errors.Is(err, authn.ErrTokenInvalid) {
				t.Errorf("credential %q gave %v, want ErrTokenInvalid", credential, err)
			}
		}
	})
	t.Run("database failure is unavailable", func(t *testing.T) {
		h := newHarness(t)
		secret, _, _ := newSecret()
		if err := h.handle.Exec("DROP TABLE " + tableSecrets).Error; err != nil {
			t.Fatalf("dropping table: %v", err)
		}
		if _, err := h.p.handlePresentedSecret(ctx, secret, authn.ClientInfo{}); !errors.Is(err, authn.ErrUnavailable) {
			t.Errorf("presentation with no table gave %v, want ErrUnavailable", err)
		}
	})
	t.Run("unknown secret", func(t *testing.T) {
		h := newHarness(t)
		secret, _, _ := newSecret()
		if _, err := h.p.handlePresentedSecret(ctx, secret, authn.ClientInfo{}); !errors.Is(err, authn.ErrTokenInvalid) {
			t.Errorf("unknown secret gave %v, want ErrTokenInvalid", err)
		}
	})
	t.Run("revoked and expired secrets", func(t *testing.T) {
		h := newHarness(t)
		h.addService("svc-a", tenantA, authn.StatusActive)
		revokedID, revoked, _ := h.p.CreateServiceSecret(ctx, "svc-a", "", "revoked", nil)
		if err := h.p.RevokeServiceSecret(ctx, "svc-a", revokedID); err != nil {
			t.Fatalf("revoking: %v", err)
		}
		if _, err := h.p.handlePresentedSecret(ctx, revoked, authn.ClientInfo{}); !errors.Is(err, authn.ErrTokenInvalid) {
			t.Errorf("revoked secret gave %v, want ErrTokenInvalid", err)
		}
		expiry := h.clock.read().Add(time.Minute)
		_, expired, _ := h.p.CreateServiceSecret(ctx, "svc-a", "", "expired", &expiry)
		h.clock.advance(2 * time.Minute)
		if _, err := h.p.handlePresentedSecret(ctx, expired, authn.ClientInfo{}); !errors.Is(err, authn.ErrTokenInvalid) {
			t.Errorf("expired secret gave %v, want ErrTokenInvalid", err)
		}
	})
	t.Run("non-service or disabled accounts", func(t *testing.T) {
		h := newHarness(t)
		h.addUser("user-one")
		secret, _, _ := newSecret()
		row := secretRow{ID: "sec-user", AccountID: "user-one", SecretHash: digestSecret(secret), CreatedAt: h.clock.read()}
		if err := h.handle.Create(&row).Error; err != nil {
			t.Fatalf("inserting row: %v", err)
		}
		if _, err := h.p.handlePresentedSecret(ctx, secret, authn.ClientInfo{}); !errors.Is(err, authn.ErrTokenInvalid) {
			t.Errorf("user account gave %v, want ErrTokenInvalid", err)
		}

		h.addService("svc-disabled", tenantA, authn.StatusDisabled)
		_, disabled, _ := h.p.CreateServiceSecret(ctx, "svc-disabled", "", "disabled", nil)
		if _, err := h.p.handlePresentedSecret(ctx, disabled, authn.ClientInfo{}); !errors.Is(err, authn.ErrTokenInvalid) {
			t.Errorf("disabled account gave %v, want ErrTokenInvalid", err)
		}
		h.accounts.put(authn.Account{ID: "svc-orphan", Kind: authn.KindService, Status: authn.StatusActive})
		_, orphan, _ := h.p.CreateServiceSecret(ctx, "svc-orphan", "", "orphan", nil)
		if _, err := h.p.handlePresentedSecret(ctx, orphan, authn.ClientInfo{}); !errors.Is(err, authn.ErrUnavailable) {
			t.Errorf("service account without one membership gave %v, want ErrUnavailable", err)
		}
	})
	t.Run("revoked session and unavailable session store", func(t *testing.T) {
		h := newHarness(t)
		h.addService("svc-a", tenantA, authn.StatusActive)
		_, secret, _ := h.p.CreateServiceSecret(ctx, "svc-a", "", "session", nil)
		h.sessions.forErr = authn.ErrSessionRevoked
		if _, err := h.p.handlePresentedSecret(ctx, secret, authn.ClientInfo{}); !errors.Is(err, authn.ErrTokenInvalid) {
			t.Errorf("revoked session gave %v, want ErrTokenInvalid", err)
		}
		h.sessions.forErr = authn.ErrUnavailable
		if _, err := h.p.handlePresentedSecret(ctx, secret, authn.ClientInfo{}); !errors.Is(err, authn.ErrUnavailable) {
			t.Errorf("unavailable session store gave %v, want ErrUnavailable", err)
		}
	})
}

// TestDirectPresentationTouchesLastUsedAtMostOncePerMinute checks that direct presentation updates last-used at most once per minute.
func TestDirectPresentationTouchesLastUsedAtMostOncePerMinute(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.addService("svc-a", tenantA, authn.StatusActive)
	h.settings.set(checkTTLPath, 2*time.Minute)
	secretID, secret, _ := h.p.CreateServiceSecret(ctx, "svc-a", "", "touch", nil)
	first := h.clock.read()
	if _, err := h.p.handlePresentedSecret(ctx, secret, authn.ClientInfo{}); err != nil {
		t.Fatalf("first presentation: %v", err)
	}
	var row secretRow
	if err := h.handle.Where("id = ?", secretID).Take(&row).Error; err != nil {
		t.Fatalf("reading row: %v", err)
	}
	if row.LastUsedAt == nil || !row.LastUsedAt.Equal(first) {
		t.Fatalf("first last_used_at = %v, want %v", row.LastUsedAt, first)
	}
	h.clock.advance(30 * time.Second)
	if _, err := h.p.handlePresentedSecret(ctx, secret, authn.ClientInfo{}); err != nil {
		t.Fatalf("second presentation: %v", err)
	}
	row = secretRow{}
	if err := h.handle.Where("id = ?", secretID).Take(&row).Error; err != nil {
		t.Fatalf("reading row: %v", err)
	}
	if row.LastUsedAt == nil || !row.LastUsedAt.Equal(first) {
		t.Errorf("last_used_at within a minute = %v, want %v", row.LastUsedAt, first)
	}
	h.clock.advance(40 * time.Second)
	if _, err := h.p.handlePresentedSecret(ctx, secret, authn.ClientInfo{}); err != nil {
		t.Fatalf("third presentation: %v", err)
	}
	row = secretRow{}
	if err := h.handle.Where("id = ?", secretID).Take(&row).Error; err != nil {
		t.Fatalf("reading row: %v", err)
	}
	if row.LastUsedAt == nil || !row.LastUsedAt.Equal(first.Add(70*time.Second)) {
		t.Errorf("last_used_at after a minute = %v, want %v", row.LastUsedAt, first.Add(70*time.Second))
	}
}

func installPresentationMeter(t *testing.T, p *product) *sdkmetric.ManualReader {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutting the meter provider down: %v", err)
		}
	})
	reg := core.New()
	reg.Register(core.Module{
		Name:     "stand-in.meter",
		Provides: []core.Provision{{Token: (*observability.MeterProvider)(nil), Exclusive: true}},
	})
	reg.Supply(observability.MeterProvider(provider), "stand-in.meter")
	if err := p.takeMeter(reg); err != nil {
		t.Fatalf("takeMeter: %v", err)
	}
	return reader
}

func presentationPoints(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collecting metrics: %v", err)
	}
	out := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != presentationsInstrument {
				continue
			}
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s is a %T, want an int64 sum", metric.Name, metric.Data)
			}
			for _, point := range sum.DataPoints {
				value, _ := point.Attributes.Value(attribute.Key(outcomeAttribute))
				out[value.AsString()] += point.Value
			}
		}
	}
	return out
}

func auditFailurePointsForTest(t *testing.T, reader *sdkmetric.ManualReader) map[bool]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collecting metrics: %v", err)
	}
	out := map[bool]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != auditFailuresInstrument {
				continue
			}
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s is a %T, want an int64 sum", metric.Name, metric.Data)
			}
			for _, point := range sum.DataPoints {
				value, _ := point.Attributes.Value(attribute.Key(mandatoryAttribute))
				out[value.AsBool()] += point.Value
			}
		}
	}
	return out
}

// TestDirectPresentationMetricRecordsEachOutcome checks that each presentation outcome increments the expected metric point.
func TestDirectPresentationMetricRecordsEachOutcome(t *testing.T) {
	h := newHarness(t)
	reader := installPresentationMeter(t, h.p)
	ctx := context.Background()
	h.addService("svc-ok", tenantA, authn.StatusActive)
	_, okSecret, _ := h.p.CreateServiceSecret(ctx, "svc-ok", "", "ok", nil)
	for i := range 2 {
		if _, err := h.p.handlePresentedSecret(ctx, okSecret, authn.ClientInfo{}); err != nil {
			t.Fatalf("ok presentation %d: %v", i+1, err)
		}
	}
	if _, err := h.p.handlePresentedSecret(ctx, "bad", authn.ClientInfo{}); !errors.Is(err, authn.ErrTokenInvalid) {
		t.Fatalf("malformed presentation = %v", err)
	}
	unknown, _, _ := newSecret()
	if _, err := h.p.handlePresentedSecret(ctx, unknown, authn.ClientInfo{}); !errors.Is(err, authn.ErrTokenInvalid) {
		t.Fatalf("unknown presentation = %v", err)
	}
	h.addService("svc-off", tenantA, authn.StatusDisabled)
	_, offSecret, _ := h.p.CreateServiceSecret(ctx, "svc-off", "", "off", nil)
	if _, err := h.p.handlePresentedSecret(ctx, offSecret, authn.ClientInfo{}); !errors.Is(err, authn.ErrTokenInvalid) {
		t.Fatalf("disabled presentation = %v", err)
	}
	h.addService("svc-down", tenantA, authn.StatusActive)
	_, downSecret, _ := h.p.CreateServiceSecret(ctx, "svc-down", "", "down", nil)
	h.accounts.getErrFor = map[authn.AccountID]error{"svc-down": authn.ErrUnavailable}
	if _, err := h.p.handlePresentedSecret(ctx, downSecret, authn.ClientInfo{}); !errors.Is(err, authn.ErrUnavailable) {
		t.Fatalf("unavailable presentation = %v", err)
	}
	got := presentationPoints(t, reader)
	want := map[string]int64{presentationOK: 2, presentationInvalid: 3, presentationUnavailable: 1}
	if len(got) != len(want) {
		t.Errorf("presentation points = %v, want %v", got, want)
	}
	for outcome, count := range want {
		if got[outcome] != count {
			t.Errorf("outcome %s = %d, want %d", outcome, got[outcome], count)
		}
	}
}

// TestDirectPresentationCacheDoesNotBypassRevokedOrExpiredRows checks that a
// cache hit still reads the secret row, so revocation, expiry and a row lookup
// failure apply immediately within check-ttl.
func TestDirectPresentationCacheDoesNotBypassRevokedOrExpiredRows(t *testing.T) {
	t.Run("revocation within check-ttl", func(t *testing.T) {
		h := newHarness(t)
		reader := installPresentationMeter(t, h.p)
		h.addService("svc-a", tenantA, authn.StatusActive)
		h.settings.set(checkTTLPath, time.Minute)
		secretID, secret, _ := h.p.CreateServiceSecret(context.Background(), "svc-a", "", "k", nil)
		if _, err := h.p.handlePresentedSecret(context.Background(), secret, authn.ClientInfo{}); err != nil {
			t.Fatalf("first presentation: %v", err)
		}
		if err := h.p.RevokeServiceSecret(context.Background(), "svc-a", secretID); err != nil {
			t.Fatalf("revoking: %v", err)
		}
		if _, err := h.p.handlePresentedSecret(context.Background(), secret, authn.ClientInfo{}); !errors.Is(err, authn.ErrTokenInvalid) {
			t.Fatalf("cached revoked presentation = %v, want ErrTokenInvalid", err)
		}
		if points := presentationPoints(t, reader); points[presentationInvalid] != 1 {
			t.Errorf("presentation points = %v, want one invalid outcome", points)
		}
	})
	t.Run("expiry within check-ttl", func(t *testing.T) {
		h := newHarness(t)
		reader := installPresentationMeter(t, h.p)
		h.addService("svc-a", tenantA, authn.StatusActive)
		h.settings.set(checkTTLPath, time.Minute)
		expiry := h.clock.read().Add(10 * time.Second)
		_, secret, _ := h.p.CreateServiceSecret(context.Background(), "svc-a", "", "k", &expiry)
		if _, err := h.p.handlePresentedSecret(context.Background(), secret, authn.ClientInfo{}); err != nil {
			t.Fatalf("first presentation: %v", err)
		}
		h.clock.advance(20 * time.Second)
		if _, err := h.p.handlePresentedSecret(context.Background(), secret, authn.ClientInfo{}); !errors.Is(err, authn.ErrTokenInvalid) {
			t.Fatalf("cached expired presentation = %v, want ErrTokenInvalid", err)
		}
		if points := presentationPoints(t, reader); points[presentationInvalid] != 1 {
			t.Errorf("presentation points = %v, want one invalid outcome", points)
		}
	})
	t.Run("row lookup failure on cache hit", func(t *testing.T) {
		h := newHarness(t)
		h.addService("svc-a", tenantA, authn.StatusActive)
		h.settings.set(checkTTLPath, time.Minute)
		_, secret, _ := h.p.CreateServiceSecret(context.Background(), "svc-a", "", "k", nil)
		if _, err := h.p.handlePresentedSecret(context.Background(), secret, authn.ClientInfo{}); err != nil {
			t.Fatalf("first presentation: %v", err)
		}
		if err := h.handle.Exec("DROP TABLE " + tableSecrets).Error; err != nil {
			t.Fatalf("dropping the table: %v", err)
		}
		if _, err := h.p.handlePresentedSecret(context.Background(), secret, authn.ClientInfo{}); !errors.Is(err, authn.ErrUnavailable) {
			t.Fatalf("cache hit without the row table = %v, want ErrUnavailable", err)
		}
	})
}

// TestDirectPresentationRevocationRaceRevokesTheNewSession checks that a
// revocation committing after the secret row was read still leaves no live
// service session.
func TestDirectPresentationRevocationRaceRevokesTheNewSession(t *testing.T) {
	h := newHarness(t)
	h.addService("svc-a", tenantA, authn.StatusActive)
	secretID, secret, _ := h.p.CreateServiceSecret(context.Background(), "svc-a", "", "k", nil)
	h.sessions.forHook = func() {
		if err := h.handle.Exec("UPDATE "+tableSecrets+" SET revoked_at = ? WHERE id = ?",
			h.clock.read(), secretID).Error; err != nil {
			t.Errorf("revoking during ForCredential: %v", err)
		}
	}
	if _, err := h.p.handlePresentedSecret(context.Background(), secret, authn.ClientInfo{}); !errors.Is(err, authn.ErrTokenInvalid) {
		t.Fatalf("presentation during revocation race = %v, want ErrTokenInvalid", err)
	}
	if len(h.sessions.revokes) != 1 || h.sessions.revokes[0].credentialID != secretID {
		t.Errorf("RevokeCredential calls = %+v, want one for the secret %s", h.sessions.revokes, secretID)
	}
}
