package manager

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

const valueCaseTenant = "t-value"

var valueCaseHolder = credential.Holder{Kind: "agent", ID: "v1"}

// valueCaseSecret is the plaintext of the values these cases seed; no error
// or log line may carry it.
const valueCaseSecret = "value-case-secret"

// valueCaseLive is an expiry after the manual clock's start.
const valueCaseLive = tablesNow + 60_000

// newValueCaseManager builds a test manager with the kinds of
// holdValidationKinds whose logger writes into the returned buffer, and
// returns it with a context in valueCaseTenant.
func newValueCaseManager(t *testing.T, e engine) (*testManager, context.Context, *bytes.Buffer) {
	t.Helper()
	tm := newTestManager(t, e, withKinds(holdValidationKinds(newTestSigner())...))
	var logs bytes.Buffer
	tm.m.logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return tm, tm.enter(t, valueCaseTenant), &logs
}

// valueCaseEncoded encodes fields as a value column holds them.
func valueCaseEncoded(t *testing.T, fields map[string][]byte) string {
	t.Helper()
	text, err := encodeObject("value", fields)
	if err != nil {
		t.Fatalf("encoding a value: %v", err)
	}
	return text
}

// valueCaseToken is the value every seeded value holds.
func valueCaseToken() map[string][]byte {
	return map[string][]byte{"token": []byte(valueCaseSecret)}
}

// valueCaseSeed writes the holder row of valueCaseHolder with sequence 1, then
// rows as they are.
func valueCaseSeed(t *testing.T, tm *testManager, rows ...any) {
	t.Helper()
	holder := &holderRow{TenantID: valueCaseTenant, Kind: valueCaseHolder.Kind, ID: valueCaseHolder.ID, Sequence: 1}
	useSeed(t, tm, append([]any{holder}, rows...)...)
}

// valueCaseCredential builds a valid credential row of valueCaseTenant.
func valueCaseCredential(id, kind string, form credential.Form) *credentialRow {
	return useCredentialRow(valueCaseTenant, id, kind, form)
}

// valueCaseUse builds the use row of valueCaseHolder that points alias at
// credentialID. With a non-zero expiresAt it holds valueCaseToken, expiring
// then.
func valueCaseUse(t *testing.T, alias, credentialID string, expiresAt int64) *useRow {
	t.Helper()
	row := useUseRow(valueCaseTenant, valueCaseHolder, alias, credentialID)
	if expiresAt != 0 {
		row.Value = valueCaseEncoded(t, valueCaseToken())
		row.ValueIssuedAt, row.ValueExpiresAt = new(tablesNow-1000), new(expiresAt)
	}
	return row
}

// valueCaseReadUse reads the use row of alias of valueCaseHolder.
func valueCaseReadUse(t *testing.T, tm *testManager, alias string) useRow {
	t.Helper()
	var row useRow
	err := tm.m.db.WithContext(tm.seeded(t)).
		Where("tenant_id = ? AND holder_kind = ? AND holder_id = ? AND alias = ?",
			valueCaseTenant, valueCaseHolder.Kind, valueCaseHolder.ID, alias).
		Take(&row).Error
	if err != nil {
		t.Fatalf("reading alias %q: %v", alias, err)
	}
	return row
}

// valueCaseSetTenant disables or deletes valueCaseTenant; an empty state
// leaves it served.
func valueCaseSetTenant(t *testing.T, tm *testManager, state string) {
	t.Helper()
	var err error
	switch state {
	case "":
	case "disabled":
		err = tm.database.roster.SetStatus(t.Context(), valueCaseTenant, tenant.StatusDisabled)
	case "deleted":
		err = tm.database.roster.Delete(t.Context(), valueCaseTenant)
	default:
		t.Fatalf("unknown tenant state %q", state)
	}
	if err != nil {
		t.Fatalf("setting the tenant %s: %v", state, err)
	}
}

// valueCaseWantUnavailable fails the case unless err wraps
// credential.ErrUnavailable and its text names want.
func valueCaseWantUnavailable(t *testing.T, err error, want string) {
	t.Helper()
	if !errors.Is(err, credential.ErrUnavailable) || !strings.Contains(err.Error(), want) {
		t.Fatalf("Value answered %v, want an error wrapping %v that names %s", err, credential.ErrUnavailable, want)
	}
}

// valueCaseWantValue fails the case unless Value answered fields with that
// version and expiry.
func valueCaseWantValue(t *testing.T, v credential.Value, err error, fields map[string][]byte, version int64,
	expiresAt *int64,
) {
	t.Helper()
	if err != nil {
		t.Fatalf("Value answered %v, want a value", err)
	}
	want := credential.Value{Fields: fields, Version: version, ExpiresAt: instantOf(expiresAt)}
	if !reflect.DeepEqual(v, want) {
		t.Fatalf("Value = %+v, want %+v", v, want)
	}
}

// valueCaseNoSecret fails the case when err or the logs carry valueCaseSecret
// or its encoding.
func valueCaseNoSecret(t *testing.T, err error, logs *bytes.Buffer) {
	t.Helper()
	for _, secret := range []string{valueCaseSecret, base64.StdEncoding.EncodeToString([]byte(valueCaseSecret))} {
		if err != nil && strings.Contains(err.Error(), secret) {
			t.Errorf("the error %q carries the value", err)
		}
		if strings.Contains(logs.String(), secret) {
			t.Errorf("the logs carry the value: %s", logs.String())
		}
	}
}

// valueCaseRenewed fails the case unless renew was called once for each alias
// of valueCaseHolder in aliases, in that order and in the foreground; ids
// holds the credential each alias points at.
func valueCaseRenewed(t *testing.T, tm *testManager, aliases []string, ids map[string]string) {
	t.Helper()
	want := make([]fakeRenewCall, 0, len(aliases))
	for _, alias := range aliases {
		want = append(want, fakeRenewCall{
			Target: renewTarget{tenant: valueCaseTenant, credentialID: ids[alias], holder: valueCaseHolder, alias: alias},
			Mode:   renewForeground,
		})
	}
	got := tm.renewer.renewCalls.all()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("renew calls = %+v, want %+v", got, want)
	}
}

// valueCaseErrOf is the renewer error a case scripts by name.
func valueCaseErrOf(name string) error {
	switch name {
	case "upstream":
		return fmt.Errorf("renew: %w", credential.ErrUpstream)
	case "bad-params":
		return fmt.Errorf("renew: %w", credential.ErrBadParams)
	case "transient":
		return errTransient
	}
	return nil
}

// valueSituationCase is one situation Value is asked about: the per-holder
// credential c-1 and the use gh of valueCaseHolder, holding valueCaseToken
// with version 2, as edit leaves them.
type valueSituationCase struct {
	name string
	// noRow leaves the credential row out.
	noRow     bool
	handedOut bool
	// expired makes the value expire at the clock's start.
	expired bool
	edit    func(row *credentialRow, use *useRow)
	// tenant is "", "disabled" or "deleted".
	tenant string
	// want is empty when Value hands out the value and otherwise the text its
	// error names.
	want string
}

// valueCaseSituations runs Value for each case on every engine. Only a valid
// credential is renewed and has its request recorded.
func valueCaseSituations(t *testing.T, cases []valueSituationCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				tm, ctx, logs := newValueCaseManager(t, e)
				row := valueCaseCredential("c-1", "per-holder", credential.FormValue)
				expiresAt := valueCaseLive
				if c.expired {
					expiresAt = tablesNow
				}
				use := valueCaseUse(t, "gh", "c-1", expiresAt)
				use.Version, use.HandedOut = 2, c.handedOut
				if c.edit != nil {
					c.edit(row, use)
				}
				rows := []any{use}
				if !c.noRow {
					rows = append(rows, row)
				}
				valueCaseSeed(t, tm, rows...)
				valueCaseSetTenant(t, tm, c.tenant)

				v, err := tm.m.Value(ctx, valueCaseHolder, "gh")
				valueCaseNoSecret(t, err, logs)
				after := valueCaseReadUse(t, tm, "gh")
				if c.want == "" {
					valueCaseWantValue(t, v, err, valueCaseToken(), 2, new(expiresAt))
					if !after.HandedOut {
						t.Error("handing out the value left handed_out false")
					}
				} else {
					valueCaseWantUnavailable(t, err, c.want)
					if after.HandedOut != c.handedOut {
						t.Errorf("handed_out = %v after a refusal, want %v", after.HandedOut, c.handedOut)
					}
				}
				valid := c.want == "" && c.edit == nil && c.tenant == ""
				if valid {
					valueCaseRenewed(t, tm, []string{"gh"}, map[string]string{"gh": "c-1"})
					if after.RequestedAt == nil || *after.RequestedAt != tablesNow {
						t.Errorf("requested_at = %v, want %d", after.RequestedAt, tablesNow)
					}
					return
				}
				valueCaseRenewed(t, tm, nil, nil)
				if after.RequestedAt != nil {
					t.Errorf("requested_at = %d, want none outside a valid credential", *after.RequestedAt)
				}
			})
		})
	}
}

// TestValueSituationTable checks Value's answer in every row of the table of
// situations.
func TestValueSituationTable(t *testing.T) {
	accountDisabled := func(row *credentialRow, _ *useRow) { row.AccountDisabled = true }
	suspended := func(row *credentialRow, _ *useRow) { row.MembershipSuspended = true }
	kindMissing := func(row *credentialRow, _ *useRow) { row.Kind = "gone" }
	providerMissing := func(row *credentialRow, _ *useRow) { row.Provider = "nowhere" }
	invalid := func(row *credentialRow, _ *useRow) { row.State = string(credential.StateInvalid) }
	valueCaseSituations(t, []valueSituationCase{
		{name: "tenant deleted", handedOut: true, tenant: "deleted", want: "the tenant has been deleted"},
		{
			name: "credential deleted", noRow: true, handedOut: true, want: `reason "deleted"`,
			edit: func(_ *credentialRow, use *useRow) { use.CredentialDeleted = true },
		},
		{name: "credential row gone", noRow: true, handedOut: true, want: `reason "deleted"`},
		{
			name: "deleting", handedOut: true, want: `reason "deleted"`,
			edit: func(row *credentialRow, _ *useRow) { row.Deleting = true },
		},
		{
			name: "disabled", handedOut: true, want: `reason "disabled"`,
			edit: func(row *credentialRow, _ *useRow) { row.Disabled = true },
		},
		{name: "account-disabled handed out", handedOut: true, edit: accountDisabled},
		{name: "account-disabled not handed out", edit: accountDisabled, want: `reason "account-disabled"`},
		{name: "account-disabled expired", handedOut: true, expired: true, edit: accountDisabled, want: `reason "account-disabled"`},
		{name: "membership-suspended handed out", handedOut: true, edit: suspended},
		{name: "membership-suspended not handed out", edit: suspended, want: `reason "membership-suspended"`},
		{name: "kind-missing handed out", handedOut: true, edit: kindMissing},
		{name: "kind-missing not handed out", edit: kindMissing, want: `reason "kind-missing"`},
		{name: "provider-missing handed out", handedOut: true, edit: providerMissing},
		{name: "provider-missing not handed out", edit: providerMissing, want: `reason "provider-missing"`},
		{name: "tenant disabled unexpired", tenant: "disabled"},
		{name: "tenant disabled expired", expired: true, tenant: "disabled", want: `reason "tenant-disabled"`},
		{name: "invalid unexpired", edit: invalid},
		{name: "invalid expired", expired: true, edit: invalid, want: `reason "invalid"`},
		{name: "valid"},
	})
}

// TestValueSituationOrder checks that when several situations hold at once
// Value answers by the first of them in the table's order.
func TestValueSituationOrder(t *testing.T) {
	valueCaseSituations(t, []valueSituationCase{
		{
			name: "tenant deleted before deleting and disabled", handedOut: true, tenant: "deleted",
			want: "the tenant has been deleted",
			edit: func(row *credentialRow, _ *useRow) { row.Deleting, row.Disabled = true, true },
		},
		{
			name: "deleting before disabled and invalid", handedOut: true, tenant: "disabled", want: `reason "deleted"`,
			edit: func(row *credentialRow, _ *useRow) {
				row.Deleting, row.Disabled, row.State = true, true, string(credential.StateInvalid)
			},
		},
		{
			name: "disabled before the withheld reasons", handedOut: true, tenant: "disabled", want: `reason "disabled"`,
			edit: func(row *credentialRow, _ *useRow) {
				row.Disabled, row.AccountDisabled, row.MembershipSuspended, row.Kind = true, true, true, "gone"
			},
		},
		{
			name: "account-disabled before membership-suspended", want: `reason "account-disabled"`,
			edit: func(row *credentialRow, _ *useRow) { row.AccountDisabled, row.MembershipSuspended = true, true },
		},
		{
			name: "membership-suspended before kind-missing", want: `reason "membership-suspended"`,
			edit: func(row *credentialRow, _ *useRow) { row.MembershipSuspended, row.Kind = true, "gone" },
		},
		{
			name: "kind-missing before provider-missing", want: `reason "kind-missing"`,
			edit: func(row *credentialRow, _ *useRow) { row.Kind, row.Provider = "gone", "nowhere" },
		},
		{
			name: "provider-missing before tenant disabled and invalid", tenant: "disabled", want: `reason "provider-missing"`,
			edit: func(row *credentialRow, _ *useRow) {
				row.Provider, row.State = "nowhere", string(credential.StateInvalid)
			},
		},
		{
			name: "withheld but handed out before tenant disabled", handedOut: true, tenant: "disabled",
			edit: func(row *credentialRow, _ *useRow) { row.Provider = "nowhere" },
		},
		{
			name: "tenant disabled before invalid", expired: true, tenant: "disabled", want: `reason "tenant-disabled"`,
			edit: func(row *credentialRow, _ *useRow) { row.State = string(credential.StateInvalid) },
		},
	})
}

// TestValueSharedPerHolderStatic checks that a valid credential hands out the
// shared value, the holder's own value or the static original by its kind,
// after renewing once in the foreground.
func TestValueSharedPerHolderStatic(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, logs := newValueCaseManager(t, e)
		shared := valueCaseCredential("c-shared", "shared", credential.FormValue)
		shared.Version, shared.Value, shared.ValueExpiresAt = 4, valueCaseEncoded(t, valueCaseToken()), new(valueCaseLive)
		perHolder := valueCaseCredential("c-ph", "per-holder", credential.FormValue)
		static := valueCaseCredential("c-static", "static", credential.FormValue)
		staticFields := map[string][]byte{"user": []byte("u"), "password": []byte(valueCaseSecret)}
		static.Version, static.Fields = 5, valueCaseEncoded(t, staticFields)
		held := valueCaseUse(t, "ph", "c-ph", valueCaseLive)
		held.Version = 2
		valueCaseSeed(t, tm, shared, perHolder, static, held,
			valueCaseUse(t, "sh", "c-shared", 0),
			valueCaseUse(t, "st", "c-static", 0),
			valueCaseUse(t, "issued", "c-ph", 0),
		)
		issued := map[string][]byte{"token": []byte("issued-by-renew")}
		tm.renewer.renewFn = func(ctx context.Context, target renewTarget, _ renewMode) error {
			if target.alias != "issued" {
				return nil
			}
			next := useUseRow(valueCaseTenant, valueCaseHolder, "issued", "c-ph")
			next.Value, next.ValueExpiresAt = valueCaseEncoded(t, issued), new(valueCaseLive)
			return tm.m.db.WithContext(ctx).Model(next).Select("value", "value_expires_at").Updates(next).Error
		}

		v, err := tm.m.Value(ctx, valueCaseHolder, "sh")
		valueCaseWantValue(t, v, err, valueCaseToken(), 4, new(valueCaseLive))
		v, err = tm.m.Value(ctx, valueCaseHolder, "ph")
		valueCaseWantValue(t, v, err, valueCaseToken(), 2, new(valueCaseLive))
		v, err = tm.m.Value(ctx, valueCaseHolder, "st")
		valueCaseWantValue(t, v, err, staticFields, 5, nil)
		v, err = tm.m.Value(ctx, valueCaseHolder, "issued")
		valueCaseWantValue(t, v, err, issued, 1, new(valueCaseLive))
		valueCaseRenewed(t, tm, []string{"sh", "ph", "st", "issued"},
			map[string]string{"sh": "c-shared", "ph": "c-ph", "st": "c-static", "issued": "c-ph"})
		valueCaseNoSecret(t, nil, logs)
	})
}

// TestValueRecordsRequestBeforeRenew checks that the moment of the request is
// committed before the renewer is called.
func TestValueRecordsRequestBeforeRenew(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := newValueCaseManager(t, e)
		valueCaseSeed(t, tm, valueCaseCredential("c-1", "per-holder", credential.FormValue),
			valueCaseUse(t, "gh", "c-1", valueCaseLive))
		tm.manual.Advance(5 * time.Second)
		want := tablesNow + 5000
		var seen *int64
		tm.renewer.renewFn = func(context.Context, renewTarget, renewMode) error {
			seen = valueCaseReadUse(t, tm, "gh").RequestedAt
			return nil
		}
		if _, err := tm.m.Value(ctx, valueCaseHolder, "gh"); err != nil {
			t.Fatalf("Value = %v, want nil", err)
		}
		if seen == nil || *seen != want {
			t.Fatalf("requested_at seen by the renewer = %v, want %d", seen, want)
		}
	})
}

// TestValueKeepsRequestOnRenewFailure checks that the recorded request stays
// when the renewer fails.
func TestValueKeepsRequestOnRenewFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := newValueCaseManager(t, e)
		valueCaseSeed(t, tm, valueCaseCredential("c-1", "per-holder", credential.FormValue),
			valueCaseUse(t, "gh", "c-1", 0))
		tm.renewer.renewFn = func(context.Context, renewTarget, renewMode) error { return valueCaseErrOf("upstream") }
		if _, err := tm.m.Value(ctx, valueCaseHolder, "gh"); !errors.Is(err, credential.ErrUpstream) {
			t.Fatalf("Value = %v, want an error wrapping %v", err, credential.ErrUpstream)
		}
		if got := valueCaseReadUse(t, tm, "gh").RequestedAt; got == nil || *got != tablesNow {
			t.Fatalf("requested_at = %v after a failed renewal, want %d", got, tablesNow)
		}
	})
}

// TestValueFallsBackToUnexpiredOnRenewError checks that an unexpired value is
// handed out whatever the renewer answers.
func TestValueFallsBackToUnexpiredOnRenewError(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, logs := newValueCaseManager(t, e)
		outcomes := []string{"upstream", "bad-params", "transient"}
		rows := []any{valueCaseCredential("c-1", "per-holder", credential.FormValue)}
		for _, alias := range outcomes {
			rows = append(rows, valueCaseUse(t, alias, "c-1", valueCaseLive))
		}
		valueCaseSeed(t, tm, rows...)
		tm.renewer.renewFn = func(_ context.Context, target renewTarget, _ renewMode) error {
			return valueCaseErrOf(target.alias)
		}
		for _, alias := range outcomes {
			v, err := tm.m.Value(ctx, valueCaseHolder, alias)
			valueCaseWantValue(t, v, err, valueCaseToken(), 1, new(valueCaseLive))
		}
		valueCaseNoSecret(t, nil, logs)
	})
}

// TestValuePropagatesUpstreamAndBadParams checks what Value answers when the
// value has expired: the renewer's ErrUpstream or ErrBadParams, an internal
// error for any other failure, and ErrUnavailable with the reason pending
// when the renewer succeeded without a value.
func TestValuePropagatesUpstreamAndBadParams(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, logs := newValueCaseManager(t, e)
		outcomes := []string{"upstream", "bad-params", "transient", "none"}
		rows := []any{valueCaseCredential("c-1", "per-holder", credential.FormValue)}
		for _, alias := range outcomes {
			rows = append(rows, valueCaseUse(t, alias, "c-1", tablesNow))
		}
		valueCaseSeed(t, tm, rows...)
		tm.renewer.renewFn = func(_ context.Context, target renewTarget, _ renewMode) error {
			return valueCaseErrOf(target.alias)
		}
		sentinels := []error{credential.ErrUpstream, credential.ErrBadParams, credential.ErrUnavailable}
		wrapsOnly := func(err, want error) bool {
			for _, s := range sentinels {
				if errors.Is(err, s) != errors.Is(want, s) {
					return false
				}
			}
			return err != nil
		}
		for alias, want := range map[string]error{
			"upstream":   credential.ErrUpstream,
			"bad-params": credential.ErrBadParams,
			"transient":  nil,
			"none":       credential.ErrUnavailable,
		} {
			_, err := tm.m.Value(ctx, valueCaseHolder, alias)
			valueCaseNoSecret(t, err, logs)
			if !wrapsOnly(err, want) {
				t.Errorf("Value(%s) = %v, want an error wrapping only %v of %v", alias, err, want, sentinels)
			}
		}
		_, err := tm.m.Value(ctx, valueCaseHolder, "none")
		valueCaseWantUnavailable(t, err, `reason "pending"`)
	})
}

// TestValueNeverReturnsExpired checks that a value stops being handed out the
// moment it expires, in every situation that would hand it out.
func TestValueNeverReturnsExpired(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := newValueCaseManager(t, e)
		expiresAt := tablesNow + 10_000
		invalid := valueCaseCredential("c-invalid", "per-holder", credential.FormValue)
		invalid.State = string(credential.StateInvalid)
		withheld := valueCaseCredential("c-withheld", "per-holder", credential.FormValue)
		withheld.AccountDisabled = true
		shared := valueCaseCredential("c-shared", "shared", credential.FormValue)
		shared.Value, shared.ValueExpiresAt = valueCaseEncoded(t, valueCaseToken()), new(expiresAt)
		withheldUse := valueCaseUse(t, "withheld", "c-withheld", expiresAt)
		withheldUse.HandedOut = true
		valueCaseSeed(t, tm, valueCaseCredential("c-valid", "per-holder", credential.FormValue), invalid, withheld, shared,
			valueCaseUse(t, "valid", "c-valid", expiresAt),
			valueCaseUse(t, "invalid", "c-invalid", expiresAt),
			withheldUse,
			valueCaseUse(t, "shared", "c-shared", 0),
		)
		reasons := map[string]string{
			"valid": `reason "pending"`, "invalid": `reason "invalid"`,
			"withheld": `reason "account-disabled"`, "shared": `reason "pending"`,
		}
		tm.manual.Advance(9999 * time.Millisecond)
		for alias := range reasons {
			if _, err := tm.m.Value(ctx, valueCaseHolder, alias); err != nil {
				t.Errorf("Value(%s) one millisecond before expiry = %v, want the value", alias, err)
			}
		}
		tm.manual.Advance(time.Millisecond)
		for alias, want := range reasons {
			v, err := tm.m.Value(ctx, valueCaseHolder, alias)
			if v.Fields != nil {
				t.Errorf("Value(%s) handed out %v at expiry", alias, v)
			}
			valueCaseWantUnavailable(t, err, want)
		}
		valueCaseSetTenant(t, tm, "disabled")
		_, err := tm.m.Value(ctx, valueCaseHolder, "valid")
		valueCaseWantUnavailable(t, err, `reason "tenant-disabled"`)
	})
}

// TestValueMarksHandedOutOnce checks that handed_out is written once, only
// when a value is handed out, and without raising the holder's sequence.
func TestValueMarksHandedOutOnce(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := newValueCaseManager(t, e)
		valueCaseSeed(t, tm, valueCaseCredential("c-1", "per-holder", credential.FormValue),
			valueCaseUse(t, "gh", "c-1", valueCaseLive),
			valueCaseUse(t, "stale", "c-1", tablesNow),
		)
		var marks atomic.Int64
		count := func(tx *gorm.DB) {
			if strings.Contains(tx.Statement.SQL.String(), "handed_out") {
				marks.Add(1)
			}
		}
		if err := tm.m.db.Callback().Update().After("gorm:update").Register("test:value-handed-out", count); err != nil {
			t.Fatalf("registering the update callback: %v", err)
		}

		if _, err := tm.m.Value(ctx, valueCaseHolder, "stale"); err == nil {
			t.Fatal("Value(stale) handed out an expired value")
		}
		if valueCaseReadUse(t, tm, "stale").HandedOut || marks.Load() != 0 {
			t.Fatalf("a refused Value marked the alias handed out (%d writes)", marks.Load())
		}
		for range 2 {
			if _, err := tm.m.Value(ctx, valueCaseHolder, "gh"); err != nil {
				t.Fatalf("Value(gh) = %v, want the value", err)
			}
		}
		if !valueCaseReadUse(t, tm, "gh").HandedOut {
			t.Error("handing out the value left handed_out false")
		}
		if n := marks.Load(); n != 1 {
			t.Errorf("handed_out was written %d times, want once", n)
		}
		key := useHolderKey{Tenant: valueCaseTenant, Kind: valueCaseHolder.Kind, ID: valueCaseHolder.ID}
		if got := useHolderSequences(t, tm)[key]; got != 1 {
			t.Errorf("sequence = %d after handing out, want 1", got)
		}
		if n := tm.changes.bumpCalls.count(); n != 0 {
			t.Errorf("Value called bump %d times, want none", n)
		}
	})
}

// TestValueRejectsDirectoryAndSigning checks that a directory or signing alias
// answers ErrInvalidUse before its situation is judged.
func TestValueRejectsDirectoryAndSigning(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := newValueCaseManager(t, e)
		disabled := valueCaseCredential("c-off", "signing", credential.FormSigning)
		disabled.Disabled = true
		valueCaseSeed(t, tm,
			valueCaseCredential("c-dir", "dir", credential.FormDirectory),
			valueCaseCredential("c-sig", "signing", credential.FormSigning),
			disabled,
			valueCaseUse(t, "dir", "c-dir", 0),
			valueCaseUse(t, "sig", "c-sig", 0),
			valueCaseUse(t, "off", "c-off", 0),
		)
		for _, alias := range []string{"dir", "sig", "off"} {
			if _, err := tm.m.Value(ctx, valueCaseHolder, alias); !errors.Is(err, credential.ErrInvalidUse) {
				t.Errorf("Value(%s) = %v, want an error wrapping %v", alias, err, credential.ErrInvalidUse)
			}
			if got := valueCaseReadUse(t, tm, alias).RequestedAt; got != nil {
				t.Errorf("Value(%s) recorded a request at %d", alias, *got)
			}
		}
		valueCaseRenewed(t, tm, nil, nil)
	})
}

// TestValueUnknownHolderOrAlias checks that a holder or alias that does not
// exist in the tenant of ctx, or a ctx without a tenant, answers ErrNotFound.
func TestValueUnknownHolderOrAlias(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := newValueCaseManager(t, e)
		stranger := credential.Holder{Kind: "agent", ID: "elsewhere"}
		valueCaseSeed(t, tm, valueCaseCredential("c-1", "per-holder", credential.FormValue),
			valueCaseUse(t, "gh", "c-1", valueCaseLive))
		useSeedHolder(t, tm, "t-other", stranger, 1)
		other := useUseRow("t-other", stranger, "gh", "c-1")
		useSeed(t, tm, other)
		for name, call := range map[string]func() error{
			"unknown holder": func() error {
				_, err := tm.m.Value(ctx, credential.Holder{Kind: "agent", ID: "nobody"}, "gh")
				return err
			},
			"unknown alias": func() error { _, err := tm.m.Value(ctx, valueCaseHolder, "nothing"); return err },
			"another tenant's holder": func() error {
				_, err := tm.m.Value(ctx, stranger, "gh")
				return err
			},
			"no tenant": func() error { _, err := tm.m.Value(t.Context(), valueCaseHolder, "gh"); return err },
		} {
			if err := call(); !errors.Is(err, credential.ErrNotFound) {
				t.Errorf("%s: Value = %v, want an error wrapping %v", name, err, credential.ErrNotFound)
			}
		}
		valueCaseRenewed(t, tm, nil, nil)
	})
}

// TestRefreshAllAliasesFirstError checks that Refresh records the request of
// and renews every value alias in alias order, hands out nothing and answers
// the first failure, while an alias with an unexpired value does not fail.
func TestRefreshAllAliasesFirstError(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, logs := newValueCaseManager(t, e)
		valueCaseSeed(t, tm, valueCaseCredential("c-1", "per-holder", credential.FormValue),
			valueCaseUse(t, "a", "c-1", 0),
			valueCaseUse(t, "b", "c-1", 0),
			valueCaseUse(t, "c", "c-1", 0),
			valueCaseUse(t, "d", "c-1", valueCaseLive),
		)
		failures := map[string]string{"a": "upstream", "b": "bad-params", "d": "transient"}
		tm.renewer.renewFn = func(_ context.Context, target renewTarget, _ renewMode) error {
			return valueCaseErrOf(failures[target.alias])
		}
		err := tm.m.Refresh(ctx, valueCaseHolder)
		if !errors.Is(err, credential.ErrUpstream) || errors.Is(err, credential.ErrBadParams) {
			t.Errorf("Refresh = %v, want the first failure, wrapping only %v", err, credential.ErrUpstream)
		}
		valueCaseNoSecret(t, err, logs)
		aliases := []string{"a", "b", "c", "d"}
		valueCaseRenewed(t, tm, aliases, map[string]string{"a": "c-1", "b": "c-1", "c": "c-1", "d": "c-1"})
		for _, alias := range aliases {
			use := valueCaseReadUse(t, tm, alias)
			if use.RequestedAt == nil || *use.RequestedAt != tablesNow {
				t.Errorf("requested_at of %s = %v, want %d", alias, use.RequestedAt, tablesNow)
			}
			if use.HandedOut {
				t.Errorf("Refresh marked %s handed out", alias)
			}
		}

		tm.renewer.renewFn = nil
		if err := tm.m.Refresh(ctx, valueCaseHolder); err != nil {
			t.Errorf("Refresh with a renewer that succeeds = %v, want nil", err)
		}
		if err := tm.m.Refresh(ctx, credential.Holder{Kind: "agent", ID: "nobody"}); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Refresh(an unknown holder) = %v, want an error wrapping %v", err, credential.ErrNotFound)
		}
		if err := tm.m.Refresh(t.Context(), valueCaseHolder); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Refresh without a tenant = %v, want an error wrapping %v", err, credential.ErrNotFound)
		}
	})
}

// TestRefreshSkipsDirectoryAndSigning checks that Refresh leaves directory and
// signing aliases, and value aliases whose credential is not valid, alone.
func TestRefreshSkipsDirectoryAndSigning(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := newValueCaseManager(t, e)
		disabled := valueCaseCredential("c-off", "per-holder", credential.FormValue)
		disabled.Disabled = true
		gone := valueCaseUse(t, "gone", "c-gone", 0)
		gone.CredentialDeleted = true
		valueCaseSeed(t, tm,
			valueCaseCredential("c-dir", "dir", credential.FormDirectory),
			valueCaseCredential("c-sig", "signing", credential.FormSigning),
			valueCaseCredential("c-val", "per-holder", credential.FormValue),
			disabled,
			valueCaseUse(t, "dir", "c-dir", 0),
			valueCaseUse(t, "sig", "c-sig", 0),
			valueCaseUse(t, "val", "c-val", 0),
			valueCaseUse(t, "off", "c-off", 0),
			gone,
		)
		if err := tm.m.Refresh(ctx, valueCaseHolder); err != nil {
			t.Fatalf("Refresh = %v, want nil", err)
		}
		valueCaseRenewed(t, tm, []string{"val"}, map[string]string{"val": "c-val"})
		for _, alias := range []string{"dir", "sig", "off", "gone"} {
			if got := valueCaseReadUse(t, tm, alias).RequestedAt; got != nil {
				t.Errorf("Refresh recorded a request of %s at %d", alias, *got)
			}
		}
	})
}
