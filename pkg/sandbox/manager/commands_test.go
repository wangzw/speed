package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
	"github.com/vislake/speed/pkg/tenant"
)

// commandsTestManager is a manager on a real database whose logger writes JSON
// lines to logs.
type commandsTestManager struct {
	m        *manager
	database sandboxDatabase
	logs     *bytes.Buffer
}

func newCommandsTestManager(t *testing.T, e engine) commandsTestManager {
	t.Helper()
	database := openSandboxDatabase(t, e)
	logs := &bytes.Buffer{}
	m, err := newManager(deps{
		DB:       database.DB(),
		Dialect:  database.Dialect(),
		Runtime:  &fakeRuntime{},
		Tunables: newFakeTunables(),
		Logger:   slog.New(slog.NewJSONHandler(logs, nil)),
		Catalog:  fakeCatalog{},
	})
	if err != nil {
		t.Fatalf("building the manager: %v", err)
	}
	return commandsTestManager{m: m, database: database, logs: logs}
}

// seedCommand inserts a sandbox row of the given tenant, in the given state,
// and one running command under it.
func (c commandsTestManager) seedCommand(t *testing.T, tenantID, sandboxID, state, commandID string) (sandboxRow, commandRow) {
	t.Helper()
	sb := tablesSandboxRow(t, sandboxID, tablesDeclaration())
	sb.TenantID = tenant.ID(tenantID)
	sb.IdempotencyKey = nil
	sb.State = state
	cmd := tablesCommandRow(t, commandID, sandboxID, sandbox.CommandSpec{
		Argv: []string{"echo", "secret-arg"}, Dir: "/work",
	})
	cmd.TenantID = sb.TenantID
	session := c.database.session(t)
	if err := session.Create(&sb).Error; err != nil {
		t.Fatalf("seeding sandbox %s: %v", sandboxID, err)
	}
	if err := session.Create(&cmd).Error; err != nil {
		t.Fatalf("seeding command %s: %v", commandID, err)
	}
	return sb, cmd
}

// TestCommandLookupHidesInvisible checks that looking a command up answers
// command not found for an unknown command, another tenant's, a destroyed
// sandbox's or an orphaned one, and fails without a tenant.
func TestCommandLookupHidesInvisible(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		c := newCommandsTestManager(t, e)
		const cmdID = "11111111-1111-7111-8111-111111111111"
		c.seedCommand(t, "acme", "sbx-live", rowStateRunning, cmdID)
		c.seedCommand(t, "acme", "sbx-tomb", rowStateDestroyed, "22222222-2222-7222-8222-222222222222")
		c.seedCommand(t, "other", "sbx-other", rowStateRunning, "33333333-3333-7333-8333-333333333333")
		// An orphaned command row: its sandbox row is gone.
		orphan := tablesCommandRow(t, "44444444-4444-7444-8444-444444444444", "sbx-gone", sandbox.CommandSpec{Argv: []string{"true"}})
		if err := c.database.session(t).Create(&orphan).Error; err != nil {
			t.Fatalf("seeding the orphan: %v", err)
		}

		ctx := c.database.enter(t, "acme")
		for name, id := range map[string]string{
			"unknown":         "55555555-5555-7555-8555-555555555555",
			"other tenant":    "33333333-3333-7333-8333-333333333333",
			"tombstone":       "22222222-2222-7222-8222-222222222222",
			"missing sandbox": "44444444-4444-7444-8444-444444444444",
		} {
			if _, _, err := c.m.visibleCommand(ctx, id); !errors.Is(err, sandbox.ErrCommandNotFound) {
				t.Errorf("%s: err = %v, want ErrCommandNotFound", name, err)
			}
		}
		if _, _, err := c.m.visibleCommand(ctx, cmdID); err != nil {
			t.Errorf("a visible command: %v", err)
		}
		if _, _, err := c.m.visibleCommand(t.Context(), cmdID); err == nil || errors.Is(err, sandbox.ErrCommandNotFound) {
			t.Errorf("a context without a tenant: err = %v, want an internal error", err)
		}
	})
}

// TestCommandLookupReadsBothRows checks that looking a command up returns
// the command row and its sandbox row, with the argv decrypted and the
// sandbox's encrypted environment left out.
func TestCommandLookupReadsBothRows(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		c := newCommandsTestManager(t, e)
		const cmdID = "11111111-1111-7111-8111-111111111111"
		seededSandbox, seededCommand := c.seedCommand(t, "acme", "sbx-susp", rowStateSuspended, cmdID)
		if seededSandbox.Env == "" {
			t.Fatal("the seeded sandbox has no env to hide")
		}

		check := func(t *testing.T, ctx context.Context) {
			t.Helper()
			cmd, sb, err := c.m.visibleCommand(ctx, cmdID)
			if err != nil {
				t.Fatalf("visibleCommand: %v", err)
			}
			if cmd.Argv != seededCommand.Argv || cmd.Dir != "/work" {
				t.Errorf("command columns = argv %q dir %q, want %q and /work", cmd.Argv, cmd.Dir, seededCommand.Argv)
			}
			view, err := cmd.view()
			if err != nil || len(view.Argv) != 2 || view.Argv[1] != "secret-arg" {
				t.Errorf("view = %+v, %v; want the decrypted argv", view, err)
			}
			if sb.ID != "sbx-susp" || sb.State != rowStateSuspended {
				t.Errorf("sandbox row = %q in state %q, want sbx-susp suspended", sb.ID, sb.State)
			}
			if sb.Env != "" {
				t.Errorf("the sandbox row carries the encrypted env %q", sb.Env)
			}
		}
		t.Run("tenant", func(t *testing.T) { check(t, c.database.enter(t, "acme")) })
	})
}

// TestSupervisorHeaderRequestFrames checks that the request writer sends a
// header frame followed by the end frame and nothing else, writes the same
// bytes every time it is called, and writes nothing for an invalid header.
func TestSupervisorHeaderRequestFrames(t *testing.T) {
	request := wire.ResizeRequest{TTY: wire.TTYSize{Rows: 24, Cols: 80}}
	send := headerOnlySend(request)
	var first, second bytes.Buffer
	if err := send(t.Context(), &first); err != nil {
		t.Fatalf("first send: %v", err)
	}
	if err := send(t.Context(), &second); err != nil {
		t.Fatalf("second send: %v", err)
	}
	if !bytes.Equal(first.Bytes(), second.Bytes()) {
		t.Errorf("the two sends wrote different bytes: %q and %q", first.Bytes(), second.Bytes())
	}
	head, err := wire.ReadFrame(&first, wire.MaxHeaderPayload)
	if err != nil || head.Kind != wire.KindHeader {
		t.Fatalf("first frame = %+v, %v; want a header", head, err)
	}
	var got wire.ResizeRequest
	if err = wire.DecodeMessage(head.Payload, &got); err != nil || got != request {
		t.Errorf("decoded header = %+v, %v; want %+v", got, err, request)
	}
	end, err := wire.ReadFrame(&first, wire.MaxHeaderPayload)
	if err != nil || end.Kind != wire.KindEnd || len(end.Payload) != 0 {
		t.Fatalf("second frame = %+v, %v; want the end frame", end, err)
	}
	if first.Len() != 0 {
		t.Errorf("%d bytes follow the end frame", first.Len())
	}
	if err = headerOnlySend(wire.ResizeRequest{})(t.Context(), &bytes.Buffer{}); err == nil {
		t.Error("an invalid header was written")
	}
}

func headerFrame(t *testing.T, m wire.Message) frame {
	t.Helper()
	payload, err := wire.EncodeMessage(m)
	if err != nil {
		t.Fatalf("encoding the header: %v", err)
	}
	return frame{Kind: byte(wire.KindHeader), Payload: payload}
}

// TestSupervisorReplyDecoding checks that a reply that is not exactly one
// valid header followed by the end frame fails as runtime unavailable with
// one warning, and that a valid reply decodes without a log line.
func TestSupervisorReplyDecoding(t *testing.T) {
	endFrame := frame{Kind: byte(wire.KindEnd)}
	ok := headerFrame(t, wire.SimpleResponse{Code: wire.CodeOK})
	cases := map[string][]frame{
		"end first":          {endFrame},
		"two headers":        {ok, ok, endFrame},
		"data frame":         {{Kind: byte(wire.KindData), Payload: []byte("x")}},
		"ack frame":          {ok, {Kind: byte(wire.KindAck), Payload: make([]byte, 8)}},
		"frame after end":    {ok, endFrame, endFrame},
		"undecodable header": {{Kind: byte(wire.KindHeader), Payload: []byte("not json")}},
		"invalid header":     {{Kind: byte(wire.KindHeader), Payload: []byte(`{"code":"bogus"}`)}},
		"unknown field":      {{Kind: byte(wire.KindHeader), Payload: []byte(`{"code":"ok","extra":1}`)}},
	}
	for name, frames := range cases {
		t.Run(name, func(t *testing.T) {
			c := newCommandsTestManagerNoDB(t)
			var reply wire.SimpleResponse
			recv := c.m.simpleReplyRecv(t.Context(), "sbx-1", wire.SubCancel, &reply)
			var err error
			for _, f := range frames {
				if err = recv(f); err != nil {
					break
				}
			}
			if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
				t.Fatalf("err = %v, want one wrapping ErrRuntimeUnavailable", err)
			}
			assertMalformedWarn(t, c.logs, "cancel")
		})
	}

	t.Run("valid", func(t *testing.T) {
		c := newCommandsTestManagerNoDB(t)
		var reply wire.SimpleResponse
		recv := c.m.simpleReplyRecv(t.Context(), "sbx-1", wire.SubResize, &reply)
		for _, f := range []frame{headerFrame(t, wire.SimpleResponse{Code: wire.CodeNoTTY}), endFrame} {
			if err := recv(f); err != nil {
				t.Fatalf("recv: %v", err)
			}
		}
		if reply.Code != wire.CodeNoTTY {
			t.Errorf("decoded code = %q, want no-tty", reply.Code)
		}
		if c.logs.Len() != 0 {
			t.Errorf("a valid reply logged %q", c.logs.String())
		}
	})
}

func newCommandsTestManagerNoDB(t *testing.T) commandsTestManager {
	t.Helper()
	logs := &bytes.Buffer{}
	return commandsTestManager{m: &manager{logger: slog.New(slog.NewJSONHandler(logs, nil))}, logs: logs}
}

// assertMalformedWarn checks that logs hold exactly one Warn line with the
// three fields of a malformed reply and nothing else.
func assertMalformedWarn(t *testing.T, logs *bytes.Buffer, sub string) {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("%d log lines, want one: %q", len(lines), logs.String())
	}
	var record map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &record); err != nil {
		t.Fatalf("decoding the log line: %v", err)
	}
	for key := range record {
		switch key {
		case "time", "level", "msg", "sandbox_id", "subcommand", "cause":
		default:
			t.Errorf("unexpected log field %q", key)
		}
	}
	if record["level"] != "WARN" || record["sandbox_id"] != "sbx-1" || record["subcommand"] != sub || record["cause"] != "malformed" {
		t.Errorf("log record = %v, want a WARN for sbx-1, %s, malformed", record, sub)
	}
}

// TestSupervisorReplyCodes checks, per subcommand, which reply codes map to
// success or to which error, and that a code outside the subcommand's set
// fails as runtime unavailable with a warning.
func TestSupervisorReplyCodes(t *testing.T) {
	all := []wire.Code{
		wire.CodeOK, wire.CodeNotFound, wire.CodeNotRegular, wire.CodeIsDirectory, wire.CodePermission,
		wire.CodeTooLarge, wire.CodeMountTarget, wire.CodeStaleGeneration, wire.CodeNoInput, wire.CodeNoTTY,
		wire.CodeFinished, wire.CodeInvalid, wire.CodeNotDirectory,
	}
	want := map[wire.Subcommand]map[wire.Code]error{
		wire.SubRun:     {wire.CodeOK: nil, wire.CodeStaleGeneration: errRunStaleGeneration},
		wire.SubResize:  {wire.CodeOK: nil, wire.CodeNoTTY: sandbox.ErrStateConflict, wire.CodeFinished: sandbox.ErrStateConflict, wire.CodeInvalid: sandbox.ErrInvalidRequest},
		wire.SubCancel:  {wire.CodeOK: nil},
		wire.SubDiscard: {wire.CodeOK: nil},
	}
	for sub, codes := range want {
		for _, code := range all {
			t.Run(string(sub)+"/"+string(code), func(t *testing.T) {
				c := newCommandsTestManagerNoDB(t)
				err := c.m.replyCodeErr(t.Context(), "sbx-1", sub, code)
				wantErr, inSet := codes[code]
				switch {
				case !inSet:
					if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
						t.Fatalf("err = %v, want ErrRuntimeUnavailable for a code outside the set", err)
					}
					assertMalformedWarn(t, c.logs, string(sub))
				case wantErr == nil:
					if err != nil {
						t.Errorf("err = %v, want nil", err)
					}
				case !errors.Is(err, wantErr):
					t.Errorf("err = %v, want %v", err, wantErr)
				}
				if inSet && c.logs.Len() != 0 {
					t.Errorf("a code in the set logged %q", c.logs.String())
				}
			})
		}
	}
}
