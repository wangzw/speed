package journal

import (
	"embed"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/i18n"
)

//go:embed locales/*.json
var localesFS embed.FS

var messageCatalog = i18n.Catalog{FS: localesFS, Pattern: "locales/*.json"}

// vocabulary declares the actions statement rows carry.
func vocabulary() audit.Vocabulary {
	return audit.Vocabulary{Actions: []audit.ActionTerm{
		{Name: actionCreate, TitleKey: actionCreate + ".title", Aliases: []string{"create"}},
		{Name: actionUpdate, TitleKey: actionUpdate + ".title", Aliases: []string{"update"}},
		{Name: actionDelete, TitleKey: actionDelete + ".title", Aliases: []string{"delete"}},
	}}
}
