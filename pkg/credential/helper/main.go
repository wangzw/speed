// Command helper is the program a tool in a delivery environment runs to ask the platform for a
// credential, or with the first argument "serve" to answer SSH agent requests. The two modes and
// how the deployer builds the program are in
// docs/design/modules/credential/design-credential-delivery.md.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
)

// The exit codes the helper ends with when the platform did not answer the call itself.
const (
	// exitFailure: the call failed for a reason a retry does not cure.
	exitFailure = 1
	// exitUnreachable: the channel to the platform stayed down for the whole retry period.
	exitUnreachable = 75
)

// confSuffix is appended to the executable's path to get the configuration file's path.
const confSuffix = ".conf"

// invocation is what a mode is called with.
type invocation struct {
	// ConfPath is the path of the configuration file beside the executable.
	ConfPath string
	Stdin    io.Reader
	Stdout   io.Writer
	Stderr   io.Writer
}

// handler runs one mode with the arguments it was given and returns the program's exit code.
type handler func(ctx context.Context, args []string, inv invocation) int

func main() {
	conf, err := confPath(os.Executable)
	if err != nil {
		complain(os.Stderr, "credential helper: cannot locate the executable: %v\n", err)
		os.Exit(exitFailure)
	}
	os.Exit(run(context.Background(), os.Args[1:], invocation{
		ConfPath: conf,
		Stdin:    os.Stdin,
		Stdout:   os.Stdout,
		Stderr:   os.Stderr,
	}, fetchMain, serveMain))
}

// confPath returns the path of the configuration file, which is the executable's path followed by
// ".conf". It returns the error executable returns.
func confPath(executable func() (string, error)) (string, error) {
	exe, err := executable()
	if err != nil {
		return "", err
	}
	return exe + confSuffix, nil
}

// run calls serve with the arguments after the first one when the first argument is "serve", and
// fetch with all the arguments otherwise, and returns the exit code of the one it called.
func run(ctx context.Context, args []string, inv invocation, fetch, serve handler) int {
	if len(args) > 0 && args[0] == "serve" {
		return serve(ctx, args[1:], inv)
	}
	return fetch(ctx, args, inv)
}

// complain writes one line to w; a failed write has nowhere to be reported.
func complain(w io.Writer, format string, a ...any) {
	_, _ = fmt.Fprintf(w, format, a...)
}
