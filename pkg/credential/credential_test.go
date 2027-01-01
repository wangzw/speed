package credential_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/credential"
)

// TestValueConstants checks the string value of every enumerated constant.
func TestValueConstants(t *testing.T) {
	cases := []struct {
		name string
		got  string
		want string
	}{
		{"FormValue", string(credential.FormValue), "value"},
		{"FormDirectory", string(credential.FormDirectory), "directory"},
		{"FormSigning", string(credential.FormSigning), "signing"},

		{"StateEmpty", string(credential.StateEmpty), "empty"},
		{"StateValid", string(credential.StateValid), "valid"},
		{"StateInvalid", string(credential.StateInvalid), "invalid"},

		{"UnavailableDisabled", string(credential.UnavailableDisabled), "disabled"},
		{"UnavailableAccountDisabled", string(credential.UnavailableAccountDisabled), "account-disabled"},
		{"UnavailableMembershipSuspended", string(credential.UnavailableMembershipSuspended), "membership-suspended"},
		{"UnavailableKindMissing", string(credential.UnavailableKindMissing), "kind-missing"},
		{"UnavailableProviderMissing", string(credential.UnavailableProviderMissing), "provider-missing"},

		{"OutcomeValue", string(credential.OutcomeValue), "value"},
		{"OutcomeNone", string(credential.OutcomeNone), "none"},
		{"OutcomeKeep", string(credential.OutcomeKeep), "keep"},
		{"OutcomeDirectory", string(credential.OutcomeDirectory), "directory"},
		{"OutcomeSigner", string(credential.OutcomeSigner), "signer"},

		{"ReasonPending", string(credential.ReasonPending), "pending"},
		{"ReasonUpstream", string(credential.ReasonUpstream), "upstream"},
		{"ReasonBadParams", string(credential.ReasonBadParams), "bad-params"},
		{"ReasonMissingField", string(credential.ReasonMissingField), "missing-field"},
		{"ReasonInvalid", string(credential.ReasonInvalid), "invalid"},
		{"ReasonDeleted", string(credential.ReasonDeleted), "deleted"},
		{"ReasonDisabled", string(credential.ReasonDisabled), "disabled"},
		{"ReasonAccountDisabled", string(credential.ReasonAccountDisabled), "account-disabled"},
		{"ReasonMembershipSuspended", string(credential.ReasonMembershipSuspended), "membership-suspended"},
		{"ReasonKindMissing", string(credential.ReasonKindMissing), "kind-missing"},
		{"ReasonProviderMissing", string(credential.ReasonProviderMissing), "provider-missing"},
		{"ReasonTenantDisabled", string(credential.ReasonTenantDisabled), "tenant-disabled"},

		{"FlowCode", string(credential.FlowCode), "code"},
		{"FlowDevice", string(credential.FlowDevice), "device"},

		{"AuthPending", string(credential.AuthPending), "pending"},
		{"AuthCompleted", string(credential.AuthCompleted), "completed"},
		{"AuthFailed", string(credential.AuthFailed), "failed"},

		{"LoginAbsent", string(credential.LoginAbsent), "absent"},
		{"LoginUsable", string(credential.LoginUsable), "usable"},
		{"LoginDead", string(credential.LoginDead), "dead"},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", c.name, c.got, c.want)
		}
	}
}

// TestSentinelsAreDistinct checks that the nineteen sentinels are non-nil,
// carry the package prefix and distinct messages, and never match each other
// under errors.Is.
func TestSentinelsAreDistinct(t *testing.T) {
	sentinels := map[string]error{
		"ErrNotFound":          credential.ErrNotFound,
		"ErrInvalidUse":        credential.ErrInvalidUse,
		"ErrInvalidSpec":       credential.ErrInvalidSpec,
		"ErrNameTaken":         credential.ErrNameTaken,
		"ErrIDTaken":           credential.ErrIDTaken,
		"ErrUnknownKind":       credential.ErrUnknownKind,
		"ErrNotPermitted":      credential.ErrNotPermitted,
		"ErrUnavailable":       credential.ErrUnavailable,
		"ErrInUse":             credential.ErrInUse,
		"ErrQuotaExceeded":     credential.ErrQuotaExceeded,
		"ErrAccountChange":     credential.ErrAccountChange,
		"ErrUnsupported":       credential.ErrUnsupported,
		"ErrPending":           credential.ErrPending,
		"ErrAuthFailed":        credential.ErrAuthFailed,
		"ErrUpstream":          credential.ErrUpstream,
		"ErrAddressNotAllowed": credential.ErrAddressNotAllowed,
		"ErrUnknownKey":        credential.ErrUnknownKey,
		"ErrRejected":          credential.ErrRejected,
		"ErrBadParams":         credential.ErrBadParams,
	}
	if len(sentinels) != 19 {
		t.Fatalf("the table lists %d sentinels, want 19", len(sentinels))
	}

	messages := map[string]string{}
	for name, err := range sentinels {
		if err == nil {
			t.Errorf("%s is nil", name)
			continue
		}
		if !strings.HasPrefix(err.Error(), "credential: ") {
			t.Errorf("%s message %q does not start with %q", name, err.Error(), "credential: ")
		}
		if other, taken := messages[err.Error()]; taken {
			t.Errorf("%s and %s share the message %q", name, other, err.Error())
		}
		messages[err.Error()] = name
	}

	for aName, a := range sentinels {
		for bName, b := range sentinels {
			if aName != bName && errors.Is(a, b) {
				t.Errorf("errors.Is(%s, %s) is true", aName, bName)
			}
		}
	}
}

// TestEventNames checks the value of each of the six event type names.
func TestEventNames(t *testing.T) {
	cases := []struct {
		name string
		got  string
		want string
	}{
		{"EventCredentialChanged", credential.EventCredentialChanged, "credential.credential.changed"},
		{"EventCredentialInvalidated", credential.EventCredentialInvalidated, "credential.credential.invalidated"},
		{"EventCredentialExpiring", credential.EventCredentialExpiring, "credential.credential.expiring"},
		{"EventCredentialWithdrawn", credential.EventCredentialWithdrawn, "credential.credential.withdrawn"},
		{"EventRenewalFailed", credential.EventRenewalFailed, "credential.renewal.failed"},
		{"EventAccountChanged", credential.EventAccountChanged, "credential.account.changed"},
	}
	seen := map[string]string{}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", c.name, c.got, c.want)
		}
		if other, taken := seen[c.got]; taken {
			t.Errorf("%s and %s share the value %q", c.name, other, c.got)
		}
		seen[c.got] = c.name
	}
}

// TestEventPayloadFields checks the JSON field names each of the six payload
// structs encodes to, and that a Holder encodes as kind and id.
func TestEventPayloadFields(t *testing.T) {
	holders := []credential.Holder{{Kind: "sandbox", ID: "sb-1"}}
	deadline := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	cases := []struct {
		name    string
		payload any
		want    []string
	}{
		{
			"CredentialChanged",
			credential.CredentialChanged{CredentialID: "c1", Version: 3, Holders: holders},
			[]string{"credential_id", "holders", "version"},
		},
		{
			"CredentialInvalidated",
			credential.CredentialInvalidated{CredentialID: "c1", Reason: "rejected"},
			[]string{"credential_id", "reason"},
		},
		{
			"CredentialExpiring",
			credential.CredentialExpiring{CredentialID: "c1", Deadline: deadline},
			[]string{"credential_id", "deadline"},
		},
		{
			"CredentialWithdrawn",
			credential.CredentialWithdrawn{CredentialID: "c1", Reason: "disabled", Holders: holders},
			[]string{"credential_id", "holders", "reason"},
		},
		{
			"RenewalFailed",
			credential.RenewalFailed{CredentialID: "c1", Holders: holders},
			[]string{"credential_id", "holders"},
		},
		{
			"AccountChanged",
			credential.AccountChanged{CredentialID: "c1"},
			[]string{"credential_id"},
		},
	}
	for _, c := range cases {
		fields := jsonObject(t, c.payload)
		keys := make([]string, 0, len(fields))
		for k := range fields {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if !slices.Equal(keys, c.want) {
			t.Errorf("%s encodes the fields %v, want %v", c.name, keys, c.want)
		}
	}

	changed := jsonObject(t, credential.CredentialChanged{CredentialID: "c1", Version: 3, Holders: holders})
	list, ok := changed["holders"].([]any)
	if !ok || len(list) != 1 {
		t.Fatalf("holders encode as %v, want a list of one", changed["holders"])
	}
	holder, ok := list[0].(map[string]any)
	if !ok {
		t.Fatalf("a holder encodes as %T, want an object", list[0])
	}
	if len(holder) != 2 || holder["kind"] != "sandbox" || holder["id"] != "sb-1" {
		t.Errorf("a holder encodes as %v, want only kind and id", holder)
	}

	var back credential.CredentialChanged
	raw, err := json.Marshal(credential.CredentialChanged{CredentialID: "c1", Version: 3, Holders: holders})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back.CredentialID != "c1" || back.Version != 3 || !slices.Equal(back.Holders, holders) {
		t.Errorf("the payload does not round-trip: %+v", back)
	}
}

// TestNeverIdle checks that NeverIdle is the duration -1 that HoldOptions
// uses to mean never idle.
func TestNeverIdle(t *testing.T) {
	if credential.NeverIdle != -1 {
		t.Errorf("NeverIdle = %d, want -1", credential.NeverIdle)
	}
	if credential.NeverIdle != time.Duration(-1) {
		t.Errorf("NeverIdle is not a time.Duration of -1")
	}
}

func jsonObject(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal %T: %v", v, err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal %s: %v", raw, err)
	}
	return out
}
