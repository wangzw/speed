//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// The exit codes dispatch answers itself. They differ from each other and stay below 126, which
// a command's own exit code may use, and below 128, which a death by signal uses.
const (
	// exitVersionMismatch: the first argument is not wire.Version.
	exitVersionMismatch = 64
	// exitUnknownSubcommand: the subcommand is not one of the twelve, or has no handler registered.
	exitUnknownSubcommand = 65
	// exitBadArguments: the arguments do not fit the subcommand.
	exitBadArguments = 66
)

// invocation is what a handler is called with.
type invocation struct {
	// Root is the record directory: wire.RecordDir in production, a temporary directory in a test.
	Root string
	// CommandID is empty for a subcommand that takes none.
	CommandID string
	Stdin     io.Reader
	Stdout    io.Writer
	Stderr    io.Writer
}

// handler runs one subcommand and returns the program's exit code.
type handler func(ctx context.Context, inv invocation) int

// handlerTable maps subcommands to handlers. The program uses one global table; a test builds its
// own, so it never registers a stand-in that would collide with a real handler's init.
type handlerTable map[wire.Subcommand]handler

// handlers is the global table the subcommand files fill in their init functions.
var handlers = handlerTable{}

// register adds h as the handler of sub in the global table. It panics when sub is not one of the
// twelve subcommands or already has a handler.
func register(sub wire.Subcommand, h handler) { handlers.add(sub, h) }

// registered reports whether sub has a handler in the global table.
func registered(sub wire.Subcommand) bool { return handlers.has(sub) }

// dispatch parses args (the arguments after the program's path), checks the version, finds the
// handler in the global table and returns its exit code, or one of the three exit codes above
// after writing one line to inv.Stderr. The line holds only the version and subcommand arguments,
// never the command ID or any request content.
func dispatch(ctx context.Context, args []string, inv invocation) int {
	return handlers.dispatch(ctx, args, inv)
}

func (t handlerTable) add(sub wire.Subcommand, h handler) {
	if h == nil {
		panic(fmt.Sprintf("supervisor: nil handler for subcommand %q", sub))
	}
	if _, _, err := wire.ParseArgs(wire.Args(sub, "x")); err != nil {
		panic(fmt.Sprintf("supervisor: %q is not a subcommand", sub))
	}
	if _, dup := t[sub]; dup {
		panic(fmt.Sprintf("supervisor: subcommand %q registered twice", sub))
	}
	t[sub] = h
}

func (t handlerTable) has(sub wire.Subcommand) bool {
	return t[sub] != nil
}

func (t handlerTable) dispatch(ctx context.Context, args []string, inv invocation) int {
	sub, id, err := wire.ParseArgs(args)
	subArg := ""
	switch {
	case len(args) > 0 && args[0] == string(wire.SubIdle):
		subArg = string(wire.SubIdle)
	case len(args) > 1:
		subArg = args[1]
	}
	switch {
	case errors.Is(err, wire.ErrVersionMismatch):
		version := ""
		if len(args) > 0 {
			version = args[0]
		}
		complain(inv.Stderr, "supervisor: unsupported version %q\n", version)
		return exitVersionMismatch
	case errors.Is(err, wire.ErrUnknownSubcommand):
		complain(inv.Stderr, "supervisor: unknown subcommand %q\n", subArg)
		return exitUnknownSubcommand
	case err != nil:
		if subArg != "" {
			complain(inv.Stderr, "supervisor: bad arguments for subcommand %q\n", subArg)
		} else {
			complain(inv.Stderr, "supervisor: missing subcommand\n")
		}
		return exitBadArguments
	}
	h := t[sub]
	if h == nil {
		complain(inv.Stderr, "supervisor: unknown subcommand %q\n", sub)
		return exitUnknownSubcommand
	}
	inv.CommandID = id
	return h(ctx, inv)
}

// complain writes one line to w; a failed write has nowhere to be reported.
func complain(w io.Writer, format string, a ...any) {
	_, _ = fmt.Fprintf(w, format, a...)
}
