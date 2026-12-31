package delivery

import "errors"

// errNotImplemented is what every placeholder returns. It wraps no sentinel of
// this package or of package credential.
var errNotImplemented = errors.New("credential.delivery: not implemented")
