package saml

import (
	"reflect"
	"testing"

	"github.com/vislake/speed/pkg/audit"
)

// TestDescriptorDeclaresTheSSORejectVocabulary checks that the descriptor
// declares authn.sso.reject and the eight outcomes this method writes under
// the keys authn.sso declares; accepted is a metric outcome only.
func TestDescriptorDeclaresTheSSORejectVocabulary(t *testing.T) {
	var vocabularies []audit.Vocabulary
	for _, r := range Module().Resources {
		if v, ok := r.(audit.Vocabulary); ok {
			vocabularies = append(vocabularies, v)
		}
	}
	if len(vocabularies) != 1 {
		t.Fatalf("descriptor carries %d vocabularies, want 1", len(vocabularies))
	}
	wantActions := []audit.ActionTerm{
		{Name: actionSSOReject, TitleKey: "authn.sso.reject.title"},
	}
	if !reflect.DeepEqual(vocabularies[0].Actions, wantActions) {
		t.Fatalf("actions = %+v, want %+v", vocabularies[0].Actions, wantActions)
	}
	wantOutcomes := []audit.OutcomeTerm{
		{Name: outcomeSignature, TitleKey: "authn.sso.outcome.signature", Kind: audit.OutcomeKindFailure},
		{Name: outcomeAudience, TitleKey: "authn.sso.outcome.audience", Kind: audit.OutcomeKindFailure},
		{Name: outcomeTime, TitleKey: "authn.sso.outcome.time", Kind: audit.OutcomeKindFailure},
		{Name: outcomeReplay, TitleKey: "authn.sso.outcome.replay", Kind: audit.OutcomeKindFailure},
		{Name: outcomeInResponse, TitleKey: "authn.sso.outcome.in-response-to", Kind: audit.OutcomeKindFailure},
		{Name: outcomeIssuer, TitleKey: "authn.sso.outcome.issuer", Kind: audit.OutcomeKindFailure},
		{Name: outcomeDestination, TitleKey: "authn.sso.outcome.destination", Kind: audit.OutcomeKindFailure},
		{Name: outcomeOther, TitleKey: "authn.sso.outcome.other", Kind: audit.OutcomeKindFailure},
	}
	if !reflect.DeepEqual(vocabularies[0].Outcomes, wantOutcomes) {
		t.Fatalf("outcomes = %+v, want %+v", vocabularies[0].Outcomes, wantOutcomes)
	}
}
