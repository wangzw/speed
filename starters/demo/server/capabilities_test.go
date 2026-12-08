package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/authn/invitemail"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/mcp"
)

// TestDefaultBuildCompilesEveryCapability holds that each name in capabilityModules is registered in
// this binary.
func TestDefaultBuildCompilesEveryCapability(t *testing.T) {
	t.Parallel()
	if len(capabilityModules) == 0 {
		t.Fatal("capabilityModules names no module: the capability ceiling is empty")
	}
	seen := make(map[string]bool, len(capabilityModules))
	for _, name := range capabilityModules {
		if name == "" {
			t.Errorf("capabilityModules carries an empty name")
			continue
		}
		if seen[name] {
			t.Errorf("capabilityModules names %q more than once", name)
		}
		seen[name] = true
		if _, ok := core.ProcessRegistry.Lookup(name); !ok {
			t.Errorf("the default build registers no module %q: it is named in capabilityModules "+
				"but not imported, so no run could ever enable it", name)
		}
	}
}

// TestTheLogCarriersAreInEveryBuild holds that both log carriers are compiled in as ordinary
// capability modules and named for a serve run.
func TestTheLogCarriersAreInEveryBuild(t *testing.T) {
	t.Parallel()
	named := make(map[string]bool, len(capabilityModules))
	for _, name := range capabilityModules {
		named[name] = true
	}
	for _, name := range []string{"mail.log", "sms.log"} {
		if _, ok := core.ProcessRegistry.Lookup(name); !ok {
			t.Errorf("the default build registers no %q log carrier", name)
		}
		if !named[name] {
			t.Errorf("capabilityModules does not name the %q log carrier, so a serve run cannot "+
				"consider it", name)
		}
	}
}

// TestTheDefaultBuildCarriesTheInvitationNotifier holds that the invitation email channel is compiled
// in and named for serve in every build.
func TestTheDefaultBuildCarriesTheInvitationNotifier(t *testing.T) {
	t.Parallel()
	if _, ok := core.ProcessRegistry.Lookup(invitemail.ModuleName); !ok {
		t.Errorf("the default build registers no %q", invitemail.ModuleName)
	}
	for _, name := range capabilityModules {
		if name == invitemail.ModuleName {
			return
		}
	}
	t.Errorf("capabilityModules does not name %q, so no serve run considers it",
		invitemail.ModuleName)
}

// TestTheDefaultBuildCarriesTheWorkloadModules holds that the workload exchange and the host's
// resolver are compiled in and named by serve, while the worker names neither: they serve requests.
func TestTheDefaultBuildCarriesTheWorkloadModules(t *testing.T) {
	t.Parallel()
	named := make(map[string]bool, len(capabilityModules))
	for _, name := range capabilityModules {
		named[name] = true
	}
	for _, name := range []string{"authn.workload", demoWorkloadModuleName} {
		if _, ok := core.ProcessRegistry.Lookup(name); !ok {
			t.Errorf("the default build registers no %q", name)
		}
		if !named[name] {
			t.Errorf("capabilityModules does not name %q, so no serve run considers it", name)
		}
		if slices.Contains(baselineWorker, name) {
			t.Errorf("baselineWorker names %q, which serves requests rather than background work", name)
		}
	}
}

// TestTheWorkloadModulesStandDownWithoutAnIssuer holds that a default run and a run over the
// unmodified end-to-end template reach ready with the workload exchange disabled for its empty
// issuer list, and that neither writes a warning.
func TestTheWorkloadModulesStandDownWithoutAnIssuer(t *testing.T) {
	t.Parallel()
	t.Run("the default configuration", func(t *testing.T) {
		t.Parallel()
		serve, _ := startServing(t, func(ports []int) *process {
			config := writeConfigWith(t, ports, filepath.Join(t.TempDir(), "workload-default.db"))
			if res := runCommand(t, config, "sqlite", seedCommand); res.err != nil {
				t.Fatalf("seed failed: %v\n%s", res.err, res.combined())
			}
			return start(t, config, "sqlite", serveCommand)
		})
		assertWorkloadStandsDown(t, serve)
	})
	t.Run("the end-to-end template", func(t *testing.T) {
		t.Parallel()
		binary := e2eBinary(t)
		serve, _ := startServing(t, func(ports []int) *process {
			config := "file://" + e2eConfig(t, fmt.Sprintf("127.0.0.1:%d", ports[backendListener]))
			seedE2E(t, binary, config)
			return startE2E(t, binary, config)
		})
		assertWorkloadStandsDown(t, serve)
	})
}

func assertWorkloadStandsDown(t *testing.T, serve *process) {
	t.Helper()
	combined := serve.output() + "\n" + serve.stderr()
	if !strings.Contains(combined, `module "authn.workload" is not enabled`) ||
		!strings.Contains(combined, "declares no issuer") {
		t.Errorf("the run does not report authn.workload disabled for its empty issuer list:\n%s", combined)
	}
	for _, line := range strings.Split(combined, "\n") {
		if workloadWarning(line) {
			t.Errorf("the run warns about the workload modules at its default configuration: %s", line)
		}
	}
}

// TestTheStandDownWarningSelectorSelectsTheWorkloadModules checks that the selector flags a warning
// a workload module wrote and ignores one from another module whose caller path happens to contain
// "workload".
func TestTheStandDownWarningSelectorSelectsTheWorkloadModules(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		line string
		want bool
	}{
		{
			name: "a slow statement from a checkout path containing workload",
			line: `time=2026-12-08T00:00:00Z level=WARN msg="slow statement" module=db.sqlite ` +
				`caller=/src/workload-demo/pkg/db/logger.go:96`,
			want: false,
		},
		{
			name: "a warning the authn.workload module wrote",
			line: `time=2026-12-08T00:00:00Z level=WARN msg="the issuer list is empty" module=authn.workload`,
			want: true,
		},
		{
			name: "a warning the demo.workload module wrote",
			line: `time=2026-12-08T00:00:00Z level=WARN msg="a binding matched no account" module=demo.workload`,
			want: true,
		},
		{
			name: "a warning whose message names the module",
			line: `time=2026-12-08T00:00:00Z level=WARN msg="authn.workload declined the token"`,
			want: true,
		},
		{
			name: "an info record naming the module",
			line: `time=2026-12-08T00:00:00Z level=INFO msg="module \"authn.workload\" is not enabled"`,
			want: false,
		},
		{
			name: "a warning from another module",
			line: `time=2026-12-08T00:00:00Z level=WARN msg="slow statement" module=db.sqlite ` +
				`caller=/src/speed/pkg/db/logger.go:96`,
			want: false,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := workloadWarning(c.line); got != c.want {
				t.Errorf("workloadWarning(%q) = %v, want %v", c.line, got, c.want)
			}
		})
	}
}

// workloadWarning reports whether a log line is a warning a workload module wrote. It reads the
// record's module attribute and message, never the whole line: the line carries the caller's
// absolute source path, so a checkout path containing "workload" would match another module's
// warning.
func workloadWarning(line string) bool {
	fields := parseLogLine(line)
	if fields["level"] != "WARN" {
		return false
	}
	for _, module := range []string{"authn.workload", demoWorkloadModuleName} {
		if fields["module"] == module || strings.Contains(fields["msg"], module) {
			return true
		}
	}
	return false
}

func parseLogLine(line string) map[string]string {
	fields := make(map[string]string)
	for rest := line; len(rest) > 0; {
		eq := strings.IndexByte(rest, '=')
		if eq < 0 {
			break
		}
		key := rest[:eq]
		rest = rest[eq+1:]
		if strings.HasPrefix(rest, `"`) {
			var value strings.Builder
			i := 1
			for ; i < len(rest); i++ {
				if rest[i] == '\\' && i+1 < len(rest) {
					i++
					value.WriteByte(rest[i])
					continue
				}
				if rest[i] == '"' {
					break
				}
				value.WriteByte(rest[i])
			}
			fields[key] = value.String()
			rest = strings.TrimPrefix(rest[min(i+1, len(rest)):], " ")
			continue
		}
		end := strings.IndexByte(rest, ' ')
		if end < 0 {
			fields[key] = rest
			break
		}
		fields[key] = rest[:end]
		rest = rest[end+1:]
	}
	return fields
}

// TestTheDefaultBuildCarriesTheProgrammaticAccessModules holds that the MCP
// endpoint and the tool fixture are compiled in and named for serve.
func TestTheDefaultBuildCarriesTheProgrammaticAccessModules(t *testing.T) {
	t.Parallel()
	named := make(map[string]bool, len(capabilityModules))
	for _, name := range capabilityModules {
		named[name] = true
	}
	for _, name := range []string{mcp.ModuleName, demoContextModuleName} {
		if _, ok := core.ProcessRegistry.Lookup(name); !ok {
			t.Errorf("the default build registers no %q", name)
		}
		if !named[name] {
			t.Errorf("capabilityModules does not name %q, so no serve run considers it", name)
		}
	}
}

// TestDefaultBuildNamesTheDeployCapabilities holds the names the deployment variant contributed to be
// in the default build's ceiling.
func TestDefaultBuildNamesTheDeployCapabilities(t *testing.T) {
	t.Parallel()
	named := make(map[string]bool, len(capabilityModules))
	for _, name := range capabilityModules {
		named[name] = true
	}
	for _, name := range []string{
		"authn.login.google",
		"authn.login.github",
		"authn.login.wechat-mp",
		"authn.login.wechat-web",
		"authn.sso.oidc",
		"authn.sso.saml",
		"authn.sms",
		"sms.registry",
		"authn.login.sms",
		"authn.mfa.sms",
		"sms.admin",
		"mail.smtp",
		"mail.log",
		"authn.emailcode",
		"sms.log",
		"demo.notification",
	} {
		if !named[name] {
			t.Errorf("capabilityModules does not name %q; the binary no longer carries "+
				"a capability a former deployment variant added", name)
		}
	}
}

// TestTheDefaultRunOffersNoSAMLSignIn holds that the default run, whose configuration never names the
// SAML switch, offers no SAML entry.
func TestTheDefaultRunOffersNoSAMLSignIn(t *testing.T) {
	t.Parallel()
	dsn := filepath.Join(t.TempDir(), "demo.db")
	config := writeConfigWith(t, freePorts(t, listenerCount), dsn)
	if res := runCommand(t, config, "sqlite", seedCommand); res.err != nil {
		t.Fatalf("seed failed: %v\n%s", res.err, res.combined())
	}
	_, ports := startServing(t, func(ports []int) *process {
		return start(t, writeConfigWith(t, ports, dsn), "sqlite", serveCommand)
	})

	base := fmt.Sprintf("http://127.0.0.1:%d", ports[backendListener])
	listing := get(t, base+"/api/v1/auth/methods")
	if listing.status != http.StatusOK {
		t.Fatalf("GET /api/v1/auth/methods answered %d: %s", listing.status, listing.body)
	}
	var discovery struct {
		Methods []struct {
			Name string `json:"name"`
		} `json:"methods"`
	}
	if err := json.Unmarshal(listing.body, &discovery); err != nil {
		t.Fatalf("reading the login discovery: %v\n%s", err, listing.body)
	}
	for _, method := range discovery.Methods {
		if method.Name == "saml" {
			t.Errorf("the login discovery lists saml although the configuration never turns "+
				"authn.sso.saml.enabled on: %+v", discovery.Methods)
		}
	}
}
