package wire

import (
	"errors"
	"fmt"
)

// Version is the calling convention's version, the first argument of every subcommand but idle.
const Version = "1"

// Subcommand names what the supervisor program is asked to do.
type Subcommand string

// The subcommands. SubIdle is the program run as a sandbox's idle process.
const (
	SubRun        Subcommand = "run"
	SubInput      Subcommand = "input"
	SubResize     Subcommand = "resize"
	SubCancel     Subcommand = "cancel"
	SubStatus     Subcommand = "status"
	SubOutput     Subcommand = "output"
	SubDiscard    Subcommand = "discard"
	SubReadFile   Subcommand = "read-file"
	SubWriteFile  Subcommand = "write-file"
	SubRemoveFile Subcommand = "remove-file"
	SubServeCalls Subcommand = "serve-calls"
	SubIdle       Subcommand = "idle"
)

// maxCommandIDLen is the longest command ID: a file name's limit, since the ID names a directory
// under the record directory's commands directory.
const maxCommandIDLen = 255

// ParseArgs reports a malformed argument list through one of three sentinels, so a dispatcher
// can choose its exit code from errors.Is.
var (
	// ErrVersionMismatch is returned when the first argument is not Version.
	ErrVersionMismatch = errors.New("wire: unsupported calling convention version")
	// ErrUnknownSubcommand is returned when the subcommand is not one of the twelve.
	ErrUnknownSubcommand = errors.New("wire: unknown subcommand")
	// ErrBadArgs is returned when the arguments do not fit the subcommand: a missing or
	// unexpected command ID, an invalid one, or extra arguments.
	ErrBadArgs = errors.New("wire: bad arguments")
)

// takesCommandID reports whether sub names a command; known is false for an unknown subcommand.
func takesCommandID(sub Subcommand) (takes, known bool) {
	switch sub {
	case SubRun, SubInput, SubResize, SubCancel, SubOutput, SubDiscard:
		return true, true
	case SubStatus, SubReadFile, SubWriteFile, SubRemoveFile, SubServeCalls, SubIdle:
		return false, true
	default:
		return false, false
	}
}

// Args returns the arguments that follow the supervisor program's path: [Version, sub] or
// [Version, sub, commandID], and just [SubIdle] for SubIdle. commandID is dropped for a subcommand that
// takes none.
func Args(sub Subcommand, commandID string) []string {
	if sub == SubIdle {
		return []string{string(SubIdle)}
	}
	if takes, _ := takesCommandID(sub); takes {
		return []string{Version, string(sub), commandID}
	}
	return []string{Version, string(sub)}
}

// ParseArgs is the inverse of Args. The command ID is empty for a subcommand that takes none.
//
// A command ID is joined into a record path and travels in JSON headers, so it is restricted to
// what neither needs to escape: 1 to 255 bytes, each one of [A-Za-z0-9._-], and not "." or "..".
// Anything else is rejected with ErrBadArgs. The rule is what lets a status response of 2048
// commands stay within MaxHeaderPayload. The idle subcommand takes no other argument, and extra
// ones are ErrBadArgs.
func ParseArgs(args []string) (sub Subcommand, commandID string, err error) {
	if len(args) > 0 && args[0] == string(SubIdle) {
		if len(args) != 1 {
			return "", "", fmt.Errorf("%w: idle takes no arguments, got %d", ErrBadArgs, len(args)-1)
		}
		return SubIdle, "", nil
	}
	if len(args) == 0 || args[0] != Version {
		return "", "", ErrVersionMismatch
	}
	if len(args) == 1 {
		return "", "", fmt.Errorf("%w: no subcommand", ErrBadArgs)
	}
	sub = Subcommand(args[1])
	takes, known := takesCommandID(sub)
	if !known || sub == SubIdle {
		return "", "", fmt.Errorf("%w %q", ErrUnknownSubcommand, args[1])
	}
	want := 2
	if takes {
		want = 3
	}
	if len(args) != want {
		return "", "", fmt.Errorf("%w: %s takes %d arguments in all, got %d", ErrBadArgs, sub, want, len(args))
	}
	if !takes {
		return sub, "", nil
	}
	id := args[2]
	if !commandIDOK(id) {
		return "", "", fmt.Errorf("%w: invalid command ID %q", ErrBadArgs, id)
	}
	return sub, id, nil
}

// commandIDOK applies the character and length rule of ParseArgs.
func commandIDOK(id string) bool {
	if id == "" || len(id) > maxCommandIDLen || id == "." || id == ".." {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}
