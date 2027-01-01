package invite

import (
	"encoding/json"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/settings"
)

// TestTheSettingsDeclareTheirTexts checks that the module declares one message
// catalog whose two locale files carry the same keys with non-empty text, and
// that every setting names a title and a description key present in both.
func TestTheSettingsDeclareTheirTexts(t *testing.T) {
	var catalogs []i18n.Catalog
	for _, res := range Module().Resources {
		if c, ok := res.(i18n.Catalog); ok {
			catalogs = append(catalogs, c)
		}
	}
	if len(catalogs) != 1 {
		t.Fatalf("the module declares %d i18n.Catalog resource(s), want exactly 1", len(catalogs))
	}
	catalog := catalogs[0]
	if catalog.FS == nil || catalog.Pattern != "locales/*.json" {
		t.Fatalf("the catalog is %+v, want a locales/*.json pattern over an embedded filesystem", catalog)
	}
	en := localeKeys(t, catalog.FS, "locales/en-US.json")
	zh := localeKeys(t, catalog.FS, "locales/zh-CN.json")
	if len(en) == 0 {
		t.Fatal("the English catalog is empty")
	}
	for key := range en {
		if _, ok := zh[key]; !ok {
			t.Errorf("the key %q is in the English catalog but not the Chinese one", key)
		}
	}
	for key := range zh {
		if _, ok := en[key]; !ok {
			t.Errorf("the key %q is in the Chinese catalog but not the English one", key)
		}
	}
	for locale, entries := range map[string]map[string]string{"en-US": en, "zh-CN": zh} {
		for key, text := range entries {
			if strings.TrimSpace(text) == "" {
				t.Errorf("the %s catalog carries %q with no text behind it", locale, key)
			}
		}
	}

	items := settingsSchema().Items
	if len(items) != 8 {
		t.Fatalf("the module declares %d settings, want 8", len(items))
	}
	for name, item := range items {
		full := ConfigNamespace + "." + name
		if item.TitleKey != full+".title" {
			t.Errorf("%s has title key %q, want %q", full, item.TitleKey, full+".title")
		}
		if item.DescriptionKey != full+".description" {
			t.Errorf("%s has description key %q, want %q", full, item.DescriptionKey, full+".description")
		}
		keys := []string{item.TitleKey, item.DescriptionKey}
		switch name {
		case issueWindowItem, probeWindowItem:
			if kind := item.Domain.Kind(); kind != settings.RuleText {
				t.Errorf("%s domain kind = %q, want %q", full, kind, settings.RuleText)
			}
			if item.RuleKey != full+".rule" {
				t.Errorf("%s has rule key %q, want %q", full, item.RuleKey, full+".rule")
			}
		default:
			if item.RuleKey != "" {
				t.Errorf("%s has rule key %q, want none", full, item.RuleKey)
			}
		}
		if item.RuleKey != "" {
			keys = append(keys, item.RuleKey)
		}
		for _, key := range keys {
			if _, ok := en[key]; !ok {
				t.Errorf("the English catalog carries no %q", key)
			}
			if _, ok := zh[key]; !ok {
				t.Errorf("the Chinese catalog carries no %q", key)
			}
		}
		if item.Control != settings.ControlNone || len(item.Options) != 0 {
			t.Errorf("%s declares a control or options and is not a switch setting", full)
		}
	}
}

// TestTheWindowRuleTextNamesItsLowerBound pins the 1 second the window rule
// texts spell out, and declares the other items structurally.
func TestTheWindowRuleTextNamesItsLowerBound(t *testing.T) {
	if !windowInDomain(time.Second) || windowInDomain(time.Second-1) {
		t.Errorf("the window domain admits 1s = %v and 1s-1ns = %v, want true and false",
			windowInDomain(time.Second), windowInDomain(time.Second-1))
	}
	items := settingsSchema().Items
	for _, name := range []string{issueAddressItem, issueIssuerItem, issueGlobalItem, probeTokenItem, probeClientItem} {
		domain := items[name].Domain
		if kind := domain.Kind(); kind != settings.RuleIntegersAtLeast {
			t.Errorf("%s domain kind = %q, want %q", name, kind, settings.RuleIntegersAtLeast)
			continue
		}
		if lo, hi := domain.Bounds(); lo != 1 || hi != nil {
			t.Errorf("%s bounds = %v and %v, want 1 and none", name, lo, hi)
		}
	}
	domain := items[ttlItem].Domain
	if kind := domain.Kind(); kind != settings.RuleDurationsBetween {
		t.Fatalf("ttl domain kind = %q, want %q", kind, settings.RuleDurationsBetween)
	}
	if lo, hi := domain.Bounds(); lo != minTTL || hi != maxTTL {
		t.Errorf("ttl bounds = %v and %v, want %v and %v", lo, hi, minTTL, maxTTL)
	}
}

func localeKeys(t *testing.T, fsys fs.FS, name string) map[string]string {
	t.Helper()
	raw, err := fs.ReadFile(fsys, name)
	if err != nil {
		t.Fatalf("reading %q: %v", name, err)
	}
	entries := map[string]string{}
	if err := json.Unmarshal(raw, &entries); err != nil {
		t.Fatalf("decoding %q: %v", name, err)
	}
	return entries
}
