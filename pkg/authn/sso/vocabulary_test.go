package sso

import (
	"reflect"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/i18n"
)

// TestDescriptorDeclaresTheSSORejectVocabulary checks that the descriptor
// declares authn.sso.reject and the eight rejection outcomes under
// authn.sso's keys, with one catalog carrying their titles in zh-CN and
// en-US. The package also writes authn.settings.relaxed with the outcome
// relaxed; authn.account declares them, not this package.
func TestDescriptorDeclaresTheSSORejectVocabulary(t *testing.T) {
	var vocabularies []audit.Vocabulary
	var catalogs []i18n.Catalog
	for _, r := range Module().Resources {
		switch v := r.(type) {
		case audit.Vocabulary:
			vocabularies = append(vocabularies, v)
		case i18n.Catalog:
			catalogs = append(catalogs, v)
		}
	}
	if len(vocabularies) != 1 {
		t.Fatalf("descriptor carries %d vocabularies, want 1", len(vocabularies))
	}
	wantActions := []audit.ActionTerm{
		{Name: "authn.sso.reject", TitleKey: "authn.sso.reject.title"},
	}
	if !reflect.DeepEqual(vocabularies[0].Actions, wantActions) {
		t.Fatalf("actions = %+v, want %+v", vocabularies[0].Actions, wantActions)
	}
	wantOutcomes := []audit.OutcomeTerm{
		{Name: "signature", TitleKey: "authn.sso.outcome.signature", Kind: audit.OutcomeKindFailure},
		{Name: "audience", TitleKey: "authn.sso.outcome.audience", Kind: audit.OutcomeKindFailure},
		{Name: "time", TitleKey: "authn.sso.outcome.time", Kind: audit.OutcomeKindFailure},
		{Name: "replay", TitleKey: "authn.sso.outcome.replay", Kind: audit.OutcomeKindFailure},
		{Name: "in-response-to", TitleKey: "authn.sso.outcome.in-response-to", Kind: audit.OutcomeKindFailure},
		{Name: "issuer", TitleKey: "authn.sso.outcome.issuer", Kind: audit.OutcomeKindFailure},
		{Name: "destination", TitleKey: "authn.sso.outcome.destination", Kind: audit.OutcomeKindFailure},
		{Name: "other", TitleKey: "authn.sso.outcome.other", Kind: audit.OutcomeKindFailure},
	}
	if !reflect.DeepEqual(vocabularies[0].Outcomes, wantOutcomes) {
		t.Fatalf("outcomes = %+v, want %+v", vocabularies[0].Outcomes, wantOutcomes)
	}
	if len(catalogs) != 1 {
		t.Fatalf("descriptor carries %d catalogs, want 1", len(catalogs))
	}
	titles := []string{"authn.sso.reject.title"}
	for _, o := range wantOutcomes {
		titles = append(titles, o.TitleKey)
	}
	for _, locale := range []string{"zh-CN", "en-US"} {
		messages := localeKeys(t, catalogs[0].FS, "locales/"+locale+".json")
		for _, key := range titles {
			if messages[key] == "" {
				t.Errorf("%s catalog lacks %q", locale, key)
			}
		}
	}
}
