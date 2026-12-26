package tenantadmin

import (
	"reflect"
	"testing"

	"github.com/vislake/speed/pkg/audit"
)

// The descriptor declares exactly the two actions this module writes, under the
// same title keys settings.admin declares for them.
func TestDescriptorDeclaresTheSettingsWriteVocabulary(t *testing.T) {
	var vocabularies []audit.Vocabulary
	for _, r := range Module().Resources {
		if v, ok := r.(audit.Vocabulary); ok {
			vocabularies = append(vocabularies, v)
		}
	}
	if len(vocabularies) != 1 {
		t.Fatalf("descriptor carries %d vocabularies, want 1", len(vocabularies))
	}
	want := []audit.ActionTerm{
		{Name: actionSet, TitleKey: "settings.set.title"},
		{Name: actionDelete, TitleKey: "settings.delete.title"},
	}
	if !reflect.DeepEqual(vocabularies[0].Actions, want) {
		t.Fatalf("actions = %+v, want %+v", vocabularies[0].Actions, want)
	}
	if len(vocabularies[0].Outcomes) != 0 {
		t.Fatalf("outcomes = %+v, want none", vocabularies[0].Outcomes)
	}
}
