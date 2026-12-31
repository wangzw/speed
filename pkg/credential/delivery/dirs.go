package delivery

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/vislake/speed/pkg/credential"
)

// markLostDirs returns recorded with every directory whose credential the core
// reports as deleted marked lost; changed says whether any record was newly
// marked. The core knows the holder only after a Hold, so a holder it does not
// know leaves recorded as it is. Any other error of Uses.Snapshot is returned
// as it is. recorded itself is not modified.
func (d *deliverer) markLostDirs(ctx context.Context, env Environment, recorded []dirRecord) (marked []dirRecord, changed bool, err error) {
	if len(recorded) == 0 {
		return recorded, false, nil
	}
	snap, err := d.uses.Snapshot(ctx, env)
	switch {
	case errors.Is(err, credential.ErrNotFound):
		return recorded, false, nil
	case err != nil:
		return nil, false, err
	}
	marked = slices.Clone(recorded)
	for i, rec := range marked {
		state, ok := snap.Uses[rec.Alias]
		if rec.Deleted || !ok || state.Outcome != credential.OutcomeNone || state.Reason != credential.ReasonDeleted {
			continue
		}
		marked[i].Deleted = true
		changed = true
	}
	return marked, changed, nil
}

// dirsResult is what effectiveDirs works out for one Apply.
type dirsResult struct {
	// records is what the plan row records as directories after the Apply; nil
	// when the environment has none.
	records []dirRecord
	// added is the part of records that the plan row did not record before.
	added []dirRecord
	// user is the identity the environment runs as; nil when the plan gave none
	// and none was recorded.
	user *credential.User
}

// effectiveDirs works out the directories and the run identity an Apply of p
// leaves recorded, given what the plan row holds: recorded, whose lost entries
// markLostDirs has marked, and the identity it recorded. With no recorded
// directory, p.Dirs is taken as it is. With recorded ones, a nil p.Dirs keeps
// them and any other p.Dirs must name the same directories as the ones not
// lost, by alias and target in any order; a mismatch answers an error wrapping
// ErrInvalidPlan. A directory needs a run identity: p.User, else the recorded
// one; without either the answer wraps ErrInvalidPlan too.
func effectiveDirs(p Plan, recorded []dirRecord, recordedUser *credential.User) (dirsResult, error) {
	var res dirsResult
	switch {
	case len(recorded) == 0:
		if p.Dirs != nil {
			res.records = make([]dirRecord, 0, len(p.Dirs))
		}
		for _, m := range p.Dirs {
			use, ok := p.Use[m.Alias]
			if !ok {
				return dirsResult{}, invalidPlan("directory (alias %q): the alias is not in Use", m.Alias)
			}
			res.records = append(res.records, dirRecord{Alias: m.Alias, Credential: use.Credential, Target: m.Target})
		}
		if len(res.records) > 0 {
			res.added = slices.Clone(res.records)
		}
	case p.Dirs == nil:
		res.records = recorded
	default:
		if !sameMounts(liveMounts(recorded), p.Dirs) {
			return dirsResult{}, invalidPlan("Dirs differ from the directories the environment has recorded")
		}
		res.records = recorded
	}
	res.user = p.User
	if res.user == nil {
		res.user = recordedUser
	}
	if len(res.records) > 0 && res.user == nil {
		return dirsResult{}, invalidPlan("the plan has directories and no run identity, given or recorded")
	}
	return res, nil
}

// recordedUser returns the run identity row records, nil unless it records both
// a uid and a gid.
func recordedUser(row planRow) *credential.User {
	if row.RunUID == nil || row.RunGID == nil {
		return nil
	}
	return &credential.User{UID: int(*row.RunUID), GID: int(*row.RunGID)}
}

// dirMounts returns the mount of every record, lost ones included, in the
// order of records.
func dirMounts(records []dirRecord) []DirMount {
	if records == nil {
		return nil
	}
	out := make([]DirMount, len(records))
	for i, rec := range records {
		out[i] = DirMount{Alias: rec.Alias, Target: rec.Target}
	}
	return out
}

// liveMounts returns the mounts of the records that are not lost.
func liveMounts(records []dirRecord) []DirMount {
	var out []DirMount
	for _, rec := range records {
		if !rec.Deleted {
			out = append(out, DirMount{Alias: rec.Alias, Target: rec.Target})
		}
	}
	return out
}

// sameMounts reports whether a and b hold the same mounts, in any order.
func sameMounts(a, b []DirMount) bool {
	if len(a) != len(b) {
		return false
	}
	order := func(x, y DirMount) int {
		return cmp.Or(cmp.Compare(x.Alias, y.Alias), cmp.Compare(x.Target, y.Target))
	}
	a, b = slices.Clone(a), slices.Clone(b)
	slices.SortFunc(a, order)
	slices.SortFunc(b, order)
	return slices.Equal(a, b)
}

// holdSet returns the complete set of uses to register with the core: use plus
// the alias of every recorded directory, lost ones included, so a plan without
// uses does not withdraw its directories. An alias that use and a record both
// have must name the same credential, otherwise the answer wraps
// ErrInvalidPlan. A directory alias use lacks takes the use its record
// implies, a credential with no Params and the default renewal ratio. use is
// not modified.
func holdSet(use map[string]credential.Use, dirs []dirRecord) (map[string]credential.Use, error) {
	set := make(map[string]credential.Use, len(use)+len(dirs))
	maps.Copy(set, use)
	for _, rec := range dirs {
		u, ok := use[rec.Alias]
		switch {
		case !ok:
			set[rec.Alias] = credential.Use{Credential: rec.Credential}
		case u.Credential != rec.Credential:
			return nil, invalidPlan("alias %q names credential %q in Use and credential %q in the recorded directories",
				rec.Alias, u.Credential, rec.Credential)
		}
	}
	return set, nil
}
