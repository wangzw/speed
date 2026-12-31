package delivery

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/vislake/speed/pkg/credential"
)

// Env renders the environment variables of env's stored plan. It takes no
// lease and writes nothing, and it answers whether or not the plan is
// withdrawn. A variable whose value cannot be given now is listed in Missing
// with the reason and the others are returned; an error is returned only when
// no carrier of env's kind is registered, the plan is missing or the
// environment is gone, or when the core or the carrier fails in a way that has
// no reason to list.
func (d *deliverer) Env(ctx context.Context, env Environment) (EnvResult, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return EnvResult{}, err
	}
	carrier, ok := d.carriers.carrier(env.Kind)
	if !ok {
		return EnvResult{}, fmt.Errorf("%w: no carrier of kind %q is registered", ErrUnsupported, env.Kind)
	}
	_, p, found, err := d.readPlan(d.db.WithContext(ctx), tenantID, env)
	if err != nil {
		return EnvResult{}, err
	}
	if !found {
		return EnvResult{}, fmt.Errorf("%w: environment %s:%s has no plan", ErrNotFound, env.Kind, env.ID)
	}
	vars, err := envTemplates(p)
	if err != nil {
		return EnvResult{}, fmt.Errorf("credential.delivery: the plan of %s:%s: %w", env.Kind, env.ID, err)
	}
	result := EnvResult{Env: make(map[string]string, len(vars))}
	if len(vars) == 0 {
		return result, nil
	}

	info, err := carrier.Stat(ctx, env.ID)
	switch {
	case errors.Is(err, ErrGone):
		return EnvResult{}, fmt.Errorf("%w: environment %s:%s no longer exists: %w", ErrNotFound, env.Kind, env.ID, err)
	case err != nil:
		return EnvResult{}, fmt.Errorf("credential.delivery: asking about environment %s:%s: %w", env.Kind, env.ID, err)
	}

	given, err := d.envValues(ctx, env, vars)
	if err != nil {
		return EnvResult{}, err
	}
	socket := func(helperPath string) (string, error) {
		return envSocketAddress(ctx, carrier, env, p, helperPath)
	}
	for _, v := range vars {
		if reason, missing := given.missingReason(v.tmpl); missing {
			result.Missing = append(result.Missing, MissingEnv{Name: v.name, Reason: reason})
			continue
		}
		rendered, renderErr := v.tmpl.render(given.fields, info.Root, socket)
		switch {
		case errors.Is(renderErr, errMissingField):
			result.Missing = append(result.Missing, MissingEnv{Name: v.name, Reason: string(credential.ReasonMissingField)})
		case renderErr != nil:
			return EnvResult{}, fmt.Errorf("credential.delivery: rendering the variable %q of %s:%s: %w",
				v.name, env.Kind, env.ID, renderErr)
		default:
			result.Env[v.name] = rendered
		}
	}
	slices.SortFunc(result.Missing, func(a, b MissingEnv) int { return strings.Compare(a.Name, b.Name) })
	return result, nil
}

// envVar is one environment variable of a plan with its parsed template.
type envVar struct {
	name string
	tmpl *template
}

// envTemplates parses the template of every environment variable of p, in the
// order of the plan.
func envTemplates(p Plan) ([]envVar, error) {
	var vars []envVar
	for _, it := range p.Items {
		if f, _ := itemForm(it); f != formEnv {
			continue
		}
		t, err := parseTemplate(it.Value)
		if err != nil {
			return nil, fmt.Errorf("variable %q: %w", it.Env, err)
		}
		vars = append(vars, envVar{name: it.Env, tmpl: t})
	}
	return vars, nil
}

// envGiven is what the core gave for the aliases the variables reference:
// the fields of each alias that has a value, and for each that has none the
// reason.
type envGiven struct {
	fields  map[string]map[string][]byte
	reasons map[string]string
}

// missingReason returns the reason of the first alias t references that has no
// value, in the order of the template.
func (g envGiven) missingReason(t *template) (string, bool) {
	for _, ref := range t.refs() {
		if reason, ok := g.reasons[ref.Alias]; ok {
			return reason, true
		}
	}
	return "", false
}

// envValues asks the core once for each alias the variables reference. The
// errors that classify as a reason are recorded in the result and any other
// error is returned. A snapshot is read at most once, after every value has
// been asked for, for the aliases whose value is unavailable.
func (d *deliverer) envValues(ctx context.Context, env Environment, vars []envVar) (envGiven, error) {
	aliases := map[string]struct{}{}
	for _, v := range vars {
		for _, ref := range v.tmpl.refs() {
			aliases[ref.Alias] = struct{}{}
		}
	}
	given := envGiven{fields: make(map[string]map[string][]byte, len(aliases)), reasons: map[string]string{}}
	var unavailable []string
	for _, alias := range slices.Sorted(maps.Keys(aliases)) {
		value, err := d.uses.Value(ctx, env, alias)
		switch {
		case err == nil:
			given.fields[alias] = value.Fields
		case errors.Is(err, credential.ErrUpstream):
			given.reasons[alias] = string(credential.ReasonUpstream)
		case errors.Is(err, credential.ErrBadParams):
			given.reasons[alias] = string(credential.ReasonBadParams)
		case errors.Is(err, credential.ErrNotFound):
			given.reasons[alias] = string(credential.ReasonPending)
		case errors.Is(err, credential.ErrUnavailable):
			unavailable = append(unavailable, alias)
		default:
			return envGiven{}, fmt.Errorf("credential.delivery: the value of alias %q of %s:%s: %w", alias, env.Kind, env.ID, err)
		}
	}
	if len(unavailable) == 0 {
		return given, nil
	}
	snapshot, err := d.envSnapshot(ctx, env)
	if err != nil {
		return envGiven{}, err
	}
	for _, alias := range unavailable {
		given.reasons[alias] = envUnavailableReason(snapshot, alias)
	}
	return given, nil
}

// envSnapshot reads the snapshot of env. A core that does not know env yet
// yields an empty snapshot.
func (d *deliverer) envSnapshot(ctx context.Context, env Environment) (credential.Snapshot, error) {
	s, err := d.uses.Snapshot(ctx, env)
	switch {
	case err == nil:
		return s, nil
	case errors.Is(err, credential.ErrNotFound):
		return credential.Snapshot{}, nil
	default:
		return credential.Snapshot{}, fmt.Errorf("credential.delivery: the snapshot of %s:%s: %w", env.Kind, env.ID, err)
	}
}

// envUnavailableReason returns the reason the snapshot gives for alias, and
// pending when it gives none.
func envUnavailableReason(s credential.Snapshot, alias string) string {
	if reason := s.Uses[alias].Reason; reason != "" {
		return string(reason)
	}
	return string(credential.ReasonPending)
}

// envSocketAddress returns the address the carrier gives for the ssh-agent
// helper item of p whose path is helperPath, after the same lexical cleaning
// validation applies.
func envSocketAddress(ctx context.Context, carrier Carrier, env Environment, p Plan, helperPath string) (string, error) {
	want := path.Clean(helperPath)
	for _, h := range planHelpers(p) {
		if h.Protocol == protocolSSHAgent && path.Clean(h.Path) == want {
			return carrier.SocketAddress(ctx, env.ID, h)
		}
	}
	return "", invalidPlan("a template names the socket of %q, which is no ssh-agent helper item", helperPath)
}
