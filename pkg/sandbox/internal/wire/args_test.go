package wire

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

var argsCases = []struct {
	sub  Subcommand
	id   string
	want []string
}{
	{SubRun, "c1", []string{"1", "run", "c1"}},
	{SubInput, "c1", []string{"1", "input", "c1"}},
	{SubResize, "c1", []string{"1", "resize", "c1"}},
	{SubCancel, "c1", []string{"1", "cancel", "c1"}},
	{SubOutput, "c1", []string{"1", "output", "c1"}},
	{SubDiscard, "c1", []string{"1", "discard", "c1"}},
	{SubStatus, "", []string{"1", "status"}},
	{SubReadFile, "", []string{"1", "read-file"}},
	{SubWriteFile, "", []string{"1", "write-file"}},
	{SubRemoveFile, "", []string{"1", "remove-file"}},
	{SubServeCalls, "", []string{"1", "serve-calls"}},
	{SubIdle, "", []string{"idle"}},
}

// TestArgsRoundTrip checks that every subcommand's argument vector parses back to the same
// subcommand and command ID, and that valid command IDs up to the length limit are accepted.
func TestArgsRoundTrip(t *testing.T) {
	if len(argsCases) != 12 {
		t.Fatalf("the cases cover %d subcommands, want all 12", len(argsCases))
	}
	for _, c := range argsCases {
		got := Args(c.sub, c.id)
		if !slices.Equal(got, c.want) {
			t.Errorf("Args(%q, %q) = %q, want %q", c.sub, c.id, got, c.want)
		}
		sub, id, err := ParseArgs(got)
		if err != nil || sub != c.sub || id != c.id {
			t.Errorf("ParseArgs(%q) = %q, %q, %v; want %q, %q", got, sub, id, err, c.sub, c.id)
		}
	}
	if got := Args(SubStatus, "ignored"); !slices.Equal(got, []string{"1", "status"}) {
		t.Errorf("Args drops no command ID for a subcommand that takes none: %q", got)
	}
	for _, id := range []string{"a", "Z9", "a.b_c-d", "...", "-", strings.Repeat("a", maxCommandIDLen)} {
		if _, got, err := ParseArgs(Args(SubCancel, id)); err != nil || got != id {
			t.Errorf("ParseArgs with ID %q = %q, %v; want it accepted", id, got, err)
		}
	}
}

// TestParseArgsRejects checks that an argument vector with a wrong version, an unknown subcommand,
// a missing or extra argument, or a command ID outside the allowed characters and length is refused
// with the matching error.
func TestParseArgsRejects(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want error
	}{
		{"no arguments", nil, ErrVersionMismatch},
		{"other version", []string{"2", "run", "c1"}, ErrVersionMismatch},
		{"empty version", []string{"", "status"}, ErrVersionMismatch},
		{"idle with version", []string{"1", "idle"}, ErrUnknownSubcommand},
		{"unknown subcommand", []string{"1", "reboot"}, ErrUnknownSubcommand},
		{"empty subcommand", []string{"1", ""}, ErrUnknownSubcommand},
		{"version only", []string{"1"}, ErrBadArgs},
		{"run without ID", []string{"1", "run"}, ErrBadArgs},
		{"output without ID", []string{"1", "output"}, ErrBadArgs},
		{"status with ID", []string{"1", "status", "c1"}, ErrBadArgs},
		{"read-file with ID", []string{"1", "read-file", "c1"}, ErrBadArgs},
		{"remove-file with ID", []string{"1", "remove-file", "c1"}, ErrBadArgs},
		{"serve-calls with ID", []string{"1", "serve-calls", "c1"}, ErrBadArgs},
		{"call as a subcommand", []string{"1", "call"}, ErrUnknownSubcommand},
		{"call without version", []string{"call"}, ErrVersionMismatch},
		{"serve-calls without version", []string{"serve-calls"}, ErrVersionMismatch},
		{"extra argument", []string{"1", "run", "c1", "x"}, ErrBadArgs},
		{"idle with extra", []string{"idle", "x"}, ErrBadArgs},
		{"empty ID", []string{"1", "run", ""}, ErrBadArgs},
		{"slash in ID", []string{"1", "cancel", "a/b"}, ErrBadArgs},
		{"NUL in ID", []string{"1", "cancel", "a\x00b"}, ErrBadArgs},
		{"dot ID", []string{"1", "discard", "."}, ErrBadArgs},
		{"dot-dot ID", []string{"1", "discard", ".."}, ErrBadArgs},
		{"angle bracket in ID", []string{"1", "cancel", "<"}, ErrBadArgs},
		{"quote in ID", []string{"1", "cancel", "\""}, ErrBadArgs},
		{"control byte in ID", []string{"1", "cancel", "\x01"}, ErrBadArgs},
		{"invalid UTF-8 in ID", []string{"1", "cancel", "\xff"}, ErrBadArgs},
		{"non-ASCII letter in ID", []string{"1", "cancel", "é"}, ErrBadArgs},
		{"space in ID", []string{"1", "cancel", "a b"}, ErrBadArgs},
		{"ID of 256 bytes", []string{"1", "cancel", strings.Repeat("a", maxCommandIDLen+1)}, ErrBadArgs},
	}
	for _, c := range cases {
		_, _, err := ParseArgs(c.args)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: ParseArgs(%q) = %v, want %v", c.name, c.args, err, c.want)
		}
	}
}
