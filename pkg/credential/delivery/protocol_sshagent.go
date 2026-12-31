package delivery

import (
	"bytes"
	"context"
	"slices"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/internal/helperwire"
)

// The outcomes answerAgent counts under credential.helper.requests.
const (
	agentOutcomeSuccess      = "success"
	agentOutcomeNoCredential = "no-credential" //nolint:gosec // G101: a metric outcome name, not a credential.
	agentOutcomeFailed       = "failed"
)

// agentConvention implements agentAnswerer over the deliverer's Uses and
// answer audit.
type agentConvention struct{ d *deliverer }

func newAgentAnswerer(d *deliverer) agentAnswerer { return agentConvention{d: d} }

// answerAgent answers the agent message in r.Stdin. Every failure is the
// agent's failure reply with exit code zero; it never returns an error. Each
// call is counted once under credential.helper.requests.
func (a agentConvention) answerAgent(ctx context.Context, env Environment, helper HelperTarget, withdrawn bool, r HelperRequest) (HelperReply, error) {
	reply, outcome := a.answer(ctx, env, helper, withdrawn, r)
	a.d.recordHelperRequest(ctx, protocolSSHAgent, outcome)
	return HelperReply{Stdout: reply}, nil
}

func (a agentConvention) answer(ctx context.Context, env Environment, helper HelperTarget, withdrawn bool, r HelperRequest) ([]byte, string) {
	msg := r.Stdin
	if withdrawn {
		if _, err := helperwire.ParseSignRequest(msg); err == nil {
			a.audit(ctx, env, helper, answerNone, nil)
		}
		return helperwire.Failure(), agentOutcomeNoCredential
	}
	if len(msg) == 0 || len(msg) > helperwire.MaxAgentMessage {
		return helperwire.Failure(), agentOutcomeFailed
	}
	switch {
	case msg[0] == helperwire.AgentRequestIdentities && len(msg) == 1:
		return a.list(ctx, env, agentAliases(helper))
	case msg[0] == helperwire.AgentSignRequest:
		req, err := helperwire.ParseSignRequest(msg)
		if err != nil {
			return helperwire.Failure(), agentOutcomeFailed
		}
		return a.sign(ctx, env, helper, req, r.HostKey)
	}
	if _, ok := helperwire.ParseSessionBind(msg); ok {
		return helperwire.Success(), agentOutcomeSuccess
	}
	return helperwire.Failure(), agentOutcomeFailed
}

// list merges the keys of every alias, each key once with the comment it
// first came with; an alias whose Keys fails is left out.
func (a agentConvention) list(ctx context.Context, env Environment, aliases []string) ([]byte, string) {
	var ids []helperwire.AgentIdentity
	failed := false
	for _, alias := range aliases {
		keys, err := a.d.uses.Keys(ctx, env, alias)
		if err != nil {
			failed = true
			continue
		}
		for _, k := range keys {
			if !slices.ContainsFunc(ids, func(id helperwire.AgentIdentity) bool { return bytes.Equal(id.Blob, k.Blob) }) {
				ids = append(ids, helperwire.AgentIdentity{Blob: k.Blob, Comment: k.Comment})
			}
		}
	}
	outcome := agentOutcomeSuccess
	switch {
	case len(ids) > 0:
	case failed:
		outcome = agentOutcomeFailed
	default:
		outcome = agentOutcomeNoCredential
	}
	return helperwire.IdentitiesAnswer(ids), outcome
}

// sign hands req to the first alias, in route order, that holds its key. A
// request no alias holds is audited here; one that reaches Sign is not.
func (a agentConvention) sign(ctx context.Context, env Environment, helper HelperTarget, req helperwire.AgentSignReq, hostKey []byte) ([]byte, string) {
	var failed []string
	for _, alias := range agentAliases(helper) {
		keys, err := a.d.uses.Keys(ctx, env, alias)
		if err != nil {
			failed = append(failed, alias)
			continue
		}
		if !slices.ContainsFunc(keys, func(k credential.PublicKey) bool { return bytes.Equal(k.Blob, req.Key) }) {
			continue
		}
		sig, err := a.d.uses.Sign(ctx, env, alias, credential.SignRequest{
			Key:     req.Key,
			Data:    req.Data,
			Flags:   req.Flags,
			HostKey: hostKey,
		})
		if err != nil {
			return helperwire.Failure(), agentOutcomeFailed
		}
		return helperwire.SignResponse(sig), agentOutcomeSuccess
	}
	if len(failed) > 0 {
		a.audit(ctx, env, helper, answerUnavailable, failed)
		return helperwire.Failure(), agentOutcomeFailed
	}
	a.audit(ctx, env, helper, answerNone, nil)
	return helperwire.Failure(), agentOutcomeNoCredential
}

func (a agentConvention) audit(ctx context.Context, env Environment, helper HelperTarget, result answerResult, aliases []string) {
	a.d.answers.record(ctx, env, answerRecord{
		Path:     helper.Path,
		Protocol: protocolSSHAgent,
		Aliases:  aliases,
		Result:   result,
	})
}

// agentAliases returns the aliases the key slots of helper's routes name, each
// once in order of first appearance, whatever the route's host. A slot that is
// not a lone ${alias.key} names none.
func agentAliases(helper HelperTarget) []string {
	var aliases []string
	for _, route := range helper.Routes {
		t, err := parseTemplate(route.Slots["key"])
		if err != nil {
			continue
		}
		refs := t.refs()
		if len(t.parts) != 1 || t.parts[0].kind != partField || len(refs) != 1 || refs[0].Field != "key" {
			continue
		}
		if !slices.Contains(aliases, refs[0].Alias) {
			aliases = append(aliases, refs[0].Alias)
		}
	}
	return aliases
}
