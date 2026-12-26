package serviceaccount

import (
	"reflect"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/i18n"
)

// TestDescriptorDeclaresTheServiceAccountAuditVocabulary checks that the
// descriptor names the seven actions and two exchange outcomes this module
// writes and that its catalog carries the five titles this module owns.
func TestDescriptorDeclaresTheServiceAccountAuditVocabulary(t *testing.T) {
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
		{Name: actionAccountCreate, TitleKey: "authn.account.create.title"},
		{Name: actionAccountUpdate, TitleKey: "authn.account.update.title"},
		{Name: actionAccountDisable, TitleKey: "authn.account.disable.title"},
		{Name: actionAccountDelete, TitleKey: "authn.account.delete.title"},
		{Name: actionSecretCreate, TitleKey: "authn.secret.create.title"},
		{Name: actionSecretRevoke, TitleKey: "authn.secret.revoke.title"},
		{Name: actionSecretExchange, TitleKey: "authn.secret.exchange.title"},
	}
	if !reflect.DeepEqual(vocabularies[0].Actions, wantActions) {
		t.Fatalf("actions = %+v, want %+v", vocabularies[0].Actions, wantActions)
	}
	wantOutcomes := []audit.OutcomeTerm{
		{Name: exchangeOutcomeInvalid, TitleKey: "authn.serviceaccount.outcome.invalid", Kind: audit.OutcomeKindFailure},
		{Name: exchangeOutcomeRevoked, TitleKey: "authn.serviceaccount.outcome.revoked", Kind: audit.OutcomeKindFailure},
	}
	if !reflect.DeepEqual(vocabularies[0].Outcomes, wantOutcomes) {
		t.Fatalf("outcomes = %+v, want %+v", vocabularies[0].Outcomes, wantOutcomes)
	}
	if len(catalogs) != 1 {
		t.Fatalf("descriptor carries %d catalogs, want 1", len(catalogs))
	}
	owned := []string{
		"authn.secret.create.title",
		"authn.secret.revoke.title",
		"authn.secret.exchange.title",
		"authn.serviceaccount.outcome.invalid",
		"authn.serviceaccount.outcome.revoked",
	}
	shared := []string{
		"authn.account.create.title",
		"authn.account.update.title",
		"authn.account.disable.title",
		"authn.account.delete.title",
	}
	for _, locale := range []string{"zh-CN", "en-US"} {
		messages := localeKeys(t, catalogs[0].FS, "locales/"+locale+".json")
		for _, key := range owned {
			if messages[key] == "" {
				t.Errorf("%s catalog lacks %q", locale, key)
			}
		}
		for _, key := range shared {
			if _, ok := messages[key]; ok {
				t.Errorf("%s catalog carries %q, whose text lives in authn.admin", locale, key)
			}
		}
	}
}
