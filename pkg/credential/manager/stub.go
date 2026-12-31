package manager

import "errors"

// errNotImplemented is what every placeholder returns. It wraps no sentinel of
// the root package.
var errNotImplemented = errors.New("credential.manager: not implemented")
