package tenanttest_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/tenanttest"
)

// TestEnterIsReadByFromContext checks that tenant.FromContext reads the entered tenant.
func TestEnterIsReadByFromContext(t *testing.T) {
	ctx := tenanttest.Enter(t, context.Background(), "t_acme")
	if id, ok := tenant.FromContext(ctx); !ok || id != "t_acme" {
		t.Fatalf("FromContext = %q, %v, want t_acme, true", id, ok)
	}
}

// TestEnterBindsTheTenantOnTheLogger checks that the entered context's logger carries the tenant
// beside what was bound before.
func TestEnterBindsTheTenantOnTheLogger(t *testing.T) {
	base, buf := recording()
	ctx := tenanttest.Enter(t, log.WithAttrs(base, "job", "reindex"), "t_acme")
	log.FromContext(ctx).Info("working")
	got := records(t, buf)
	if len(got) != 1 || got[0]["tenant_id"] != "t_acme" || got[0]["job"] != "reindex" {
		t.Fatalf("records = %v, want one carrying tenant_id t_acme and job reindex", got)
	}
}

// TestCrossTenantTakesTheEnteredTenantOff checks that crossing from an entered context leaves no
// tenant in it or on its logger.
func TestCrossTenantTakesTheEnteredTenantOff(t *testing.T) {
	base, buf := recording()
	entered := tenanttest.Enter(t, base, "t_acme")
	crossed := tenant.CrossTenant(entered)
	log.FromContext(entered).Info("entered")
	log.FromContext(crossed).Info("crossed")
	if id, ok := tenant.FromContext(crossed); ok {
		t.Fatalf("the crossed context carries tenant %q", id)
	}
	got := records(t, buf)
	if len(got) != 2 || got[0]["tenant_id"] != "t_acme" || got[1]["tenant_id"] != nil {
		t.Fatalf("records = %v, want tenant_id t_acme before crossing and none after", got)
	}
}

// TestEnterFailsTheTestOnAnIdentifierOutsideTheDomain checks that an identifier
// tenant.IsIdentifier refuses fails the test and enters no tenant.
func TestEnterFailsTheTestOnAnIdentifierOutsideTheDomain(t *testing.T) {
	for _, id := range []tenant.ID{"", "t acme"} {
		rec := &fatalRecorder{TB: t}
		ctx := tenanttest.Enter(rec, context.Background(), id)
		if !rec.failed {
			t.Errorf("Enter(%q) did not fail the test", id)
		}
		if got, ok := tenant.FromContext(ctx); ok {
			t.Errorf("Enter(%q) entered tenant %q", id, got)
		}
	}
}

type fatalRecorder struct {
	testing.TB
	failed bool
}

func (f *fatalRecorder) Helper() {}

func (f *fatalRecorder) Fatalf(string, ...any) { f.failed = true }

func recording() (context.Context, *bytes.Buffer) {
	buf := new(bytes.Buffer)
	return log.WithLogger(context.Background(), slog.New(slog.NewJSONHandler(buf, nil))), buf
}

func records(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for dec := json.NewDecoder(buf); dec.More(); {
		var r map[string]any
		if err := dec.Decode(&r); err != nil {
			t.Fatalf("decoding a log record: %v", err)
		}
		out = append(out, r)
	}
	return out
}
