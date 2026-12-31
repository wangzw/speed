package delivery

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/vislake/speed/pkg/credential"
)

// answerAliasErrors are the errors of the core that mean an alias cannot be
// given now; a route that meets one is answered as having no credential.
var answerAliasErrors = []error{
	credential.ErrNotFound,
	credential.ErrInvalidUse,
	credential.ErrUnavailable,
	credential.ErrUpstream,
	credential.ErrBadParams,
}

// Answer answers one call of the helper item at r.Path in env's plan. It
// answers an error wrapping ErrNotFound when ctx carries no tenant, env has no
// plan or the plan has no helper item at r.Path, and one wrapping
// ErrUnsupported when no carrier of env's kind is registered. An ssh-agent
// item is answered by the agent seam. Every fetch is audited and counted.
func (d *deliverer) Answer(ctx context.Context, env Environment, r HelperRequest) (HelperReply, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return HelperReply{}, err
	}
	carrier, ok := d.carriers.carrier(env.Kind)
	if !ok {
		return HelperReply{}, fmt.Errorf("%w: no carrier of kind %q", ErrUnsupported, env.Kind)
	}
	row, plan, found, err := d.readPlan(d.db.WithContext(ctx), tenantID, env)
	if err != nil {
		return HelperReply{}, err
	}
	if !found {
		return HelperReply{}, fmt.Errorf("%w: %s:%s has no plan", ErrNotFound, env.Kind, env.ID)
	}
	helper, ok := answerHelperAt(plan, r.Path)
	if !ok {
		return HelperReply{}, fmt.Errorf("%w: the plan of %s:%s has no helper item at %q", ErrNotFound, env.Kind, env.ID, r.Path)
	}
	if helper.Protocol == protocolSSHAgent {
		return d.agent.answerAgent(ctx, env, helper, row.Withdrawn, r)
	}
	proto, ok := lookupValueProtocol(helper.Protocol)
	if !ok {
		return HelperReply{}, fmt.Errorf("credential.delivery: the helper item at %q of %s:%s names the unknown convention %q",
			helper.Path, env.Kind, env.ID, helper.Protocol)
	}
	call := proto.parse(r)
	if !call.fetch {
		return call.reply, nil
	}
	rec := answerRecord{Path: helper.Path, Protocol: helper.Protocol, Host: call.host}
	reply, err := d.answerFetch(ctx, env, carrier, plan, helper, proto, call, row.Withdrawn, &rec)
	if err != nil {
		err = fmt.Errorf("credential.delivery: answering the helper item at %q of %s:%s: %w", helper.Path, env.Kind, env.ID, err)
	}
	d.answers.record(ctx, env, rec)
	d.recordHelperRequest(ctx, helper.Protocol, auditOutcome(rec.Result))
	return reply, err
}

// answerFetch answers the fetch call and sets the aliases and the result of
// rec. An error is one the answer cannot be written for; rec then says
// answerUnavailable.
func (d *deliverer) answerFetch(ctx context.Context, env Environment, carrier Carrier, plan Plan, helper HelperTarget,
	proto valueProtocol, call valueCall, withdrawn bool, rec *answerRecord,
) (HelperReply, error) {
	rec.Result = answerNone
	if withdrawn {
		return proto.none(), nil
	}
	route, ok := answerRouteFor(helper.Routes, call.host)
	if !ok {
		return proto.none(), nil
	}
	rec.Result = answerUnavailable
	templates := map[string]*template{}
	var aliases []string
	for _, slot := range proto.slots() {
		text, declared := route.Slots[slot]
		if !declared {
			continue
		}
		tmpl, err := parseTemplate(text)
		if err != nil {
			return HelperReply{}, fmt.Errorf("slot %s: %w", slot, err)
		}
		templates[slot] = tmpl
		for _, ref := range tmpl.refs() {
			if !slices.Contains(aliases, ref.Alias) {
				aliases = append(aliases, ref.Alias)
			}
		}
	}
	rec.Aliases = aliases
	values, expiry, given, err := d.answerValues(ctx, env, aliases)
	if err != nil {
		return HelperReply{}, err
	}
	if !given {
		return proto.none(), nil
	}
	var root string
	for _, slot := range proto.slots() {
		if strings.Contains(route.Slots[slot], "${root}") {
			info, err := carrier.Stat(ctx, env.ID)
			if err != nil {
				return HelperReply{}, fmt.Errorf("reading the root: %w", err)
			}
			root = info.Root
			break
		}
	}
	socket := func(p string) (string, error) {
		target, found := answerHelperAt(plan, p)
		if !found || target.Protocol != protocolSSHAgent {
			return "", fmt.Errorf("the plan has no ssh-agent helper item at %q", p)
		}
		return carrier.SocketAddress(ctx, env.ID, target)
	}
	slots := make(map[string]string, len(templates))
	for _, slot := range proto.slots() {
		tmpl, declared := templates[slot]
		if !declared {
			continue
		}
		content, err := tmpl.render(values, root, socket)
		if errors.Is(err, errMissingField) {
			return proto.none(), nil
		}
		if err != nil {
			return HelperReply{}, fmt.Errorf("slot %s: %w", slot, err)
		}
		slots[slot] = content
	}
	reply, ok := proto.reply(call, slots, expiry)
	if !ok {
		return proto.none(), nil
	}
	rec.Result = answerGiven
	return reply, nil
}

// answerValues returns the values of aliases by alias then field and the
// earliest expiry among them, zero when none expires. given is false when one
// of the aliases cannot be given now. Snapshot's value of an alias is used
// when it has one, and Value is called only for the others.
func (d *deliverer) answerValues(ctx context.Context, env Environment, aliases []string) (
	values map[string]map[string][]byte, expiry time.Time, given bool, err error,
) {
	if len(aliases) == 0 {
		return nil, time.Time{}, true, nil
	}
	snap, err := d.uses.Snapshot(ctx, env)
	if err != nil {
		if answerAliasFailed(err) {
			return nil, time.Time{}, false, nil
		}
		return nil, time.Time{}, false, fmt.Errorf("reading the snapshot: %w", err)
	}
	values = make(map[string]map[string][]byte, len(aliases))
	for _, alias := range aliases {
		state, ok := snap.Uses[alias]
		v := state.Value
		if !ok || (state.Outcome != credential.OutcomeValue &&
			(state.Outcome != credential.OutcomeKeep || state.Value.Fields == nil)) {
			if v, err = d.uses.Value(ctx, env, alias); err != nil {
				if answerAliasFailed(err) {
					return nil, time.Time{}, false, nil
				}
				return nil, time.Time{}, false, fmt.Errorf("the value of alias %s: %w", alias, err)
			}
		}
		values[alias] = v.Fields
		if v.ExpiresAt != nil && (expiry.IsZero() || v.ExpiresAt.Before(expiry)) {
			expiry = *v.ExpiresAt
		}
	}
	return values, expiry, true, nil
}

// answerAliasFailed reports whether err means the alias cannot be given now.
func answerAliasFailed(err error) bool {
	return slices.ContainsFunc(answerAliasErrors, func(target error) bool { return errors.Is(err, target) })
}

// answerHelperAt returns the first helper item of p whose Path is p's after
// both are cleaned.
func answerHelperAt(p Plan, at string) (HelperTarget, bool) {
	at = path.Clean(at)
	for _, it := range p.Items {
		if it.Helper != nil && path.Clean(it.Helper.Path) == at {
			return *it.Helper, true
		}
	}
	return HelperTarget{}, false
}

// answerRouteFor returns the first route whose normalized Host is empty or
// host.
func answerRouteFor(routes []Route, host string) (Route, bool) {
	for _, r := range routes {
		if h := normalizeHost(r.Host); h == "" || h == host {
			return r, true
		}
	}
	return Route{}, false
}
