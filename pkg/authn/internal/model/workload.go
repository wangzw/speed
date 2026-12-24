package model

// Workload is what a verified identity token states: the issuer that signed it,
// its subject, and its full claim set, iss, sub and aud included.
type Workload struct {
	Issuer  string
	Subject string
	Claims  map[string]any
}

// WorkloadGrant is the host's decision about one workload: the account it acts
// as and the facts bound to the access.
type WorkloadGrant struct {
	Account    AccountID
	Attributes map[string]string // bound to this access; keys carry no prefix
}
