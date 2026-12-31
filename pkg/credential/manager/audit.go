package manager

import "github.com/vislake/speed/pkg/audit"

// vocabulary declares the six audit actions this module writes. It declares no
// outcome: the rows carry audit.OutcomeSuccess or audit.OutcomeFailed, which
// audit.admin declares for every module.
func vocabulary() audit.Vocabulary {
	actions := []string{
		auditValueIssued,
		auditValueRenewed,
		auditDirectoryRefreshed,
		auditInvalidated,
		auditRemoved,
		auditSignatureMade,
	}
	terms := make([]audit.ActionTerm, 0, len(actions))
	for _, action := range actions {
		terms = append(terms, audit.ActionTerm{Name: action, TitleKey: action + ".title"})
	}
	return audit.Vocabulary{Actions: terms}
}
