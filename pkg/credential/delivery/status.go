package delivery

import (
	"context"
	"fmt"
	"maps"
	"path"
	"slices"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
)

// statusReasonWithdrawn is the reason Status gives for every item of a
// withdrawn environment. It is not a credential.Reason.
const statusReasonWithdrawn = "withdrawn"

// Status reports every item of env's stored plan and every directory it
// records. It takes no lease and writes nothing, and asks the core for a
// snapshot at most once, and only when an answer needs one.
func (d *deliverer) Status(ctx context.Context, env Environment) (PlanStatus, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return PlanStatus{}, err
	}
	if _, ok := d.carriers.carrier(env.Kind); !ok {
		return PlanStatus{}, fmt.Errorf("%w: no carrier of kind %q is registered", ErrUnsupported, env.Kind)
	}
	session := d.db.WithContext(ctx)
	row, p, found, err := d.readPlan(session, tenantID, env)
	if err != nil {
		return PlanStatus{}, err
	}
	if !found {
		return PlanStatus{}, fmt.Errorf("%w: environment %s:%s has no plan", ErrNotFound, env.Kind, env.ID)
	}
	owner := env.Kind + ":" + env.ID
	dirs, err := decodeDirs(owner, row.Dirs)
	if err != nil {
		return PlanStatus{}, err
	}
	rows, err := statusRows(session, tenantID, env)
	if err != nil {
		return PlanStatus{}, err
	}

	snap := &statusSnapshot{deliverer: d, ctx: ctx, env: env}
	out := PlanStatus{Items: make([]ItemStatus, 0, len(p.Items))}
	for _, it := range p.Items {
		st, itemErr := statusOfItem(owner, it, row.Withdrawn, rows, snap)
		if itemErr != nil {
			return PlanStatus{}, itemErr
		}
		out.Items = append(out.Items, st)
	}
	if len(dirs) == 0 {
		return out, nil
	}
	s, err := snap.get()
	if err != nil {
		return PlanStatus{}, err
	}
	out.Dirs = make([]DirStatus, 0, len(dirs))
	for _, rec := range dirs {
		reason := rec.Reason
		if reason == "" {
			reason = string(s.Uses[rec.Alias].Reason)
		}
		out.Dirs = append(out.Dirs, DirStatus{
			Mount:  DirMount{Alias: rec.Alias, Target: rec.Target},
			Lost:   rec.Deleted,
			Placed: rec.Placed,
			Reason: reason,
		})
	}
	return out, nil
}

// statusRowKey names a delivery row by its class and its lexically cleaned
// path.
type statusRowKey struct {
	class string
	path  string
}

// statusRows reads the delivery rows of env.
func statusRows(session *gorm.DB, tenantID string, env Environment) (map[statusRowKey]deliveryRow, error) {
	var rows []deliveryRow
	if err := session.Where("tenant_id = ? AND kind = ? AND id = ?", tenantID, env.Kind, env.ID).
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("credential.delivery: reading the deliveries of %s:%s: %w", env.Kind, env.ID, err)
	}
	out := make(map[statusRowKey]deliveryRow, len(rows))
	for _, r := range rows {
		out[statusRowKey{class: r.Class, path: path.Clean(r.Path)}] = r
	}
	return out, nil
}

// statusSnapshot reads the snapshot of an environment on first use and keeps
// the answer. A core that does not know the environment yet gives an empty
// snapshot.
type statusSnapshot struct {
	deliverer *deliverer
	ctx       context.Context
	env       Environment

	loaded   bool
	snapshot credential.Snapshot
	err      error
}

func (s *statusSnapshot) get() (credential.Snapshot, error) {
	if !s.loaded {
		s.snapshot, s.err = s.deliverer.envSnapshot(s.ctx, s.env)
		s.loaded = true
	}
	return s.snapshot, s.err
}

// statusOfItem reports one item of the plan of owner.
func statusOfItem(owner string, it Item, withdrawn bool, rows map[statusRowKey]deliveryRow, snap *statusSnapshot) (ItemStatus, error) {
	f, ok := itemForm(it)
	if !ok {
		return ItemStatus{}, fmt.Errorf("credential.delivery: the plan of %s has an item with no single target", owner)
	}
	if withdrawn {
		return ItemStatus{Item: it, Reason: statusReasonWithdrawn}, nil
	}
	if f == formEnv {
		return statusOfEnvItem(owner, it, snap)
	}
	return statusOfPlacedItem(owner, it, rows, snap)
}

// statusOfEnvItem reports an environment variable: it is delivered when every
// field its template references can be given now.
func statusOfEnvItem(owner string, it Item, snap *statusSnapshot) (ItemStatus, error) {
	st := ItemStatus{Item: it}
	t, err := parseTemplate(it.Value)
	if err != nil {
		return ItemStatus{}, fmt.Errorf("credential.delivery: the plan of %s: variable %q: %w", owner, it.Env, err)
	}
	refs := t.refs()
	if len(refs) == 0 {
		st.Delivered = true
		return st, nil
	}
	s, err := snap.get()
	if err != nil {
		return ItemStatus{}, err
	}
	var expires *time.Time
	for _, ref := range refs {
		state := s.Uses[ref.Alias]
		given := state.Outcome == credential.OutcomeValue || state.Outcome == credential.OutcomeKeep
		if !given {
			if st.Reason == "" {
				st.Reason = envUnavailableReason(s, ref.Alias)
			}
			continue
		}
		if st.Versions == nil {
			st.Versions = map[string]int64{}
		}
		st.Versions[ref.Alias] = state.Value.Version
		if at := state.Value.ExpiresAt; at != nil && (expires == nil || at.Before(*expires)) {
			expires = at
		}
		if _, has := state.Value.Fields[ref.Field]; !has && st.Reason == "" {
			st.Reason = string(credential.ReasonMissingField)
		}
	}
	st.ExpiresAt = expires
	st.Delivered = st.Reason == ""
	return st, nil
}

// statusRowKeys lists the delivery rows a file or helper item owns: the file,
// or the helper, its configuration file and, under ssh-agent, its socket.
func statusRowKeys(it Item) []statusRowKey {
	if it.File != nil {
		return []statusRowKey{{class: classFile, path: path.Clean(it.File.Path)}}
	}
	hp := path.Clean(it.Helper.Path)
	keys := []statusRowKey{{class: classHelper, path: hp}, {class: classConf, path: hp + ".conf"}}
	if it.Helper.Protocol == protocolSSHAgent {
		keys = append(keys, statusRowKey{class: classSocket, path: hp})
	}
	return keys
}

// statusRowDelivered reports whether the environment holds what r says it
// should: something that should exist, written as it should be, completely and
// with a content known to be there.
func statusRowDelivered(r deliveryRow) bool {
	return r.DesiredDigest != "" && r.DesiredDigest == r.WrittenDigest && !r.Writing && !r.Uncertain
}

// statusOfPlacedItem reports a file or helper item from its delivery rows.
func statusOfPlacedItem(owner string, it Item, rows map[statusRowKey]deliveryRow, snap *statusSnapshot) (ItemStatus, error) {
	st := ItemStatus{Item: it, Delivered: true}
	var rowReason string
	var expires *int64
	for _, key := range statusRowKeys(it) {
		r, ok := rows[key]
		if !ok {
			st.Delivered = false
			continue
		}
		versions, err := decodeVersions(owner+" "+r.Class+" "+r.Path, r.Versions)
		if err != nil {
			return ItemStatus{}, err
		}
		if len(versions) > 0 {
			if st.Versions == nil {
				st.Versions = map[string]int64{}
			}
			maps.Copy(st.Versions, versions)
		}
		if r.ExpiresAt != nil && (expires == nil || *r.ExpiresAt < *expires) {
			expires = r.ExpiresAt
		}
		if statusRowDelivered(r) {
			continue
		}
		st.Delivered = false
		if rowReason == "" {
			rowReason = r.Reason
		}
	}
	if expires != nil {
		at := time.UnixMilli(*expires).UTC()
		st.ExpiresAt = &at
	}
	if st.Delivered {
		return st, nil
	}
	switch {
	case rowReason != "":
		st.Reason = rowReason
	case statusAllDesired(it, rows):
		st.Reason = string(credential.ReasonPending)
	default:
		reason, err := statusAliasReason(owner, it, snap)
		if err != nil {
			return ItemStatus{}, err
		}
		st.Reason = reason
	}
	return st, nil
}

// statusAllDesired reports whether every row of it exists and should exist,
// which makes a convergence in progress the only thing the item waits for.
func statusAllDesired(it Item, rows map[statusRowKey]deliveryRow) bool {
	for _, key := range statusRowKeys(it) {
		if r, ok := rows[key]; !ok || r.DesiredDigest == "" {
			return false
		}
	}
	return true
}

// statusAliasReason returns why the aliases an item references give no value:
// the reason the snapshot names for the first of them that has one, pending
// when none does.
func statusAliasReason(owner string, it Item, snap *statusSnapshot) (string, error) {
	aliases, err := statusItemAliases(owner, it)
	if err != nil {
		return "", err
	}
	if len(aliases) == 0 {
		return string(credential.ReasonPending), nil
	}
	s, err := snap.get()
	if err != nil {
		return "", err
	}
	for _, alias := range aliases {
		if s.Uses[alias].Reason != "" {
			return string(s.Uses[alias].Reason), nil
		}
	}
	return string(credential.ReasonPending), nil
}

// statusItemAliases lists the aliases the templates of a file or helper item
// reference, each once, in the order the item names them.
func statusItemAliases(owner string, it Item) ([]string, error) {
	var templates []string
	if it.File != nil {
		templates = append(templates, it.Value)
	} else {
		for _, route := range it.Helper.Routes {
			for _, slot := range slices.Sorted(maps.Keys(route.Slots)) {
				templates = append(templates, route.Slots[slot])
			}
		}
	}
	var aliases []string
	for _, text := range templates {
		t, err := parseTemplate(text)
		if err != nil {
			return nil, fmt.Errorf("credential.delivery: the plan of %s: %w", owner, err)
		}
		for _, ref := range t.refs() {
			if !slices.Contains(aliases, ref.Alias) {
				aliases = append(aliases, ref.Alias)
			}
		}
	}
	return aliases, nil
}
