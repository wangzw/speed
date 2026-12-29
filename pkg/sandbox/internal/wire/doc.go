// Package wire is the internal calling convention between sandbox.manager and the supervisor
// program it starts inside a sandbox: the invocation arguments, the frames the two sides exchange
// over the supervisor's standard input and output, and the record directory the supervisor keeps.
//
// The package is not part of the sandbox API. It imports no other package of this module, so the
// manager and the supervisor depend on it and never on each other; apart from the files whose
// names end in _linux.go it builds on every platform.
package wire
