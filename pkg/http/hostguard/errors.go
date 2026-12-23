package hostguard

import "errors"

// ErrInvalidPolicy reports a guard policy the module refuses: an empty allow-hosts with
// reject-origin off, a key no field takes, an invalid allow-hosts entry, or an unavailable
// local hostname.
var ErrInvalidPolicy = errors.New("http.hostguard: the guard policy is invalid")
