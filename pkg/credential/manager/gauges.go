package manager

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// gaugeReadTimeout bounds the reads of one collection. It is not a setting.
const gaugeReadTimeout = 5 * time.Second

// The attributes of credential.credentials, and the value of its unavailable
// attribute for a credential that can be handed out.
const (
	gaugeFormAttribute        = "form"
	gaugeStateAttribute       = "state"
	gaugeUnavailableAttribute = "unavailable"
	gaugeAvailable            = "none"
)

// gaugeCredentialKey is one series of credential.credentials.
type gaugeCredentialKey struct {
	form        string
	state       string
	unavailable string
}

// gaugeReading is what one collection counted across tenants.
type gaugeReading struct {
	credentials map[gaugeCredentialKey]int64
	holders     map[string]int64
	pending     int64
}

// gaugeCredentialGroup is one group of the value and directory credentials:
// the columns the reason they cannot be handed out depends on, and a count.
type gaugeCredentialGroup struct {
	Form                string
	State               string
	Disabled            bool
	AccountDisabled     bool
	MembershipSuspended bool
	Kind                string
	Provider            string
	N                   int64
}

// gaugeHolderGroup is the count of the holders of one kind.
type gaugeHolderGroup struct {
	Kind string
	N    int64
}

// registerGauges registers credential.credentials, credential.holders and
// credential.revocations.pending on meter. Each collection counts the rows of
// every tenant afresh; a collection that cannot read them observes nothing and
// logs a Debug line. A nil meter registers nothing and returns a nil
// registration.
func (m *manager) registerGauges(meter metric.Meter) (metric.Registration, error) {
	if meter == nil {
		return nil, nil
	}
	credentials, err := meter.Int64ObservableGauge(credentialsGauge,
		metric.WithUnit("{credential}"),
		metric.WithDescription("Credentials by form, state and the reason they cannot be handed out"))
	if err != nil {
		return nil, fmt.Errorf("creating the %s gauge: %w", credentialsGauge, err)
	}
	holders, err := meter.Int64ObservableGauge(holdersGauge,
		metric.WithUnit("{holder}"),
		metric.WithDescription("Holders by kind"))
	if err != nil {
		return nil, fmt.Errorf("creating the %s gauge: %w", holdersGauge, err)
	}
	pending, err := meter.Int64ObservableGauge(revocationsPendingGauge,
		metric.WithUnit("{revocation}"),
		metric.WithDescription("Issued values waiting to be revoked at the third party"))
	if err != nil {
		return nil, fmt.Errorf("creating the %s gauge: %w", revocationsPendingGauge, err)
	}
	registration, err := meter.RegisterCallback(func(ctx context.Context, o metric.Observer) error {
		reading, readErr := m.gaugeRead(ctx)
		if readErr != nil {
			m.logger.Debug("credential.manager: the gauges could not be read", slog.String("cause", readErr.Error()))
			return nil
		}
		for key, n := range reading.credentials {
			o.ObserveInt64(credentials, n, metric.WithAttributes(
				attribute.String(gaugeFormAttribute, key.form),
				attribute.String(gaugeStateAttribute, key.state),
				attribute.String(gaugeUnavailableAttribute, key.unavailable)))
		}
		for kind, n := range reading.holders {
			o.ObserveInt64(holders, n, metric.WithAttributes(attribute.String(kindAttribute, kind)))
		}
		o.ObserveInt64(pending, reading.pending)
		return nil
	}, credentials, holders, pending)
	if err != nil {
		return nil, fmt.Errorf("registering the %s, %s and %s gauges: %w",
			credentialsGauge, holdersGauge, revocationsPendingGauge, err)
	}
	return registration, nil
}

// gaugeRead counts the rows behind the three gauges across tenants within
// gaugeReadTimeout. The value and directory credentials are counted in groups
// and their reason is worked out from the group's columns; the signing
// credentials are read one by one, since their Signer decides whether they are
// available.
func (m *manager) gaugeRead(ctx context.Context) (gaugeReading, error) {
	ctx, cancel := clock.WithTimeout(tenant.CrossTenant(ctx), m.clock, gaugeReadTimeout)
	defer cancel()
	db := m.db.WithContext(ctx)
	reading := gaugeReading{credentials: map[gaugeCredentialKey]int64{}, holders: map[string]int64{}}
	signing := string(credential.FormSigning)

	const grouped = "form, state, disabled, account_disabled, membership_suspended, kind, provider"
	var groups []gaugeCredentialGroup
	err := db.Model(&credentialRow{}).Select(grouped+", COUNT(*) AS n").Where("form <> ?", signing).
		Group(grouped).Scan(&groups).Error
	if err != nil {
		return gaugeReading{}, fmt.Errorf("credential.manager: counting the credentials: %w", err)
	}
	for _, g := range groups {
		row := credentialRow{
			Kind: g.Kind, Provider: g.Provider, Disabled: g.Disabled,
			AccountDisabled: g.AccountDisabled, MembershipSuspended: g.MembershipSuspended,
		}
		reading.credentials[gaugeCredentialKey{g.Form, g.State, m.gaugeUnavailable(ctx, row)}] += g.N
	}

	var signers []credentialRow
	err = db.Select("tenant_id", "id", "form", "state", "disabled", "account_disabled", "membership_suspended",
		"kind", "provider", "fields").Where("form = ?", signing).Find(&signers).Error
	if err != nil {
		return gaugeReading{}, fmt.Errorf("credential.manager: reading the signing credentials: %w", err)
	}
	for _, row := range signers {
		reading.credentials[gaugeCredentialKey{row.Form, row.State, m.gaugeUnavailable(ctx, row)}]++
	}

	var holderGroups []gaugeHolderGroup
	if err = db.Model(&holderRow{}).Select("kind, COUNT(*) AS n").Group("kind").Scan(&holderGroups).Error; err != nil {
		return gaugeReading{}, fmt.Errorf("credential.manager: counting the holders: %w", err)
	}
	for _, g := range holderGroups {
		reading.holders[g.Kind] += g.N
	}

	if err = db.Model(&revocationRow{}).Where("must_revoke = ?", true).Count(&reading.pending).Error; err != nil {
		return gaugeReading{}, fmt.Errorf("credential.manager: counting the pending revocations: %w", err)
	}
	return reading, nil
}

// gaugeUnavailable returns the unavailable attribute of row.
func (m *manager) gaugeUnavailable(ctx context.Context, row credentialRow) string {
	if reason := m.kinds.unavailable(ctx, row); reason != "" {
		return string(reason)
	}
	return gaugeAvailable
}
