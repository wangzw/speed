package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vislake/speed/pkg/clock/clocktest"
	hostconfig "github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/catalog"
)

// enteredContext returns a context that belongs to the registered tenant id.
// The tenant package hands such a context out only through its roster, so the
// case assembles the database and the roster, enters the tenant, and keeps the
// context after the assembly has shut down.
func enteredContext(t *testing.T, id string) context.Context {
	t.Helper()
	e := engines[0]
	body, err := json.Marshal(map[string]any{
		"db": map[string]any{e.section: map[string]any{"dsn": e.locate(t)}},
	})
	if err != nil {
		t.Fatalf("encoding the configuration: %v", err)
	}
	locator := filepath.Join(t.TempDir(), "config.json")
	if err = os.WriteFile(locator, body, 0o600); err != nil {
		t.Fatalf("writing the primary config source: %v", err)
	}
	modules := []core.Module{e.module, catalog.Module()}

	loading := core.New()
	loading.Register(jsonformat.Module())
	loading.Register(filesource.Module())
	loading.Register(core.Module{
		Name: "host",
		Resources: []any{hostconfig.HostIdentity{
			Prefix:         tablesTestPrefix,
			DefaultLocator: (&url.URL{Scheme: "file", Path: locator}).String(),
		}},
	})
	reg := core.New()
	reg.Register(hostconfig.Module())
	names := make([]string, 0, len(modules))
	for _, m := range modules {
		loading.Register(m)
		reg.Register(m)
		names = append(names, m.Name)
	}
	var diagnostics bytes.Buffer
	reader, err := hostconfig.LoadWith(t.Context(), loading, nil, hostconfig.LoadOptions{Stderr: &diagnostics})
	if err != nil {
		t.Fatalf("loading the configuration: %v", err)
	}
	prefix := "db." + e.section + "."
	checkLoaderDiagnostics(t, diagnostics.String(), []string{
		sensitiveItemLine(prefix+"dsn", loadedFromPrimary),
		sensitiveItemLine(prefix+"encryption-key", loadedFromDefault),
		sensitiveItemLine(prefix+"encryption-retired-keys", loadedFromDefault),
	})
	reg.Supply(reader, hostconfig.ModuleName)

	var entered context.Context
	err = reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageStart,
		Participants: names,
		Action: func(ctx context.Context, reg *core.Registry) error {
			roster, resolveErr := core.Resolve[tenant.Catalog](reg)
			if resolveErr != nil {
				return resolveErr
			}
			if putErr := roster.Put(ctx, tenant.Tenant{
				ID: tenant.ID(id), Name: id, Status: tenant.StatusActive,
			}); putErr != nil {
				return putErr
			}
			entered, resolveErr = roster.Enter(ctx, tenant.ID(id))
			return resolveErr
		},
	})
	if err != nil {
		t.Fatalf("entering tenant %q: %v", id, err)
	}
	return entered
}

// TestTenantOf checks that the tenant comes from the context and that a context
// without one is an internal error that wraps no sentinel.
func TestTenantOf(t *testing.T) {
	got, err := tenantOf(enteredContext(t, "acme"))
	if err != nil || got != "acme" {
		t.Errorf("tenantOf with a tenant = %q, %v; want acme, nil", got, err)
	}

	_, err = tenantOf(context.Background())
	if err == nil {
		t.Fatal("tenantOf without a tenant answered nil")
	}
	if got := outcomeOf(err); got != outcomeInternal {
		t.Errorf("outcome of the missing-tenant error = %q, want it to wrap no sentinel", got)
	}
}

// execTimeoutTunables answers only execTimeout; any other call panics on the
// nil embedded interface.
type execTimeoutTunables struct {
	tunables
	timeout time.Duration
}

func (e execTimeoutTunables) execTimeout(context.Context) time.Duration { return e.timeout }

type cleanupKey struct{}

// TestCleanupContext checks that the cleanup context survives a canceled
// parent, keeps the parent's values and ends at exec-timeout.
func TestCleanupContext(t *testing.T) {
	clk := clocktest.New(time.Unix(1_700_000_000, 0))
	timeout := coretest.Scale(30 * time.Second)
	m, err := newManager(deps{Dialect: db.SQLite, Clock: clk, Tunables: execTimeoutTunables{timeout: timeout}})
	if err != nil {
		t.Fatalf("newManager: %v", err)
	}

	parent, cancel := context.WithCancel(context.WithValue(context.Background(), cleanupKey{}, "kept"))
	cancel()

	cleanup, release := m.cleanupContext(parent)
	defer release()
	if err := cleanup.Err(); err != nil {
		t.Fatalf("the cleanup context ended with its canceled parent: %v", err)
	}
	if got := cleanup.Value(cleanupKey{}); got != "kept" {
		t.Errorf("value = %v, want the parent's", got)
	}
	clk.Advance(timeout - time.Nanosecond)
	if err := cleanup.Err(); err != nil {
		t.Errorf("the cleanup context ended before exec-timeout: %v", err)
	}
	clk.Advance(time.Nanosecond)
	select {
	case <-cleanup.Done():
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatal("the cleanup context did not end at exec-timeout")
	}
	if err := cleanup.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("cleanup error = %v, want the deadline", err)
	}
}

// TestPageOf checks the default and the cap of the page size and that a
// negative limit or an after cursor that is not a lowercase UUID is an invalid
// request.
func TestPageOf(t *testing.T) {
	valid := uuid.Must(uuid.NewV7()).String()
	cases := []struct {
		name    string
		limit   int
		after   string
		want    int
		invalid bool
	}{
		{name: "zero takes the default", limit: 0, want: 50},
		{name: "one", limit: 1, want: 1},
		{name: "the cap itself", limit: 200, want: 200},
		{name: "above the cap", limit: 201, want: 200},
		{name: "far above the cap", limit: 1 << 30, want: 200},
		{name: "negative", limit: -1, invalid: true},
		{name: "valid after", limit: 10, after: valid, want: 10},
		{name: "valid after with the default limit", after: valid, want: 50},
		{name: "after in capitals", after: upper(valid), invalid: true},
		{name: "after in braces", after: "{" + valid + "}", invalid: true},
		{name: "after with the urn prefix", after: "urn:uuid:" + valid, invalid: true},
		{name: "after without dashes", after: removeDashes(valid), invalid: true},
		{name: "after that is not a uuid", after: "sandbox-1", invalid: true},
		{name: "negative limit with a valid after", limit: -5, after: valid, invalid: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := pageOf(c.limit, c.after)
			if c.invalid {
				if !errors.Is(err, sandbox.ErrInvalidRequest) {
					t.Errorf("pageOf(%d, %q) = %d, %v; want an error wrapping ErrInvalidRequest", c.limit, c.after, got, err)
				}
				return
			}
			if err != nil || got != c.want {
				t.Errorf("pageOf(%d, %q) = %d, %v; want %d, nil", c.limit, c.after, got, err, c.want)
			}
		})
	}
}

func upper(s string) string {
	out := []byte(s)
	for i, b := range out {
		if b >= 'a' && b <= 'f' {
			out[i] = b - 'a' + 'A'
		}
	}
	return string(out)
}

func removeDashes(s string) string {
	out := make([]byte, 0, len(s))
	for i := range len(s) {
		if s[i] != '-' {
			out = append(out, s[i])
		}
	}
	return string(out)
}

// TestRuntimeErr checks that an unclassified runtime error becomes
// ErrRuntimeUnavailable, a classified one passes through, and an ended context
// replaces an unclassified one and counts as canceled.
func TestRuntimeErr(t *testing.T) {
	raw := errors.New("connection reset")

	if err := runtimeErr(context.Background(), nil); err != nil {
		t.Errorf("runtimeErr(nil) = %v, want nil", err)
	}

	err := runtimeErr(context.Background(), raw)
	if !errors.Is(err, sandbox.ErrRuntimeUnavailable) || !errors.Is(err, raw) {
		t.Errorf("an unclassified error became %v, want it to wrap ErrRuntimeUnavailable and the cause", err)
	}

	wrapped := fmt.Errorf("probe: %w", sandbox.ErrSupervisorUnavailable)
	if got := runtimeErr(context.Background(), wrapped); got == nil || got.Error() != wrapped.Error() ||
		errors.Is(got, sandbox.ErrRuntimeUnavailable) {
		t.Errorf("an error wrapping a sentinel became %v, want it returned as is", got)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = runtimeErr(ctx, raw)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("with an ended ctx the error is %v, want it to wrap ctx's error", err)
	}
	if errors.Is(err, sandbox.ErrRuntimeUnavailable) {
		t.Errorf("with an ended ctx the error %v wraps ErrRuntimeUnavailable", err)
	}
	if got := outcomeOf(err); got != outcomeCanceled {
		t.Errorf("outcome with an ended ctx = %q, want %q", got, outcomeCanceled)
	}
}
