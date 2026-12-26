package audit

// Vocabulary is the audit vocabulary one module declares: the action names it
// writes into audit rows and the outcome names it defines for itself. A module
// puts it in its descriptor's Resources; the retrieval side takes the available
// set and merges it.
type Vocabulary struct {
	Actions  []ActionTerm
	Outcomes []OutcomeTerm
}

// ActionTerm is one action name.
type ActionTerm struct {
	// Name is the namespaced action name, such as authn.login.
	Name string

	// TitleKey is the message key of the readable name, conventionally
	// <action name>.title.
	TitleKey string

	// Aliases are spellings the same action was written under earlier.
	Aliases []string
}

// OutcomeTerm is one outcome name.
type OutcomeTerm struct {
	// Name is the outcome name, such as success.
	Name string

	// TitleKey is the message key of the readable name, conventionally
	// <declaring module name>.outcome.<outcome name>.
	TitleKey string

	// Kind classifies the outcome.
	Kind OutcomeKind

	// Aliases are spellings the same outcome was written under earlier.
	Aliases []string
}

// OutcomeKind classifies an outcome. The set is closed.
type OutcomeKind string

const (
	// OutcomeKindSuccess marks an outcome in which the action was done.
	OutcomeKindSuccess OutcomeKind = "success"
	// OutcomeKindFailure marks an outcome in which the action was not done:
	// failed, denied, refused, throttled.
	OutcomeKindFailure OutcomeKind = "failure"
	// OutcomeKindOther marks an outcome that is neither done nor not done,
	// such as an attempt or a detection.
	OutcomeKindOther OutcomeKind = "other"
)

// The spellings of the two general outcomes.
const (
	OutcomeSuccess = "success"
	OutcomeFailed  = "failed"
)
