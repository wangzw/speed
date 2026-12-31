package delivery

import (
	"context"
	"fmt"

	"github.com/vislake/speed/pkg/credential"
)

// Prepare checks p without touching the environment: it neither reads nor
// writes the tables of this module and takes no lease. The sentinels of the
// core, of the carrier's DeclareDir and of its SocketAddress are returned as
// they are.
func (d *deliverer) Prepare(ctx context.Context, kind string, p Plan) (Prepared, error) {
	if _, err := tenantOf(ctx); err != nil {
		return Prepared{}, err
	}
	carrier, ok := d.carriers.carrier(kind)
	if !ok {
		return Prepared{}, fmt.Errorf("%w: no carrier of kind %q is registered", ErrUnsupported, kind)
	}
	aliases, err := d.aliasInfo(ctx, p.Use)
	if err != nil {
		return Prepared{}, err
	}
	if err = validatePlan(p, aliases); err != nil {
		return Prepared{}, err
	}
	if err = validateDirOverlap(p, p.Dirs); err != nil {
		return Prepared{}, err
	}
	if len(p.Dirs) > 0 && p.User == nil {
		return Prepared{}, invalidPlan("Dirs is given without User")
	}

	helpers := planHelpers(p)
	if len(helpers) > 0 && len(d.cfg.helpers) == 0 {
		return Prepared{}, fmt.Errorf("%w: the plan has a helper item and no helper program is configured", ErrUnsupported)
	}
	for _, h := range helpers {
		if h.Protocol != protocolSSHAgent {
			continue
		}
		if _, err = carrier.SocketAddress(ctx, "", h); err != nil {
			return Prepared{}, err
		}
	}

	refs, err := d.uses.Preview(ctx, credential.HoldOptions{OnBehalfOf: p.OnBehalfOf, User: p.User}, p.Use)
	if err != nil {
		return Prepared{}, err
	}
	for i, m := range p.Dirs {
		if _, ok = refs[m.Alias]; !ok {
			return Prepared{}, invalidPlan("directory %d (alias %q): the alias names no directory credential", i, m.Alias)
		}
	}
	var dirs []DirDeclaration
	for _, m := range p.Dirs {
		declaration, declareErr := carrier.DeclareDir(ctx, refs[m.Alias], m.Target)
		if declareErr != nil {
			return Prepared{}, declareErr
		}
		dirs = append(dirs, DirDeclaration{Alias: m.Alias, Target: m.Target, Declaration: declaration})
	}
	return Prepared{Dirs: dirs, Helper: len(helpers) > 0}, nil
}

// planHelpers lists the helper items of p in the order of the plan.
func planHelpers(p Plan) []HelperTarget {
	var out []HelperTarget
	for _, it := range p.Items {
		if it.Helper != nil {
			out = append(out, *it.Helper)
		}
	}
	return out
}
