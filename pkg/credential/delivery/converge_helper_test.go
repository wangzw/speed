package delivery

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/internal/helperwire"
)

const (
	helperPath = "/usr/local/bin/helper"
	confPath   = helperPath + confSuffix
)

var allProtocols = []string{protocolGit, protocolAWS, protocolDocker, protocolSSHAgent, protocolPlain}

// readConf decodes the conf file a desired row holds with the decoder the
// helper program uses.
func readConf(t *testing.T, row desiredRow) helperwire.Conf {
	t.Helper()
	conf, err := helperwire.ReadConf(bytes.NewReader(row.content))
	if err != nil {
		t.Fatalf("reading the conf file %q: %v", row.content, err)
	}
	return conf
}

// helperClasses are the classes of the rows a helper item of protocol has.
func helperClasses(protocol string) []string {
	if protocol == protocolSSHAgent {
		return []string{classHelper, classConf, classSocket}
	}
	return []string{classHelper, classConf}
}

// TestDesiredHelperRowsPerProtocol checks, for each calling convention, that a
// helper item with a value on one of its routes gets a helper program row and a
// conf row (and an ssh-agent item a socket row too) with digests, and that one
// without any value has them take the empty digest with the reason.
func TestDesiredHelperRowsPerProtocol(t *testing.T) {
	for _, protocol := range allProtocols {
		t.Run(protocol, func(t *testing.T) {
			plan := helperPlan(helperTargetOf(protocol, helperPath, "gh", "aws"))
			expires := testEpoch.Add(time.Hour)
			valued := map[string]credential.UseState{
				"gh":  {Outcome: credential.OutcomeValue, Value: convergeValue(map[string]string{"token": "t"}, 4, &expires)},
				"aws": noValueState(credential.ReasonUpstream),
			}
			forEachEngine(t, func(t *testing.T, e engine) {
				f := newHelperFixture(t, e)
				rows := f.desiredHelperRows(t, plan, valued)
				if len(rows) != len(helperClasses(protocol)) {
					t.Fatalf("desiredHelpers returned %d rows, want %d", len(rows), len(helperClasses(protocol)))
				}
				for _, class := range helperClasses(protocol) {
					path := helperPath
					if class == classConf {
						path = confPath
					}
					if row, ok := rows[rowKey{class, path}]; !ok || row.digest == "" || row.deferred || row.keep || row.reason != "" {
						t.Errorf("the %s row = %+v, want one with a digest, neither deferred nor kept, without a reason", class, row)
					}
				}
				if protocol != protocolSSHAgent {
					for class, row := range rows {
						if row.versions["gh"] != 4 || row.expiresAt == nil || *row.expiresAt != expires.UnixMilli() {
							t.Errorf("the %s row = %+v, want the version and expiry of the valued alias", class, row)
						}
					}
				}

				f.stopAtWrites()
				f.setStates(valued)
				f.seedPlan(t, plan, nil, nil)
				if err := f.converge(true); err != nil {
					t.Fatalf("converge = %v", err)
				}
				got := f.rows(t, tablesTestTenant, convergeEnv)
				if len(got) != len(rows) {
					t.Errorf("the table holds %d rows, want %d", len(got), len(rows))
				}
				for key, want := range rows {
					if row := got[key]; row.DesiredDigest != want.digest || row.WrittenDigest != "" {
						t.Errorf("row %v = %+v, want the desired digest %q and nothing written", key, row, want.digest)
					}
				}

				if protocol != protocolSSHAgent {
					checkHelperWithoutValue(t, e, protocol)
				}
			})
		})
	}
}

// checkHelperWithoutValue checks that an item of protocol none of whose routes
// has a value should not exist: existing rows take the empty desired digest and
// the reason of the first alias without a value, missing rows are not inserted,
// and the carrier is not asked for the channel.
func checkHelperWithoutValue(t *testing.T, e engine, protocol string) {
	t.Helper()
	plan := helperPlan(helperTargetOf(protocol, helperPath, "gh", "aws"))
	states := map[string]credential.UseState{
		"gh":  noValueState(credential.ReasonUpstream),
		"aws": noValueState(credential.ReasonPending),
	}
	t.Run("existing rows", func(t *testing.T) {
		f := newHelperFixture(t, e)
		f.stopAtWrites()
		f.setStates(states)
		f.seedPlan(t, plan, nil, nil)
		f.seedRow(t, classHelper, helperPath, "old", "old", false)
		f.seedRow(t, classConf, confPath, "old", "old", false)
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		for _, key := range []rowKey{{classHelper, helperPath}, {classConf, confPath}} {
			if row := f.rows(t, tablesTestTenant, convergeEnv)[key]; row.DesiredDigest != "" ||
				row.WrittenDigest != "old" || row.Reason != string(credential.ReasonUpstream) {
				t.Errorf("row %v = %+v, want no desired digest, the old written one and reason upstream", key, row)
			}
		}
	})
	t.Run("no rows", func(t *testing.T) {
		f := newHelperFixture(t, e)
		f.setStates(states)
		f.seedPlan(t, plan, nil, nil)
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		if rows := f.rows(t, tablesTestTenant, convergeEnv); len(rows) != 0 {
			t.Errorf("rows = %+v, want none for an item that should not exist", rows)
		}
		if n := f.td.carrier.helperChannelCalls.count(); n != 0 {
			t.Errorf("HelperChannel was called %d times for an item that should not exist, want never", n)
		}
	})
}

// TestDesiredHelperKeepsCurrentRows checks that a helper item none of whose
// routes has a value but one of which keeps its current value leaves certain
// rows as they are, completes uncertain ones, inserts nothing, and that a value
// on another route makes it present.
func TestDesiredHelperKeepsCurrentRows(t *testing.T) {
	plan := helperPlan(helperTargetOf(protocolGit, helperPath, "gh", "aws"))
	keeping := map[string]credential.UseState{"gh": keepState("kept"), "aws": noValueState(credential.ReasonUpstream)}
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("certain rows stay", func(t *testing.T) {
			f := newHelperFixture(t, e)
			f.setStates(keeping)
			f.seedPlan(t, plan, nil, nil)
			before := []deliveryRow{
				f.seedRow(t, classHelper, helperPath, "old", "old", false),
				f.seedRow(t, classConf, confPath, "old", "old", false),
			}
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			rows := f.rows(t, tablesTestTenant, convergeEnv)
			for _, want := range before {
				if got := rows[rowKey{want.Class, want.Path}]; got != want {
					t.Errorf("row %s = %+v, want it unchanged: %+v", want.Path, got, want)
				}
			}
		})
		t.Run("uncertain rows are completed", func(t *testing.T) {
			f := newHelperFixture(t, e)
			f.stopAtWrites()
			f.setStates(keeping)
			f.seedPlan(t, plan, nil, nil)
			f.seedRow(t, classHelper, helperPath, "old", "old", true)
			f.seedRow(t, classConf, confPath, "old", "old", true)
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			rows := f.rows(t, tablesTestTenant, convergeEnv)
			want := f.desiredHelperRows(t, plan, keeping)
			for key, w := range want {
				if got := rows[key]; got.DesiredDigest != w.digest || !got.Uncertain {
					t.Errorf("row %v = %+v, want the desired digest %q and the row still uncertain", key, got, w.digest)
				}
			}
		})
		t.Run("no rows", func(t *testing.T) {
			f := newHelperFixture(t, e)
			f.setStates(keeping)
			f.seedPlan(t, plan, nil, nil)
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			if rows := f.rows(t, tablesTestTenant, convergeEnv); len(rows) != 0 {
				t.Errorf("rows = %+v, want none while the value is kept", rows)
			}
		})
		t.Run("another route has a value", func(t *testing.T) {
			f := newHelperFixture(t, e)
			states := map[string]credential.UseState{"gh": keepState("kept"), "aws": tokenState("t", 1)}
			f.setStates(states)
			f.seedPlan(t, plan, nil, nil)
			f.seedRow(t, classHelper, helperPath, "old", "old", false)
			f.seedRow(t, classConf, confPath, "old", "old", false)
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			rows := f.rows(t, tablesTestTenant, convergeEnv)
			for key, w := range f.desiredHelperRows(t, plan, states) {
				if w.keep || rows[key].DesiredDigest != w.digest || rows[key].DesiredDigest == "old" {
					t.Errorf("row %v = %+v, want the new desired digest %q", key, rows[key], w.digest)
				}
			}
		})
	})
}

// TestDesiredSshAgentAlwaysPresent checks that an ssh-agent item has its helper
// program, conf and signing socket rows whatever its aliases yield, even when
// no credential of the plan is usable.
func TestDesiredSshAgentAlwaysPresent(t *testing.T) {
	agent := helperTargetOf(protocolSSHAgent, helperPath, "gh")
	plan := helperPlan(agent)
	for name, states := range map[string]map[string]credential.UseState{
		"alias without value":    {"gh": noValueState(credential.ReasonUpstream)},
		"alias disabled":         {"gh": noValueState(credential.ReasonDisabled)},
		"alias outside the core": nil,
		"alias with a signer":    {"gh": {Outcome: credential.OutcomeSigner}},
	} {
		t.Run(name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				f := newHelperFixture(t, e)
				rows := f.desiredHelperRows(t, plan, states)
				if len(rows) != 3 {
					t.Fatalf("desiredHelpers returned %d rows, want 3", len(rows))
				}
				for key, row := range rows {
					if row.digest == "" || row.deferred || row.keep || row.reason != "" {
						t.Errorf("row %v = %+v, want one that should exist", key, row)
					}
				}

				f.setStates(states)
				f.seedPlan(t, plan, nil, nil)
				if err := f.converge(true); err != nil {
					t.Fatalf("converge = %v", err)
				}
				got := f.rows(t, tablesTestTenant, convergeEnv)
				if len(got) != 3 {
					t.Fatalf("the table holds %d rows, want the 3 of the item", len(got))
				}
				if socket := got[rowKey{classSocket, helperPath}]; socket.Socket != agent.Socket ||
					socket.DesiredDigest != socketDigest(helperPath, agent.Socket) {
					t.Errorf("socket row = %+v, want the item's socket and the digest of its path and socket", socket)
				}
			})
		})
	}
}

// TestDesiredSshAgentRemovedWithItem checks that dropping an ssh-agent item
// from the plan clears the desired digest of all its three rows.
func TestDesiredSshAgentRemovedWithItem(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newHelperFixture(t, e)
		f.stopAtWrites()
		f.seedPlan(t, filePlan("/f", "plain", 0), nil, nil)
		f.seedRow(t, classHelper, helperPath, "old", "old", false)
		f.seedRow(t, classConf, confPath, "old", "old", false)
		f.seedSocketRow(t, helperPath, "/run/agent.sock", "old", "old")
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		rows := f.rows(t, tablesTestTenant, convergeEnv)
		for _, key := range []rowKey{{classHelper, helperPath}, {classConf, confPath}, {classSocket, helperPath}} {
			if row := rows[key]; row.DesiredDigest != "" || row.WrittenDigest != "old" {
				t.Errorf("row %v = %+v, want no desired digest and the old written one", key, row)
			}
		}
		if got := rows[rowKey{classSocket, helperPath}].Socket; got != "/run/agent.sock" {
			t.Errorf("the socket row's socket = %q, want it kept for the removal", got)
		}
	})
}

// TestDesiredHelperUsesCarrierArch checks that the helper program row holds the
// program configured for the architecture Stat reports, taking the digest from
// the configuration.
func TestDesiredHelperUsesCarrierArch(t *testing.T) {
	plan := helperPlan(helperTargetOf(protocolPlain, helperPath, "gh"))
	states := map[string]credential.UseState{"gh": tokenState("t", 1)}
	forEachEngine(t, func(t *testing.T, e engine) {
		digests := map[string]string{}
		for _, arch := range []string{"amd64", "arm64"} {
			f := newHelperFixture(t, e)
			f.td.carrier.Info.Arch = arch
			row := f.desiredHelperRows(t, plan, states)[rowKey{classHelper, helperPath}]
			if string(row.content) != helperPrograms[arch] {
				t.Errorf("%s: program = %q, want %q", arch, row.content, helperPrograms[arch])
			}
			if want := programDigest(helperProgramMode, helperProgramDigest(arch)); row.digest != want {
				t.Errorf("%s: digest = %q, want %q built from the configured digest", arch, row.digest, want)
			}
			digests[arch] = row.digest
		}
		if digests["amd64"] == digests["arm64"] {
			t.Error("the two architectures' programs have the same digest")
		}

		f := newHelperFixture(t, e)
		f.td.carrier.Info.Arch = "arm64"
		f.setStates(states)
		f.seedPlan(t, plan, nil, nil)
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		if row := f.rows(t, tablesTestTenant, convergeEnv)[rowKey{classHelper, helperPath}]; row.DesiredDigest != digests["arm64"] {
			t.Errorf("program row's desired digest = %q, want the arm64 one %q", row.DesiredDigest, digests["arm64"])
		}
	})
}

// TestDesiredHelperArchEmptyDefers checks that an item whose environment does
// not yet report an architecture is deferred: its rows are neither inserted nor
// changed, and the carrier is not asked for the channel.
func TestDesiredHelperArchEmptyDefers(t *testing.T) {
	for _, protocol := range []string{protocolGit, protocolSSHAgent} {
		t.Run(protocol, func(t *testing.T) {
			plan := helperPlan(helperTargetOf(protocol, helperPath, "gh"))
			states := map[string]credential.UseState{"gh": tokenState("t", 1)}
			forEachEngine(t, func(t *testing.T, e engine) {
				f := newHelperFixture(t, e)
				f.td.carrier.Info.Arch = ""
				rows := f.desiredHelperRows(t, plan, states)
				if len(rows) != len(helperClasses(protocol)) {
					t.Fatalf("desiredHelpers returned %d rows, want %d", len(rows), len(helperClasses(protocol)))
				}
				for key, row := range rows {
					if !row.deferred || row.reason != "" || row.digest != "" {
						t.Errorf("row %v = %+v, want a deferred row without a digest or reason", key, row)
					}
				}
				if n := f.td.carrier.helperChannelCalls.count(); n != 0 {
					t.Errorf("HelperChannel was called %d times, want never", n)
				}

				t.Run("no rows", func(t *testing.T) {
					f := newHelperFixture(t, e)
					f.td.carrier.Info.Arch = ""
					f.setStates(states)
					f.seedPlan(t, plan, nil, nil)
					if err := f.converge(true); err != nil {
						t.Fatalf("converge = %v", err)
					}
					if got := f.rows(t, tablesTestTenant, convergeEnv); len(got) != 0 {
						t.Errorf("rows = %+v, want none inserted", got)
					}
					if got := f.planRow(t); got.Converged != nil {
						t.Errorf("converged = %d, want it unwritten", *got.Converged)
					}
				})
				t.Run("existing rows", func(t *testing.T) {
					f := newHelperFixture(t, e)
					f.td.carrier.Info.Arch = ""
					f.setStates(states)
					f.seedPlan(t, plan, nil, nil)
					before := []deliveryRow{
						f.seedRow(t, classHelper, helperPath, "old", "old", false),
						f.seedRow(t, classConf, confPath, "old", "old", false),
					}
					if protocol == protocolSSHAgent {
						before = append(before, f.seedSocketRow(t, helperPath, "/run/agent.sock", "old", "old"))
					}
					if err := f.converge(true); err != nil {
						t.Fatalf("converge = %v", err)
					}
					got := f.rows(t, tablesTestTenant, convergeEnv)
					for _, want := range before {
						if row := got[rowKey{want.Class, want.Path}]; row != want {
							t.Errorf("row %s %s = %+v, want it unchanged: %+v", want.Class, want.Path, row, want)
						}
					}
				})
			})
		})
	}
}

// TestDesiredHelperMissingArchConfigDefers checks that an item whose
// architecture the configuration has no program for is deferred with reason
// unsupported, which an existing row records and a missing row does not, and
// that the reason goes once the configuration has that architecture again.
func TestDesiredHelperMissingArchConfigDefers(t *testing.T) {
	plan := helperPlan(helperTargetOf(protocolSSHAgent, helperPath, "gh"))
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newHelperFixture(t, e)
		f.td.carrier.Info.Arch = "riscv64"
		rows := f.desiredHelperRows(t, plan, nil)
		for key, row := range rows {
			if !row.deferred || row.reason != reasonUnsupported || row.digest != "" {
				t.Errorf("row %v = %+v, want a deferred row with reason unsupported", key, row)
			}
		}
		if len(rows) != 3 {
			t.Errorf("desiredHelpers returned %d rows, want 3", len(rows))
		}

		t.Run("existing rows", func(t *testing.T) {
			f := newHelperFixture(t, e)
			f.td.carrier.Info.Arch = "riscv64"
			f.seedPlan(t, plan, nil, nil)
			f.seedRow(t, classHelper, helperPath, "old", "old", false)
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			got := f.rows(t, tablesTestTenant, convergeEnv)
			if len(got) != 1 {
				t.Errorf("the table holds %d rows, want only the existing one", len(got))
			}
			if row := got[rowKey{classHelper, helperPath}]; row.Reason != reasonUnsupported ||
				row.DesiredDigest != "old" || row.WrittenDigest != "old" {
				t.Errorf("program row = %+v, want reason unsupported and the digests untouched", row)
			}
		})

		t.Run("architecture added back", func(t *testing.T) {
			f := newHelperFixture(t, e)
			f.td.carrier.Info.Arch = "riscv64"
			f.setStates(map[string]credential.UseState{"gh": tokenState("t", 1)})
			f.seedPlan(t, plan, nil, nil)
			program := programDigest(helperProgramMode, helperProgramDigest("riscv64"))
			f.seedRow(t, classHelper, helperPath, program, program, false)
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			if row := f.rows(t, tablesTestTenant, convergeEnv)[rowKey{classHelper, helperPath}]; row.Reason != reasonUnsupported {
				t.Fatalf("program row = %+v, want reason unsupported while riscv64 has no program", row)
			}
			f.td.d.cfg.helpers["riscv64"] = []byte("program-riscv64")
			f.td.d.cfg.helperDigests["riscv64"] = helperProgramDigest("riscv64")
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			if row := f.rows(t, tablesTestTenant, convergeEnv)[rowKey{classHelper, helperPath}]; row.Reason != "" ||
				row.DesiredDigest != program || row.WrittenDigest != program {
				t.Errorf("program row = %+v, want no reason once riscv64 has a program", row)
			}
		})
	})
}

// TestDesiredConfContent checks the conf file of each calling convention: it
// decodes with helperwire to the item's path, the carrier's channel, the
// helper-retry text, the socket of an ssh-agent item only, and no_stdin for the
// aws and plain conventions only.
func TestDesiredConfContent(t *testing.T) {
	for _, protocol := range allProtocols {
		t.Run(protocol, func(t *testing.T) {
			plan := helperPlan(helperTargetOf(protocol, helperPath, "gh"))
			forEachEngine(t, func(t *testing.T, e engine) {
				f := newHelperFixture(t, e)
				row := f.desiredHelperRows(t, plan, map[string]credential.UseState{"gh": tokenState("t", 1)})[rowKey{classConf, confPath}]
				want := helperwire.Conf{Path: helperPath, Channel: convergeChannel, RetryFor: "7m0s"}
				if protocol == protocolSSHAgent {
					want.Socket = "/run/agent.sock"
				}
				want.NoStdin = protocol == protocolAWS || protocol == protocolPlain
				if got := readConf(t, row); got != want {
					t.Errorf("conf = %+v, want %+v", got, want)
				}
				if row.mode != 0o644 || row.digest != contentDigest(0o644, row.content) {
					t.Errorf("conf row = %+v, want mode 0644 and the digest of its content", row)
				}
				if has := bytes.Contains(row.content, []byte(`"no_stdin"`)); has != want.NoStdin {
					t.Errorf("conf text %q: no_stdin present = %v, want %v", row.content, has, want.NoStdin)
				}
			})
		})
	}
}

// TestDesiredConfFollowsHelperRetry checks that helper-retry is written as a
// duration text, zero as 0s, and that changing it changes the content digest.
func TestDesiredConfFollowsHelperRetry(t *testing.T) {
	plan := helperPlan(helperTargetOf(protocolGit, helperPath, "gh"))
	states := map[string]credential.UseState{"gh": tokenState("t", 1)}
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newHelperFixture(t, e)
		before := f.desiredHelperRows(t, plan, states)[rowKey{classConf, confPath}]
		f.td.tunables.HelperRetry = 0
		after := f.desiredHelperRows(t, plan, states)[rowKey{classConf, confPath}]
		if got := readConf(t, after).RetryFor; got != "0s" {
			t.Errorf("retry_for = %q, want 0s", got)
		}
		if before.digest == after.digest {
			t.Error("changing helper-retry left the conf digest unchanged")
		}

		f.td.tunables.HelperRetry = 90 * time.Second
		if got := readConf(t, f.desiredHelperRows(t, plan, states)[rowKey{classConf, confPath}]).RetryFor; got != "1m30s" {
			t.Errorf("retry_for = %q, want 1m30s", got)
		}
	})
}

// TestDesiredConfFollowsChannel checks that a different channel from the
// carrier, as after a local carrier restarts at another address, changes the
// conf content and digest.
func TestDesiredConfFollowsChannel(t *testing.T) {
	plan := helperPlan(helperTargetOf(protocolGit, helperPath, "gh"))
	states := map[string]credential.UseState{"gh": tokenState("t", 1)}
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newHelperFixture(t, e)
		before := f.desiredHelperRows(t, plan, states)[rowKey{classConf, confPath}]
		moved := helperwire.Channel{Kind: "call", Path: "/usr/bin/runner", Service: "credential"}
		f.td.carrier.Channel = encodedChannel(t, moved)
		after := f.desiredHelperRows(t, plan, states)[rowKey{classConf, confPath}]
		if got := readConf(t, after).Channel; got != moved {
			t.Errorf("channel = %+v, want %+v", got, moved)
		}
		if before.digest == after.digest {
			t.Error("changing the channel left the conf digest unchanged")
		}
	})
}

// TestDesiredHelperChannelErrors checks how the carrier's answer about the
// channel reaches the conf row: ErrNotRunning and ErrBusy defer it silently,
// ErrGone is returned by desiredHelpers and makes the convergence forget the
// environment once its lease is released, any other error and a channel that
// does not decode defer it with reason write-failed that an existing row
// records and the convergence answers as a failure. The helper program row is
// not affected, and the channel is asked for once per convergence.
func TestDesiredHelperChannelErrors(t *testing.T) {
	plan := helperPlan(
		helperTargetOf(protocolGit, helperPath, "gh"),
		helperTargetOf(protocolPlain, "/usr/local/bin/other", "gh"),
	)
	states := map[string]credential.UseState{"gh": tokenState("t", 1)}
	asks := func(err error, raw []byte) func(context.Context, string) ([]byte, error) {
		return func(context.Context, string) ([]byte, error) { return raw, err }
	}
	tests := []struct {
		name   string
		fn     func(context.Context, string) ([]byte, error)
		reason string
	}{
		{"not running", asks(ErrNotRunning, nil), ""},
		{"busy", asks(errors.Join(ErrBusy, errors.New("occupied")), nil), ""},
		{"other error", asks(errors.New("socket closed"), nil), reasonWriteFailed},
		{"malformed channel", asks(nil, []byte("not a channel")), reasonWriteFailed},
		{"channel of an unknown kind", asks(nil, []byte(`{"kind":"pipe","path":"/p"}`)), reasonWriteFailed},
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				f := newHelperFixture(t, e)
				f.td.carrier.helperChannelFn = tc.fn
				rows := f.desiredHelperRows(t, plan, states)
				for _, path := range []string{helperPath, "/usr/local/bin/other"} {
					conf := rows[rowKey{classConf, path + confSuffix}]
					if !conf.deferred || conf.reason != tc.reason || conf.digest != "" {
						t.Errorf("conf row of %s = %+v, want a deferred row with reason %q", path, conf, tc.reason)
					}
					if program := rows[rowKey{classHelper, path}]; program.deferred || program.digest == "" {
						t.Errorf("program row of %s = %+v, want it unaffected", path, program)
					}
				}
				if n := f.td.carrier.helperChannelCalls.count(); n != 1 {
					t.Errorf("HelperChannel was called %d times for two items, want once", n)
				}

				f = newHelperFixture(t, e)
				f.stopAtWrites()
				f.td.carrier.helperChannelFn = tc.fn
				if tc.reason == reasonWriteFailed {
					for _, path := range []string{helperPath, "/usr/local/bin/other"} {
						f.td.expectLogs(t, writeFailedLog(path+confSuffix, errNoChannel,
							"HelperChannel gives no usable channel, which defers the conf row"))
					}
				}
				f.setStates(states)
				f.seedPlan(t, plan, nil, nil)
				f.seedRow(t, classConf, confPath, "old", "old", false)
				if err := f.converge(true); (err != nil) != (tc.reason == reasonWriteFailed) {
					t.Fatalf("converge = %v, want an error only for reason write-failed", err)
				}
				if row := f.rows(t, tablesTestTenant, convergeEnv)[rowKey{classConf, confPath}]; row.Reason != tc.reason ||
					row.DesiredDigest != "old" || row.WrittenDigest != "old" {
					t.Errorf("conf row = %+v, want reason %q and the digests untouched", row, tc.reason)
				}
			})
		}

		t.Run("gone", func(t *testing.T) {
			f := newHelperFixture(t, e)
			f.td.carrier.helperChannelFn = asks(ErrGone, nil)
			if _, err := f.helperRows(plan, states); !errors.Is(err, ErrGone) {
				t.Errorf("desiredHelpers = %v, want an error wrapping ErrGone", err)
			}
			f.setStates(states)
			f.seedPlan(t, plan, nil, nil)
			if err := f.converge(true); err != nil {
				t.Errorf("converge = %v, want nil once the environment is forgotten", err)
			}
			if got := f.forgot.all(); len(got) != 1 || got[0] != convergeEnv {
				t.Errorf("forget received %v, want %v", got, convergeEnv)
			}
			if leases := f.td.leases.handed(); len(leases) != 1 || leases[0].releaseCalls.count() == 0 {
				t.Errorf("the lease was not released before forgetting")
			}
		})
	})
}

// TestDesiredHelperModes checks the modes of the helper program and its conf
// file, and that the mode is part of each digest.
func TestDesiredHelperModes(t *testing.T) {
	plan := helperPlan(helperTargetOf(protocolGit, helperPath, "gh"))
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newHelperFixture(t, e)
		rows := f.desiredHelperRows(t, plan, map[string]credential.UseState{"gh": tokenState("t", 1)})
		program, conf := rows[rowKey{classHelper, helperPath}], rows[rowKey{classConf, confPath}]
		if program.mode != fs.FileMode(0o755) || conf.mode != fs.FileMode(0o644) {
			t.Errorf("modes = %o and %o, want 0755 and 0644", program.mode, conf.mode)
		}
		if program.digest == programDigest(0o700, helperProgramDigest("amd64")) {
			t.Error("the program digest does not depend on the mode")
		}
		if conf.digest == contentDigest(0o600, conf.content) {
			t.Error("the conf digest does not depend on the mode")
		}
	})
}

// TestDesiredSocketRowDigest checks that the signing socket row records the
// helper item's path and socket, that its digest depends on both, and that it
// coexists with a file row at the same path without either changing the other.
func TestDesiredSocketRowDigest(t *testing.T) {
	base := socketDigest("/a", "/s")
	if again := socketDigest("/a", "/s"); again != base {
		t.Error("the socket digest is not stable")
	}
	for name, other := range map[string]string{
		"socket": socketDigest("/a", "/t"),
		"path":   socketDigest("/b", "/s"),
		"split":  socketDigest("/a/", "s"),
	} {
		if other == base {
			t.Errorf("the socket digest does not depend on the %s", name)
		}
	}

	agent := helperTargetOf(protocolSSHAgent, helperPath, "gh")
	plan := helperPlan(agent)
	plan.Items = append(plan.Items, Item{File: &FileTarget{Path: helperPath}, Value: "v1"})
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newHelperFixture(t, e)
		rows := f.desiredHelperRows(t, plan, nil)
		socket := rows[rowKey{classSocket, helperPath}]
		if socket.socket != agent.Socket || socket.digest != socketDigest(helperPath, agent.Socket) ||
			socket.content != nil || socket.mode != 0 {
			t.Errorf("socket row = %+v, want the item's socket, the digest of path and socket and no content", socket)
		}

		f.stopAtWrites()
		f.seedPlan(t, plan, nil, nil)
		f.seedSocketRow(t, helperPath, "/run/old.sock", "stale", "stale")
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		got := f.rows(t, tablesTestTenant, convergeEnv)
		if row := got[rowKey{classSocket, helperPath}]; row.Socket != "/run/old.sock" || row.DesiredDigest != socket.digest || row.WrittenDigest != "stale" {
			t.Errorf("socket row = %+v, want the socket it was placed at, the desired digest and the written digest left", row)
		}
		file := got[rowKey{classFile, helperPath}]
		if file.DesiredDigest != contentDigest(defaultFileMode, []byte("v1")) || file.Socket != "" {
			t.Errorf("file row = %+v, want its own digest and no socket", file)
		}
		if _, ok := got[rowKey{classHelper, helperPath}]; !ok {
			t.Error("the helper program row is missing next to the file row at the same path")
		}
	})
}
