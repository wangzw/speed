package notification_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	i18ncatalog "github.com/vislake/speed/pkg/i18n/catalog"
	"github.com/vislake/speed/pkg/notification"
	"github.com/vislake/speed/pkg/notification/inbox"
	"github.com/vislake/speed/pkg/notification/preferences"
)

// TestTheInboxAndPreferencesCatalogsMergeUnderOneEngine holds that the inbox
// and preferences catalogs merge into one i18n index.
func TestTheInboxAndPreferencesCatalogsMergeUnderOneEngine(t *testing.T) {
	inboxModule, preferencesModule := inbox.Module(), preferences.Module()
	// Both modules read their own section of one configuration document, and so
	// does the engine; the document itself names nothing, because every item all
	// three carry a default for.
	reader := authntest.ConfigReaderAll(t, `{}`, inboxModule, preferencesModule, i18ncatalog.Module())

	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(reader, config.ModuleName)
	reg.Register(i18ncatalog.Module())
	reg.Register(inboxModule)
	reg.Register(preferencesModule)

	err := reg.Drive(t.Context(), core.Drive{
		Depth:        core.StagePrepare,
		Participants: []string{i18ncatalog.ModuleName, inbox.ModuleName, preferences.ModuleName},
	})
	if errors.Is(err, i18ncatalog.ErrDuplicateKey) {
		t.Fatalf("the engine refused the two modules' catalogs as a collision: %v", err)
	}
	if err != nil {
		t.Fatalf("driving the inbox, the preferences module and the engine to prepare failed: %v", err)
	}
}

// TestValidateTypeSpecRefusesANegativeInboxTTL checks that a type declaration
// with a negative in-app lifetime is refused and one with zero or a positive
// lifetime is accepted, including when its default channels lack in-app.
func TestValidateTypeSpecRefusesANegativeInboxTTL(t *testing.T) {
	spec := notification.TypeSpec{
		Key:             "billing.invoice_paid",
		DefaultChannels: []notification.Channel{notification.ChannelInApp},
		Unsubscribable:  true,
	}
	for _, ttl := range []time.Duration{0, time.Hour} {
		spec.InboxTTL = ttl
		if err := notification.ValidateTypeSpec(spec); err != nil {
			t.Errorf("ValidateTypeSpec with InboxTTL %s returned %v, want nil", ttl, err)
		}
	}
	emailOnly := spec
	emailOnly.DefaultChannels = []notification.Channel{notification.ChannelEmail}
	emailOnly.InboxTTL = time.Hour
	if err := notification.ValidateTypeSpec(emailOnly); err != nil {
		t.Errorf("ValidateTypeSpec refused an InboxTTL on a type without the in-app default channel: %v", err)
	}
	spec.InboxTTL = -time.Second
	err := notification.ValidateTypeSpec(spec)
	if err == nil {
		t.Fatal("ValidateTypeSpec accepted a negative InboxTTL")
	}
	if !strings.Contains(err.Error(), "InboxTTL") {
		t.Errorf("the refusal does not name InboxTTL: %v", err)
	}
}

// TestValidateTypeSpecRefusesASubMillisecondInboxTTL checks that a positive
// in-app lifetime below one millisecond is refused naming InboxTTL, while one
// millisecond is accepted.
func TestValidateTypeSpecRefusesASubMillisecondInboxTTL(t *testing.T) {
	spec := notification.TypeSpec{
		Key:             "billing.invoice_paid",
		DefaultChannels: []notification.Channel{notification.ChannelInApp},
	}
	for _, ttl := range []time.Duration{time.Nanosecond, 500 * time.Microsecond} {
		spec.InboxTTL = ttl
		err := notification.ValidateTypeSpec(spec)
		if err == nil {
			t.Errorf("ValidateTypeSpec accepted InboxTTL %s, want a refusal", ttl)
			continue
		}
		if !strings.Contains(err.Error(), "InboxTTL") {
			t.Errorf("the refusal for InboxTTL %s does not name InboxTTL: %v", ttl, err)
		}
	}
	spec.InboxTTL = time.Millisecond
	if err := notification.ValidateTypeSpec(spec); err != nil {
		t.Errorf("ValidateTypeSpec refused InboxTTL %s, want it accepted: %v", time.Millisecond, err)
	}
}
