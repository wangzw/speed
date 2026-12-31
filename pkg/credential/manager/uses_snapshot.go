package manager

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/vislake/speed/pkg/credential"
)

// Snapshot reads the sequence of h first and then its use rows and the
// credential rows they point at, so the states it returns are no older than
// the sequence. It renews nothing and contacts no third party. An alias whose
// state hands out a value is marked as handed out.
func (m *manager) Snapshot(ctx context.Context, h credential.Holder) (credential.Snapshot, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return credential.Snapshot{}, err
	}
	cur, err := holdLoad(m.db.WithContext(ctx), tenantID, h)
	if err != nil {
		return credential.Snapshot{}, err
	}
	if cur.holder == nil {
		return credential.Snapshot{}, fmt.Errorf("%w: holder %s/%s", credential.ErrNotFound, h.Kind, h.ID)
	}
	loaded := make([]useLoaded, 0, len(cur.uses))
	for _, alias := range slices.Sorted(maps.Keys(cur.uses)) {
		l, loadErr := m.useLoadCredential(ctx, tenantID, cur.uses[alias])
		if loadErr != nil {
			return credential.Snapshot{}, loadErr
		}
		loaded = append(loaded, l)
	}
	t, err := m.situationTenantOf(ctx, tenantID)
	if err != nil {
		return credential.Snapshot{}, err
	}
	now := m.clock.Now()
	out := credential.Snapshot{Sequence: cur.holder.Sequence, Uses: make(map[string]credential.UseState, len(loaded))}
	for _, l := range loaded {
		state, stateErr := m.snapshotUse(ctx, t, l, now)
		if stateErr != nil {
			return credential.Snapshot{}, fmt.Errorf("credential.manager: alias %q of holder %s/%s: %w", l.use.Alias, h.Kind, h.ID, stateErr)
		}
		if state.Outcome == credential.OutcomeValue || state.Outcome == credential.OutcomeKeep {
			if err = m.useMarkHandedOut(ctx, tenantID, l.use); err != nil {
				return credential.Snapshot{}, err
			}
		}
		out.Uses[l.use.Alias] = state
	}
	return out, nil
}

// snapshotUse is the state of the use in l in a tenant in state t at now.
func (m *manager) snapshotUse(ctx context.Context, t situationTenant, l useLoaded, now time.Time) (credential.UseState, error) {
	s := m.situationOf(ctx, t, l.row, &l.use)
	switch s.kind {
	case situationIsTenantDeleted, situationIsDeleted, situationIsDeleting, situationIsDisabled:
		return credential.UseState{Outcome: credential.OutcomeNone, Reason: s.reason}, nil
	}
	switch credential.Form(l.row.Form) {
	case credential.FormDirectory:
		return snapshotDirectory(s), nil
	case credential.FormSigning:
		return snapshotSigning(s), nil
	}
	return m.snapshotValue(s, *l.row, l.use, now)
}

// snapshotDirectory is the state of a directory use in s, which none of the
// situations that withhold every form holds. The reason of a disabled tenant
// is left out: the directory stays usable there.
func snapshotDirectory(s situation) credential.UseState {
	state := credential.UseState{Outcome: credential.OutcomeDirectory, Reason: s.reason}
	if s.kind == situationIsTenantDisabled {
		state.Reason = ""
	}
	return state
}

// snapshotSigning is the state of a signing use in s: a signer while the
// credential is valid and otherwise none with the reason of s.
func snapshotSigning(s situation) credential.UseState {
	if s.kind == situationIsValid {
		return credential.UseState{Outcome: credential.OutcomeSigner}
	}
	return credential.UseState{Outcome: credential.OutcomeNone, Reason: s.reason}
}

// snapshotValue is the state of a value use of row in s at now: the value it
// may hand out, kept rather than given anew while the credential is withheld,
// or none with the reason it cannot.
func (m *manager) snapshotValue(s situation, row credentialRow, use useRow, now time.Time) (credential.UseState, error) {
	held := m.situationHeldOf(row, use)
	if !s.yields(held, use.HandedOut, now) {
		reason := s.reason
		if s.kind == situationIsValid {
			reason = m.snapshotWaiting(row, use, held)
		}
		return credential.UseState{Outcome: credential.OutcomeNone, Reason: reason}, nil
	}
	fields, err := decodeObject[[]byte](row.ID, "value", held.text)
	if err != nil {
		return credential.UseState{}, err
	}
	outcome := credential.OutcomeValue
	if s.kind == situationIsWithheld {
		outcome = credential.OutcomeKeep
	}
	return credential.UseState{
		Outcome: outcome,
		Value:   credential.Value{Fields: fields, Version: held.version, ExpiresAt: instantOf(held.expiresAt)},
	}, nil
}

// snapshotWaiting is why a value use of a valid credential has no value to
// hand out. The failure is read from the row the renewal records it on: the
// use row for a kind that issues per holder and the credential row for a
// shared value. A rejection of the params is bad-params with or without an
// earlier value; any other failure is upstream once an earlier value has
// expired; otherwise the value is pending.
func (m *manager) snapshotWaiting(row credentialRow, use useRow, held situationHeld) credential.Reason {
	lastError, nextAttempt := row.LastError, row.NextAttemptAt
	if kind, ok := m.kinds.lookup(row.Kind); ok && kind.Renewer != nil && kind.Renewer.PerHolder() {
		lastError, nextAttempt = use.LastError, use.NextAttemptAt
	}
	switch {
	case lastError == string(credential.ReasonBadParams):
		return credential.ReasonBadParams
	case held.text != "" && (lastError != "" || nextAttempt != nil):
		return credential.ReasonUpstream
	}
	return credential.ReasonPending
}
