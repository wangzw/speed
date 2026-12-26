package admin

import (
	"embed"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/i18n"
)

//go:embed locales/*.json
var localesFS embed.FS

var messageCatalog = i18n.Catalog{FS: localesFS, Pattern: "locales/*.json"}

// generalOutcomes are the outcomes this module declares for every writer.
var generalOutcomes = []audit.OutcomeTerm{
	{Name: audit.OutcomeSuccess, TitleKey: "audit.admin.outcome.success", Kind: audit.OutcomeKindSuccess, Aliases: []string{"ok"}},
	{Name: audit.OutcomeFailed, TitleKey: "audit.admin.outcome.failed", Kind: audit.OutcomeKindFailure, Aliases: []string{"failure"}},
	{Name: "denied", TitleKey: "audit.admin.outcome.denied", Kind: audit.OutcomeKindFailure},
	{Name: "refused", TitleKey: "audit.admin.outcome.refused", Kind: audit.OutcomeKindFailure},
	{Name: "throttled", TitleKey: "audit.admin.outcome.throttled", Kind: audit.OutcomeKindFailure},
}
