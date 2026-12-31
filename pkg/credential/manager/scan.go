package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// The causes of the log lines a scan round writes. They are classified
// reasons, not the text of an error.
const (
	scanCauseTenant  = "tenant-unavailable"
	scanCauseInspect = "inspection-failed"
	scanCauseSweep   = "sweep-failed"
)

// scanRound is the body of the scan loop. While the directory root is not
// mounted it does nothing. Otherwise it starts the watcher when none runs,
// inspects every directory credential of a tenant that is not deleted, asks
// the renewer for a background refresh of each one that has gone idle and
// that this module can refresh, sweeps the runner when there is one and works
// off the reclaim table. A credential that fails is logged and does not stop
// the others; the error is for what stops a whole step, such as the
// credentials or the reclaim table not being readable. The watching, the
// inspections and the idle refreshes need this package's dirStore, so a
// manager with another one only sweeps and reclaims.
func (m *manager) scanRound(ctx context.Context) error {
	if !m.dirs.rootMounted(ctx) {
		return nil
	}
	var roundErr error
	if k, ok := m.dirs.(*dirKeeper); ok {
		roundErr = k.scan(ctx)
	}
	if m.runner != nil {
		if err := m.runner.Sweep(ctx); err != nil {
			m.logger.Log(ctx, stopLevel(ctx, slog.LevelWarn), "credential.manager: sweeping the runner failed",
				slog.String("cause", scanCauseSweep))
		}
	}
	return errors.Join(roundErr, m.reclaimRound(ctx))
}

// scan starts the watcher, then inspects and refreshes the directory
// credentials, keeping each one's watches in step with its directory.
func (k *dirKeeper) scan(ctx context.Context) error {
	k.watchStart(ctx)
	rows, err := k.scanList(ctx)
	if err != nil {
		return err
	}
	// A nil context marks a tenant that is skipped this round.
	tenants := make(map[string]context.Context)
	listed := make(map[string]bool, len(rows))
	for _, row := range rows {
		if err = ctx.Err(); err != nil {
			return err
		}
		tenantID := string(row.TenantID)
		entered, seen := tenants[tenantID]
		if !seen {
			entered = k.scanEnter(ctx, tenantID)
			tenants[tenantID] = entered
		}
		if entered == nil {
			continue
		}
		listed[tenantID+"/"+row.ID] = true
		k.watchSync(tenantID, row.ID)
		if err = k.inspectSerial(entered, tenantID, row.ID); err != nil && ctx.Err() == nil {
			k.m.logger.Warn("credential.manager: inspecting a directory credential failed",
				slog.String("credential_id", row.ID), slog.String("cause", scanCauseInspect))
		}
	}
	k.watchPrune(listed)
	return k.scanRefreshIdle(ctx, tenants)
}

// scanList reads the refreshColumns of every directory credential that is not
// being deleted, across tenants.
func (k *dirKeeper) scanList(ctx context.Context) ([]credentialRow, error) {
	var rows []credentialRow
	err := k.m.db.WithContext(tenant.CrossTenant(ctx)).
		Select(refreshColumns).
		Where("form = ? AND deleting = ?", string(credential.FormDirectory), false).
		Order("tenant_id").Order("id").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("credential.manager: reading the directory credentials: %w", err)
	}
	return rows, nil
}

// scanEnter enters a tenant whatever its status, so that what a tool wrote in
// a disabled tenant is still recorded. A deleted tenant, or one that cannot be
// entered, gives nil.
func (k *dirKeeper) scanEnter(ctx context.Context, tenantID string) context.Context {
	id := tenant.ID(tenantID)
	t, found, err := k.m.txCatalog.GetTx(ctx, k.m.db.WithContext(ctx), id)
	if err == nil && found && t.Status == tenant.StatusDeleted {
		return nil
	}
	if err == nil {
		var entered context.Context
		if entered, err = k.m.catalog.EnterRegistered(ctx, id); err == nil {
			return entered
		}
	}
	if ctx.Err() == nil {
		k.m.logger.Warn("credential.manager: the directory credentials of a tenant were not inspected",
			slog.String("tenant_id", tenantID), slog.String("cause", scanCauseTenant))
	}
	return nil
}

// scanRefreshIdle asks the renewer for a background refresh of each valid
// directory credential of a DirKind that this module can refresh and that has
// gone idle, skipping the tenants tenants marks with nil. The rows are read
// again, so the inspections of this round count as activity.
func (k *dirKeeper) scanRefreshIdle(ctx context.Context, tenants map[string]context.Context) error {
	rows, err := k.scanList(ctx)
	if err != nil {
		return err
	}
	var now int64
	nowRead := false
	for _, row := range rows {
		if err = ctx.Err(); err != nil {
			return err
		}
		tenantID := string(row.TenantID)
		if entered, seen := tenants[tenantID]; !seen || entered == nil || row.State != string(credential.StateValid) {
			continue
		}
		kind, known := k.m.kinds.lookup(row.Kind)
		if !known || kind.Dir == nil || k.refreshBlocked(row, kind) != "" {
			continue
		}
		if !nowRead {
			if now, err = k.refreshNow(ctx); err != nil {
				return err
			}
			nowRead = true
		}
		if !refreshIdle(row, k.refreshIdleAfter(kind), now) {
			continue
		}
		err = k.m.renewer.renew(ctx, renewTarget{tenant: tenantID, credentialID: row.ID}, renewBackground)
		if err != nil && ctx.Err() == nil {
			cause, _ := refreshClassify(err)
			k.refreshWarn(row.ID, cause)
		}
	}
	return nil
}

// inspectGate lets one inspection of a credential run at a time in this
// process. The zero value is ready to use and it is safe for concurrent use.
type inspectGate struct {
	mu   sync.Mutex
	busy map[string]chan struct{}
}

// acquire waits until no inspection of key runs, or ctx is done, and returns
// the function that lets the next one run.
func (g *inspectGate) acquire(ctx context.Context, key string) (func(), error) {
	for {
		g.mu.Lock()
		held, busy := g.busy[key]
		if !busy {
			if g.busy == nil {
				g.busy = make(map[string]chan struct{})
			}
			done := make(chan struct{})
			g.busy[key] = done
			g.mu.Unlock()
			return func() {
				g.mu.Lock()
				delete(g.busy, key)
				g.mu.Unlock()
				close(done)
			}, nil
		}
		g.mu.Unlock()
		select {
		case <-held:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// inspectSerial is inspectCredential run under the gate, so that the scan and
// the watcher never inspect the same credential at once.
func (k *dirKeeper) inspectSerial(ctx context.Context, tenantID, id string) error {
	release, err := k.gate.acquire(ctx, tenantID+"/"+id)
	if err != nil {
		return err
	}
	defer release()
	return k.inspectCredential(ctx, tenantID, id)
}
