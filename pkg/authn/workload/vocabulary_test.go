package workload

import (
	"encoding/json"
	"io/fs"
	"reflect"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/i18n"
)

// TestDescriptorDeclaresTheWorkloadExchangeVocabulary checks that the descriptor declares the
// exchange action and its four outcomes, and that the catalog carries the titles this package owns
// in zh-CN and en-US while the shared issuer key stays out of it.
func TestDescriptorDeclaresTheWorkloadExchangeVocabulary(t *testing.T) {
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
		{Name: actionExchange, TitleKey: "authn.workload.exchange.title"},
	}
	if !reflect.DeepEqual(vocabularies[0].Actions, wantActions) {
		t.Fatalf("actions = %+v, want %+v", vocabularies[0].Actions, wantActions)
	}
	wantOutcomes := []audit.OutcomeTerm{
		{Name: outcomeIssuer, TitleKey: "authn.sso.outcome.issuer", Kind: audit.OutcomeKindFailure},
		{Name: outcomeToken, TitleKey: "authn.workload.outcome.token", Kind: audit.OutcomeKindFailure},
		{Name: outcomeRejected, TitleKey: "authn.workload.outcome.rejected", Kind: audit.OutcomeKindFailure},
		{Name: outcomeAccount, TitleKey: "authn.workload.outcome.account", Kind: audit.OutcomeKindFailure},
	}
	if !reflect.DeepEqual(vocabularies[0].Outcomes, wantOutcomes) {
		t.Fatalf("outcomes = %+v, want %+v", vocabularies[0].Outcomes, wantOutcomes)
	}
	if len(catalogs) != 1 {
		t.Fatalf("descriptor carries %d catalogs, want 1", len(catalogs))
	}
	owned := []string{
		"authn.workload.exchange.title",
		"authn.workload.outcome.token",
		"authn.workload.outcome.rejected",
		"authn.workload.outcome.account",
	}
	for _, locale := range []string{"zh-CN", "en-US"} {
		raw, err := fs.ReadFile(catalogs[0].FS, "locales/"+locale+".json")
		if err != nil {
			t.Fatalf("%s: %v", locale, err)
		}
		var messages map[string]string
		if err := json.Unmarshal(raw, &messages); err != nil {
			t.Fatalf("%s: %v", locale, err)
		}
		for _, key := range owned {
			if messages[key] == "" {
				t.Errorf("%s catalog lacks %q", locale, key)
			}
		}
		if _, ok := messages["authn.sso.outcome.issuer"]; ok {
			t.Errorf("%s catalog carries %q, whose title belongs to authn.sso", locale, "authn.sso.outcome.issuer")
		}
	}
}
