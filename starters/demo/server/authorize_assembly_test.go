package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/authn/authorize"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db/sqlite"
)

// authorizeNoClientDiagnostic is the startup line authn.authorize writes when
// no client is registered: a default serve has none, and the line tells the
// operator that only a self-described client could begin an authorization.
const authorizeNoClientDiagnostic = "authn.authorize: no client is registered"

// TestTheBaselineServesTheAuthorizeModule holds that the serve roster names
// authn.authorize and that the binary registers it.
func TestTheBaselineServesTheAuthorizeModule(t *testing.T) {
	t.Parallel()
	if !slices.Contains(baselineServe, authorize.ModuleName) {
		t.Fatalf("baselineServe does not name %q", authorize.ModuleName)
	}
	if _, ok := core.ProcessRegistry.Lookup(authorize.ModuleName); !ok {
		t.Fatalf("the demo build registers no %q", authorize.ModuleName)
	}
}

// defaultServeWarningCarriers are the modules that already warn on a default
// serve.
var defaultServeWarningCarriers = []string{"mail.log", "sms.log"}

// TestADefaultServeStartsAuthorizeWithoutAWarning holds that a default serve
// writes authn.authorize's empty-client diagnostic and warns only from the
// fallback mail and SMS log carriers, or through the SQLite store's
// slow-statement record.
func TestADefaultServeStartsAuthorizeWithoutAWarning(t *testing.T) {
	dir := t.TempDir()
	env := func(ports []int) []string {
		return []string{fmt.Sprintf(`DEMO_HTTP__LISTENERS={"backend":{"address":"127.0.0.1:%d"}}`,
			ports[backendListener])}
	}
	seeded := runCommandArgs(t, hostBinary, dir, []string{"sqlite", seedCommand}, env(freePorts(t, listenerCount)))
	if seeded.err != nil {
		t.Fatalf("seed on the compiled defaults failed: %v\n%s", seeded.err, seeded.combined())
	}

	serve, _ := startServing(t, func(ports []int) *process {
		return startArgs(t, dir, []string{"sqlite", serveCommand}, env(ports))
	})
	serve.stop(t)

	diagnostics := serve.output()
	if !strings.Contains(diagnostics, authorizeNoClientDiagnostic) {
		t.Errorf("a default serve wrote no %q diagnostic:\n%s", authorizeNoClientDiagnostic, diagnostics)
	}
	for _, line := range strings.Split(diagnostics, "\n") {
		if problem := defaultServeWarningProblem(line); problem != nil {
			t.Errorf("%v:\n%s", problem, line)
		}
	}
}

// defaultServeWarningProblem reads one line of a serve's output and reports why
// it is a warning a default serve must not write, or nil when it is no warning
// or one of the allowed kinds. A line that opens like a log record and cannot be
// read as one is a problem of its own.
func defaultServeWarningProblem(line string) error {
	if !strings.HasPrefix(line, "time=") {
		return nil
	}
	attrs, err := parseLogRecord(line)
	if err != nil {
		return fmt.Errorf("a line opens like a log record and cannot be read as one (%w)", err)
	}
	if attrs["level"] != "WARN" {
		return nil
	}
	if slices.Contains(defaultServeWarningCarriers, attrs["module"]) {
		return nil
	}
	if attrs["module"] == sqlite.ModuleName && attrs["msg"] == "slow statement" {
		return nil
	}
	return fmt.Errorf("a default serve wrote a warning outside the allowed kinds")
}

// parseLogRecord reads one line of the text form the process logger writes: a
// run of key=value pairs, a value that holds a space, an equals sign or a quote
// written as a quoted string.
func parseLogRecord(line string) (map[string]string, error) {
	attrs := make(map[string]string)
	for rest := line; rest != ""; {
		key, after, found := strings.Cut(rest, "=")
		if !found || key == "" || strings.ContainsAny(key, " \"") {
			return nil, fmt.Errorf("there is no key before the equals sign in %q", rest)
		}
		var value string
		if strings.HasPrefix(after, `"`) {
			quoted, err := strconv.QuotedPrefix(after)
			if err == nil {
				value, err = strconv.Unquote(quoted)
			}
			if err != nil {
				return nil, fmt.Errorf("the value of %s is not a quoted string: %w", key, err)
			}
			rest = after[len(quoted):]
			if rest != "" {
				if rest[0] != ' ' {
					return nil, fmt.Errorf("the value of %s is followed by %q and not by a space", key, rest[:1])
				}
				rest = rest[1:]
			}
		} else {
			value, rest, _ = strings.Cut(after, " ")
		}
		if _, repeated := attrs[key]; repeated {
			return nil, fmt.Errorf("the attribute %s is there twice", key)
		}
		attrs[key] = value
	}
	return attrs, nil
}

// TestDefaultServeWarningProblem pins the classification the serve check applies
// to each line it reads.
func TestDefaultServeWarningProblem(t *testing.T) {
	t.Parallel()
	const at = "time=2026-01-02T03:04:05.000Z "
	tests := []struct {
		name    string
		line    string
		problem bool
	}{
		{
			name:    "a warning with no module",
			line:    at + `level=WARN msg="authn.authorize: no client is registered"`,
			problem: true,
		},
		{
			name:    "a warning whose module only extends a carrier",
			line:    at + `level=WARN msg="mail.log: no transport is configured" module=mail.logger`,
			problem: true,
		},
		{
			name: "the slow-statement record",
			line: at + `level=WARN msg="slow statement" module=db.sqlite threshold=200ms ` +
				`elapsed=1.5s rows=1 statement="SELECT 1"`,
			problem: false,
		},
		{
			name:    "a carrier's warning",
			line:    at + `level=WARN msg="mail.log: no transport is configured" module=mail.log`,
			problem: false,
		},
		{
			name:    "a non-warning record",
			line:    at + `level=INFO msg=statement module=db.sqlite`,
			problem: false,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			problem := defaultServeWarningProblem(test.line)
			if got := problem != nil; got != test.problem {
				t.Errorf("defaultServeWarningProblem(%q) = %v, want a problem: %v", test.line, problem, test.problem)
			}
		})
	}
}
