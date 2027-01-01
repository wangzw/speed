package saml

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/observability"
)

const (
	meterName            = "authn"
	assertionsInstrument = "authn.sso.assertions"
	protocolAttribute    = "protocol"
	outcomeAttribute     = "outcome"
)

const (
	outcomeAccepted    = "accepted"
	outcomeSignature   = "signature"
	outcomeAudience    = "audience"
	outcomeTime        = "time"
	outcomeReplay      = "replay"
	outcomeInResponse  = "in-response-to"
	outcomeIssuer      = "issuer"
	outcomeDestination = "destination"
	outcomeOther       = "other"
)

const actionSSOReject = "authn.sso.reject"

// vocabulary declares the SSO rejection action and outcomes this method writes.
// authn.sso declares the same terms; the messages live in authn.sso.
func vocabulary() audit.Vocabulary {
	return audit.Vocabulary{
		Actions: []audit.ActionTerm{
			{Name: actionSSOReject, TitleKey: actionSSOReject + ".title"},
		},
		Outcomes: []audit.OutcomeTerm{
			{Name: outcomeSignature, TitleKey: "authn.sso.outcome." + outcomeSignature, Kind: audit.OutcomeKindFailure},
			{Name: outcomeAudience, TitleKey: "authn.sso.outcome." + outcomeAudience, Kind: audit.OutcomeKindFailure},
			{Name: outcomeTime, TitleKey: "authn.sso.outcome." + outcomeTime, Kind: audit.OutcomeKindFailure},
			{Name: outcomeReplay, TitleKey: "authn.sso.outcome." + outcomeReplay, Kind: audit.OutcomeKindFailure},
			{Name: outcomeInResponse, TitleKey: "authn.sso.outcome." + outcomeInResponse, Kind: audit.OutcomeKindFailure},
			{Name: outcomeIssuer, TitleKey: "authn.sso.outcome." + outcomeIssuer, Kind: audit.OutcomeKindFailure},
			{Name: outcomeDestination, TitleKey: "authn.sso.outcome." + outcomeDestination, Kind: audit.OutcomeKindFailure},
			{Name: outcomeOther, TitleKey: "authn.sso.outcome." + outcomeOther, Kind: audit.OutcomeKindFailure},
		},
	}
}

type meters struct {
	assertions metric.Int64Counter
}

func newMeters(provider observability.MeterProvider) (meters, error) {
	var m meters
	counter, err := provider.Meter(meterName).Int64Counter(assertionsInstrument,
		metric.WithUnit("{assertion}"),
		metric.WithDescription("SAML and enterprise OIDC assertion outcomes, by protocol and outcome"))
	if err != nil {
		return meters{}, fmt.Errorf("creating the %s counter: %w", assertionsInstrument, err)
	}
	m.assertions = counter
	return m, nil
}

func (m meters) assertion(ctx context.Context, protocol, outcome string) {
	if m.assertions != nil {
		m.assertions.Add(ctx, 1, metric.WithAttributes(
			attribute.String(protocolAttribute, protocol),
			attribute.String(outcomeAttribute, outcome)))
	}
}

func (p *product) reject(ctx context.Context, idpID, outcome string, reason string) authn.Step {
	p.meters.assertion(ctx, providerProtocol, outcome)
	p.auditReject(ctx, idpID, outcome)
	return authn.StepRefused(fmt.Errorf("%s: %s: %w", ModuleName, reason, authn.ErrInvalidCredentials))
}

func (p *product) accept(ctx context.Context) {
	p.meters.assertion(ctx, providerProtocol, outcomeAccepted)
}

func stepUnavailable(doing string, err error) authn.Step {
	return authn.StepUnavailable(fmt.Errorf("%w: %s: %w", authn.ErrUnavailable, ModuleName+" "+doing, err))
}

// warnProviderRead logs a provider read failure other than a missing row.
func (p *product) warnProviderRead(ctx context.Context, id string, err error) {
	attrs := []slog.Attr{slog.String("idp", id), slog.String("cause", err.Error())}
	p.logger.LogAttrs(ctx, slog.LevelWarn, diagnosticPrefix+ModuleName+": reading the provider failed", attrs...)
}

func (p *product) auditReject(ctx context.Context, idpID, outcome string) {
	if p.audit == nil {
		return
	}
	err := p.audit.Record(ctx, audit.Entry{
		Action:  actionSSOReject,
		Object:  idpID,
		Outcome: outcome,
	})
	if err != nil {
		level := slog.LevelError
		if errors.Is(ctx.Err(), context.Canceled) {
			level = slog.LevelDebug
		}
		p.logger.LogAttrs(ctx, level, ModuleName+": an SSO reject audit row could not be written",
			slog.String("idp", idpID), slog.String("cause", err.Error()))
	}
}
