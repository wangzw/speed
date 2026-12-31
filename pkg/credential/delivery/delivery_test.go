package delivery_test

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
)

// TestSentinelsAreDistinct checks that the six sentinels carry the package
// prefix and distinct messages, never match each other under errors.Is and
// never match a sentinel of package credential.
func TestSentinelsAreDistinct(t *testing.T) {
	sentinels := map[string]error{
		"ErrInvalidPlan": delivery.ErrInvalidPlan,
		"ErrUnsupported": delivery.ErrUnsupported,
		"ErrNotFound":    delivery.ErrNotFound,
		"ErrNotRunning":  delivery.ErrNotRunning,
		"ErrBusy":        delivery.ErrBusy,
		"ErrGone":        delivery.ErrGone,
	}
	root := []error{
		credential.ErrNotFound, credential.ErrInvalidUse, credential.ErrInvalidSpec,
		credential.ErrNameTaken, credential.ErrUnknownKind, credential.ErrNotPermitted,
		credential.ErrUnavailable, credential.ErrInUse, credential.ErrQuotaExceeded,
		credential.ErrAccountChange, credential.ErrUnsupported, credential.ErrPending,
		credential.ErrAuthFailed, credential.ErrUpstream, credential.ErrAddressNotAllowed,
		credential.ErrUnknownKey, credential.ErrRejected, credential.ErrBadParams,
	}
	messages := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(sentinels)) {
		err := sentinels[name]
		if err == nil {
			t.Fatalf("%s is nil", name)
		}
		msg := err.Error()
		if !strings.HasPrefix(msg, "delivery: ") {
			t.Errorf("%s = %q, want the prefix %q", name, msg, "delivery: ")
		}
		if other, dup := messages[msg]; dup {
			t.Errorf("%s and %s share the message %q", name, other, msg)
		}
		messages[msg] = name
		for otherName, other := range sentinels {
			if otherName != name && errors.Is(err, other) {
				t.Errorf("errors.Is(%s, %s) = true", name, otherName)
			}
		}
		for _, r := range root {
			if errors.Is(err, r) || errors.Is(r, err) {
				t.Errorf("%s matches %v", name, r)
			}
		}
	}
}

// TestEventNames checks the values of the two event type names.
func TestEventNames(t *testing.T) {
	if got, want := delivery.EventPlanApplied, "credential.plan.applied"; got != want {
		t.Errorf("EventPlanApplied = %q, want %q", got, want)
	}
	if got, want := delivery.EventDeliveryFailed, "credential.delivery.failed"; got != want {
		t.Errorf("EventDeliveryFailed = %q, want %q", got, want)
	}
}

// TestDeliveryFailedPayload checks the JSON keys of the DeliveryFailed
// payload.
func TestDeliveryFailedPayload(t *testing.T) {
	b, err := json.Marshal(delivery.DeliveryFailed{Kind: "sandbox", EnvironmentID: "env-1", Path: "/home/u/.netrc"})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"kind": "sandbox", "environment_id": "env-1", "path": "/home/u/.netrc"}
	if !maps.Equal(got, want) {
		t.Errorf("payload = %s, want the keys and values %v", b, want)
	}
}
