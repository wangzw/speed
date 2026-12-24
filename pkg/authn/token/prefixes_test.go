package token

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/bearer"
	"github.com/vislake/speed/pkg/authn/internal/grant"
	"github.com/vislake/speed/pkg/authn/internal/verdict"
	"github.com/vislake/speed/pkg/core"
)

const (
	testPrefix   = "spd_cs_"
	testSecretID = authn.SessionID("sess-secret")
)

func noopPrefixHandler(context.Context, string, authn.ClientInfo) (bearer.Presented, error) {
	return bearer.Presented{}, nil
}

// prefixVfy is a verifying fixture whose logs a test can read.
type prefixVfy struct {
	v    *vfy
	logs *logBuffer
}

func newPrefixVfy(t *testing.T) *prefixVfy {
	t.Helper()
	v := newVfy(t)
	logs := &logBuffer{}
	v.p.logger = logs.logger()
	v.p.settings.logger = v.p.logger
	return &prefixVfy{v: v, logs: logs}
}

func (r *prefixVfy) register(prefix string, h bearer.Handler) {
	r.v.p.openPrefixes()
	r.v.p.HandlePrefix(prefix, h)
	r.v.p.sealPrefixes()
}

func (r *prefixVfy) verify(credential string) authn.Verdict {
	return r.v.p.Verify(context.Background(), authn.Credential{Scheme: schemeBearer, Value: credential})
}

func (r *prefixVfy) serviceSession() {
	r.v.sess.status = authn.SessionStatus{
		Active:      true,
		Account:     vfyAlice,
		Kind:        authn.SessionService,
		BoundTenant: "tenant-row",
	}
}

func presentedSecret() bearer.Presented {
	return bearer.Presented{Account: vfyAlice, Session: testSecretID, BoundTenant: "tenant-row"}
}

// TestPrefixHandlePrefixPanicsOutsideTheWindowOnARefusedPrefixOrDuplicate checks every
// registration refusal of the bearer prefix registrar.
func TestPrefixHandlePrefixPanicsOutsideTheWindowOnARefusedPrefixOrDuplicate(t *testing.T) {
	t.Run("before the window", func(t *testing.T) {
		p := &product{}
		expectPanic(t, func() { p.HandlePrefix(testPrefix, noopPrefixHandler) })
	})

	t.Run("after the seal", func(t *testing.T) {
		p := &product{}
		p.openPrefixes()
		p.sealPrefixes()
		expectPanic(t, func() { p.HandlePrefix(testPrefix, noopPrefixHandler) })
	})

	t.Run("a duplicate", func(t *testing.T) {
		p := &product{}
		p.openPrefixes()
		p.HandlePrefix(testPrefix, noopPrefixHandler)
		expectPanic(t, func() { p.HandlePrefix(testPrefix, noopPrefixHandler) })
	})

	t.Run("one prefix nested inside another", func(t *testing.T) {
		for _, c := range []struct {
			name  string
			first string
			next  string
		}{
			{"the longer registered first", "spd_cs_", "spd_"},
			{"the shorter registered first", "spd_", "spd_cs_"},
			{"a single-letter difference", "a_b_", "a_b_c_"},
		} {
			t.Run(c.name, func(t *testing.T) {
				p := &product{}
				p.openPrefixes()
				p.HandlePrefix(c.first, noopPrefixHandler)
				expectPanic(t, func() { p.HandlePrefix(c.next, noopPrefixHandler) })
			})
		}
	})

	t.Run("a prefix outside the pattern", func(t *testing.T) {
		for _, prefix := range []string{
			"spd_cs",   // no trailing underscore
			"spd_CS_",  // an upper-case letter
			"_spd_cs_", // a leading underscore
			"spd__cs_", // a doubled underscore
			"spd-cs_",  // a hyphen
		} {
			t.Run(prefix, func(t *testing.T) {
				p := &product{}
				p.openPrefixes()
				expectPanic(t, func() { p.HandlePrefix(prefix, noopPrefixHandler) })
			})
		}
	})
}

// TestTheModuleOpensThePrefixWindowInMigrateAndSealsItInStart holds the prefix
// registration window to the module's stages, and holds that a read before the
// seal dispatches nothing.
func TestTheModuleOpensThePrefixWindowInMigrateAndSealsItInStart(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	m := Module()
	registrar := bearer.Registrar(r.p)

	expectPanic(t, func() { registrar.HandlePrefix(testPrefix, noopPrefixHandler) })
	if err := m.Migrate(ctx, core.New(), r.p); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	registrar.HandlePrefix(testPrefix, noopPrefixHandler)
	if _, ok := r.p.prefixHandler(testPrefix + "abc"); ok {
		t.Error("a prefix dispatched before Start sealed the table")
	}
	if err := m.Start(ctx, core.New(), r.p); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { r.p.stop(ctx) })

	expectPanic(t, func() { registrar.HandlePrefix("spd_other_", noopPrefixHandler) })
	if _, ok := r.p.prefixHandler(testPrefix + "abc"); !ok {
		t.Error("the prefix registered in Init did not dispatch after Start")
	}
}

// TestAPrefixedCredentialReachesItsHandlerWholeWithThePeer hands the credential
// whole to the handler, with the peer address as IP and no user agent.
func TestAPrefixedCredentialReachesItsHandlerWholeWithThePeer(t *testing.T) {
	r := newPrefixVfy(t)
	r.serviceSession()
	var gotCredential string
	var gotClient authn.ClientInfo
	r.register(testPrefix, func(_ context.Context, credential string, client authn.ClientInfo) (bearer.Presented, error) {
		gotCredential = credential
		gotClient = client
		return presentedSecret(), nil
	})

	const credential = "spd_cs_the-secret-value"
	got := r.v.p.Verify(context.Background(), authn.Credential{Scheme: schemeBearer, Value: credential, Peer: "192.0.2.7"})
	if outcomeOf(got) != verdict.Authenticated {
		t.Fatalf("the prefixed credential is %s, want authenticated", outcomeOf(got))
	}
	if gotCredential != credential {
		t.Errorf("the handler received %q, want the whole credential %q", gotCredential, credential)
	}
	if gotClient.IP != "192.0.2.7" {
		t.Errorf("the handler received IP %q, want the peer address", gotClient.IP)
	}
	if gotClient.UserAgent != "" {
		t.Errorf("the handler received user agent %q, want none", gotClient.UserAgent)
	}
}

// TestAPrefixedCredentialIsNeverParsedAsAToken checks that a credential with a
// registered prefix authenticates through its handler, even when its remainder
// is a valid access token.
func TestAPrefixedCredentialIsNeverParsedAsAToken(t *testing.T) {
	t.Run("a valid access token remainder authenticates through the handler", func(t *testing.T) {
		r := newPrefixVfy(t)
		r.serviceSession()
		calls := 0
		r.register(testPrefix, func(context.Context, string, authn.ClientInfo) (bearer.Presented, error) {
			calls++
			return presentedSecret(), nil
		})
		got := r.verify(testPrefix + r.v.good())
		if outcomeOf(got) != verdict.Authenticated {
			t.Fatalf("the prefixed credential is %s, want authenticated", outcomeOf(got))
		}
		if calls != 1 {
			t.Errorf("the handler was called %d times, want once", calls)
		}
		if p := principalOf(got); p.Session != testSecretID {
			t.Errorf("the principal's session is %q, want the secret's %q", p.Session, testSecretID)
		}
	})

	t.Run("a non-token remainder authenticates through the handler", func(t *testing.T) {
		r := newPrefixVfy(t)
		r.serviceSession()
		calls := 0
		r.register(testPrefix, func(context.Context, string, authn.ClientInfo) (bearer.Presented, error) {
			calls++
			return presentedSecret(), nil
		})
		got := r.verify(testPrefix + "not-a-jwt")
		if outcomeOf(got) != verdict.Authenticated {
			t.Fatalf("the prefixed credential is %s, want authenticated", outcomeOf(got))
		}
		if calls != 1 {
			t.Errorf("the handler was called %d times, want once", calls)
		}
		if p := principalOf(got); p.Session != testSecretID {
			t.Errorf("the principal's session is %q, want the secret's %q", p.Session, testSecretID)
		}
	})
}

// TestACredentialWithoutARegisteredPrefixNeverReachesAHandler holds that the
// prefix test gates every dispatch, including a valid access token, and that
// without a registrar a spd_cs_ credential is an invalid access token.
func TestACredentialWithoutARegisteredPrefixNeverReachesAHandler(t *testing.T) {
	t.Run("a valid access token", func(t *testing.T) {
		r := newPrefixVfy(t)
		calls := 0
		r.register(testPrefix, func(context.Context, string, authn.ClientInfo) (bearer.Presented, error) {
			calls++
			return presentedSecret(), nil
		})
		if got := outcomeOf(r.verify(r.v.good())); got != verdict.Authenticated {
			t.Errorf("a valid access token is %s, want authenticated", got)
		}
		if calls != 0 {
			t.Errorf("the handler was called %d times for an unprefixed credential", calls)
		}
	})

	t.Run("a credential outside the registered prefix", func(t *testing.T) {
		r := newPrefixVfy(t)
		calls := 0
		r.register(testPrefix, func(context.Context, string, authn.ClientInfo) (bearer.Presented, error) {
			calls++
			return presentedSecret(), nil
		})
		requireDenied(t, r.verify("spd_rt_"+"unregistered"))
		if calls != 0 {
			t.Errorf("the handler was called %d times for a credential outside the prefix", calls)
		}
	})

	t.Run("a prefix not at the start", func(t *testing.T) {
		r := newPrefixVfy(t)
		r.serviceSession()
		calls := 0
		r.register(testPrefix, func(context.Context, string, authn.ClientInfo) (bearer.Presented, error) {
			calls++
			return presentedSecret(), nil
		})
		requireDenied(t, r.verify("x"+testPrefix+"the-secret"))
		if calls != 0 {
			t.Errorf("the handler was called %d times for a prefix not at the start", calls)
		}
	})

	t.Run("before the seal", func(t *testing.T) {
		r := newPrefixVfy(t)
		calls := 0
		r.v.p.openPrefixes()
		r.v.p.HandlePrefix(testPrefix, func(context.Context, string, authn.ClientInfo) (bearer.Presented, error) {
			calls++
			return presentedSecret(), nil
		})
		requireDenied(t, r.verify(testPrefix+"some-secret"))
		if calls != 0 {
			t.Errorf("the handler was called %d times before the table was sealed", calls)
		}
	})

	t.Run("with no registrant", func(t *testing.T) {
		r := newPrefixVfy(t)
		requireDenied(t, r.verify(testPrefix+"some-secret"))
	})
}

// TestAnOverLongPrefixedCredentialIsRefusedWithoutCallingTheHandler applies the
// 8192-byte limit before the prefix test, and passes a credential at the limit
// to its handler.
func TestAnOverLongPrefixedCredentialIsRefusedWithoutCallingTheHandler(t *testing.T) {
	t.Run("one byte over the limit", func(t *testing.T) {
		r := newPrefixVfy(t)
		calls := 0
		r.register(testPrefix, func(context.Context, string, authn.ClientInfo) (bearer.Presented, error) {
			calls++
			return presentedSecret(), nil
		})
		credential := testPrefix + strings.Repeat("a", maxTokenLen)
		if len(credential) <= maxTokenLen {
			t.Fatalf("the fixture credential is %d bytes, want more than %d", len(credential), maxTokenLen)
		}
		requireDenied(t, r.verify(credential))
		if calls != 0 {
			t.Errorf("the handler was called %d times for an over-long credential", calls)
		}
	})

	t.Run("exactly at the limit", func(t *testing.T) {
		r := newPrefixVfy(t)
		r.serviceSession()
		calls := 0
		r.register(testPrefix, func(context.Context, string, authn.ClientInfo) (bearer.Presented, error) {
			calls++
			return presentedSecret(), nil
		})
		credential := testPrefix + strings.Repeat("a", maxTokenLen-len(testPrefix))
		if len(credential) != maxTokenLen {
			t.Fatalf("the fixture credential is %d bytes, want %d", len(credential), maxTokenLen)
		}
		if got := outcomeOf(r.verify(credential)); got != verdict.Authenticated {
			t.Errorf("a credential at the limit is %s, want authenticated", got)
		}
		if calls != 1 {
			t.Errorf("the handler was called %d times for a credential at the limit, want once", calls)
		}
	})
}

// TestThePrefixHandlerErrorsMapBySentinelAndNeverLogTheCredential maps each
// error class to its verdict and log level without writing the credential.
func TestThePrefixHandlerErrorsMapBySentinelAndNeverLogTheCredential(t *testing.T) {
	const credential = "spd_cs_super-secret-value"

	cases := []struct {
		name          string
		err           error
		want          verdict.Outcome
		wantCause     error
		wantLevel     string
		forbidLevel   string
		wantErrorLine bool
	}{
		{
			name: "ErrTokenInvalid", err: authn.ErrTokenInvalid,
			want: verdict.Denied, wantCause: authn.ErrTokenInvalid, wantLevel: "level=INFO",
			forbidLevel: "level=ERROR",
		},
		{
			name: "ErrUnavailable", err: authn.ErrUnavailable,
			want: verdict.Unavailable, wantCause: authn.ErrUnavailable, wantLevel: "level=WARN",
			forbidLevel: "level=ERROR",
		},
		{
			name: "an error outside the sentinels", err: errors.New("the handler broke"),
			want: verdict.Unavailable, wantCause: authn.ErrUnavailable, wantLevel: "level=ERROR",
			wantErrorLine: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newPrefixVfy(t)
			r.register(testPrefix, func(context.Context, string, authn.ClientInfo) (bearer.Presented, error) {
				return bearer.Presented{}, c.err
			})
			got := r.verify(credential)
			if outcomeOf(got) != c.want {
				t.Fatalf("the verdict is %s, want %s", outcomeOf(got), c.want)
			}
			if !errors.Is(causeOf(got), c.wantCause) {
				t.Errorf("the cause %v does not wrap %v", causeOf(got), c.wantCause)
			}
			logs := r.logs.String()
			if !strings.Contains(logs, c.wantLevel) {
				t.Errorf("the log does not hold %s:\n%s", c.wantLevel, logs)
			}
			if c.forbidLevel != "" && strings.Contains(logs, c.forbidLevel) {
				t.Errorf("the log holds %s:\n%s", c.forbidLevel, logs)
			}
			if c.wantErrorLine && strings.Count(logs, "level=ERROR") != 1 {
				t.Errorf("the log holds %d Error lines, want one:\n%s", strings.Count(logs, "level=ERROR"), logs)
			}
			if strings.Contains(logs, credential) || strings.Contains(logs, "super-secret-value") {
				t.Errorf("a log line carries the credential:\n%s", logs)
			}
		})
	}
}

// TestAnEmptyPresentationFromThePrefixHandlerIsUnavailable treats a handler
// that returns no error and an empty account, session or bound tenant as a
// registrant defect.
func TestAnEmptyPresentationFromThePrefixHandlerIsUnavailable(t *testing.T) {
	const credential = "spd_cs_super-secret-value"
	cases := []struct {
		name         string
		presented    bearer.Presented
		checkSession bool
	}{
		{"no account", bearer.Presented{Session: testSecretID, BoundTenant: "tenant-row"}, true},
		{"no session", bearer.Presented{Account: vfyAlice, BoundTenant: "tenant-row"}, true},
		{"neither", bearer.Presented{}, true},
		{
			"no bound tenant with check-session on",
			bearer.Presented{Account: vfyAlice, Session: testSecretID},
			true,
		},
		{
			"no bound tenant with check-session off",
			bearer.Presented{Account: vfyAlice, Session: testSecretID},
			false,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newPrefixVfy(t)
			r.serviceSession()
			if !c.checkSession {
				r.v.st.setBool(checkSessionPath, false)
			}
			r.register(testPrefix, func(context.Context, string, authn.ClientInfo) (bearer.Presented, error) {
				return c.presented, nil
			})
			got := r.verify(credential)
			if outcomeOf(got) != verdict.Unavailable {
				t.Fatalf("the verdict is %s, want unavailable", outcomeOf(got))
			}
			if !errors.Is(causeOf(got), authn.ErrUnavailable) {
				t.Errorf("the cause %v does not wrap ErrUnavailable", causeOf(got))
			}
			logs := r.logs.String()
			if strings.Count(logs, "level=ERROR") != 1 {
				t.Errorf("the log holds %d Error lines, want one:\n%s", strings.Count(logs, "level=ERROR"), logs)
			}
			if strings.Contains(logs, credential) || strings.Contains(logs, "super-secret-value") {
				t.Errorf("a log line carries the credential:\n%s", logs)
			}
		})
	}
}

// TestAPresentedCredentialAuthenticatesWithTheDirectPresentationPrincipal checks
// the principal the design's direct-presentation row names.
func TestAPresentedCredentialAuthenticatesWithTheDirectPresentationPrincipal(t *testing.T) {
	r := newPrefixVfy(t)
	r.serviceSession()
	r.v.acct.accounts[vfyAlice] = authn.Account{
		ID: vfyAlice, Status: authn.StatusActive, Attributes: map[string]string{"region": "eu"},
	}
	r.register(testPrefix, func(context.Context, string, authn.ClientInfo) (bearer.Presented, error) {
		return presentedSecret(), nil
	})

	got := r.verify(testPrefix + "the-secret")
	if outcomeOf(got) != verdict.Authenticated {
		t.Fatalf("the presented credential is %s, want authenticated", outcomeOf(got))
	}
	p := principalOf(got)
	if p.Account != vfyAlice || p.Actor != "" {
		t.Errorf("the principal is account %q actor %q, want account %q and no actor", p.Account, p.Actor, vfyAlice)
	}
	if p.Session != testSecretID {
		t.Errorf("the session is %q, want the presented %q", p.Session, testSecretID)
	}
	if len(p.Methods) != 1 || p.Methods[0] != authn.MethodClientSecret {
		t.Errorf("the methods are %v, want [client-secret]", p.Methods)
	}
	if p.Assurance != authn.AssuranceSingle {
		t.Errorf("the assurance is %v, want single", p.Assurance)
	}
	if !p.AuthTime.Equal(r.v.clk.Now()) {
		t.Errorf("the auth time is %v, want the clock's now %v", p.AuthTime, r.v.clk.Now())
	}
	if p.IDPAssured || p.Scope != "" {
		t.Errorf("the principal has IDPAssured %v and scope %q, want false and empty", p.IDPAssured, p.Scope)
	}
	if p.BoundTenant != "tenant-row" {
		t.Errorf("the bound tenant is %q, want the session row's tenant-row", p.BoundTenant)
	}
	if len(p.Attributes) != 1 || p.Attributes["region"] != "eu" {
		t.Errorf("the principal's attributes are %v, want the account snapshot's region=eu", p.Attributes)
	}
	if len(r.v.sess.ids) != 1 || r.v.sess.ids[0] != testSecretID {
		t.Errorf("the session store was asked for %v, want [%s]", r.v.sess.ids, testSecretID)
	}
}

// TestAPresentedCredentialSessionFailuresDeny checks each session-bullet failure
// of direct presentation, and that an unreadable session is Unavailable.
func TestAPresentedCredentialSessionFailuresDeny(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*prefixVfy)
		want    verdict.Outcome
		wantErr error
	}{
		{
			name:   "the row is absent",
			mutate: func(r *prefixVfy) { r.v.sess.notFound = true },
			want:   verdict.Denied, wantErr: authn.ErrTokenInvalid,
		},
		{
			name:   "the row is not active",
			mutate: func(r *prefixVfy) { r.v.sess.status.Active = false },
			want:   verdict.Denied, wantErr: authn.ErrTokenInvalid,
		},
		{
			name:   "the row is not a service session",
			mutate: func(r *prefixVfy) { r.v.sess.status.Kind = authn.SessionToken },
			want:   verdict.Denied, wantErr: authn.ErrTokenInvalid,
		},
		{
			name:   "the row belongs to another account",
			mutate: func(r *prefixVfy) { r.v.sess.status.Account = vfyBob },
			want:   verdict.Denied, wantErr: authn.ErrTokenInvalid,
		},
		{
			name:   "the row carries another bound tenant",
			mutate: func(r *prefixVfy) { r.v.sess.status.BoundTenant = "tenant-other" },
			want:   verdict.Denied, wantErr: authn.ErrTokenInvalid,
		},
		{
			name:   "the session store is unreadable",
			mutate: func(r *prefixVfy) { r.v.sess.err = errors.New("the session store is down") },
			want:   verdict.Unavailable, wantErr: authn.ErrUnavailable,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newPrefixVfy(t)
			r.serviceSession()
			c.mutate(r)
			r.register(testPrefix, func(context.Context, string, authn.ClientInfo) (bearer.Presented, error) {
				return presentedSecret(), nil
			})
			got := r.verify(testPrefix + "the-secret")
			if outcomeOf(got) != c.want {
				t.Fatalf("the verdict is %s, want %s", outcomeOf(got), c.want)
			}
			if !errors.Is(causeOf(got), c.wantErr) {
				t.Errorf("the cause %v does not wrap %v", causeOf(got), c.wantErr)
			}
		})
	}
}

// TestAPresentedCredentialAccountFailuresDeny checks the account snapshot rule
// and that an unreadable account snapshot is Unavailable.
func TestAPresentedCredentialAccountFailuresDeny(t *testing.T) {
	t.Run("a disabled account", func(t *testing.T) {
		r := newPrefixVfy(t)
		r.serviceSession()
		r.v.acct.accounts[vfyAlice] = authn.Account{ID: vfyAlice, Status: authn.StatusDisabled}
		r.register(testPrefix, func(context.Context, string, authn.ClientInfo) (bearer.Presented, error) {
			return presentedSecret(), nil
		})
		requireDenied(t, r.verify(testPrefix+"the-secret"))
	})

	t.Run("an absent account", func(t *testing.T) {
		r := newPrefixVfy(t)
		r.serviceSession()
		r.register(testPrefix, func(context.Context, string, authn.ClientInfo) (bearer.Presented, error) {
			p := presentedSecret()
			p.Account = authn.AccountID("acct-ghost")
			return p, nil
		})
		requireDenied(t, r.verify(testPrefix+"the-secret"))
	})

	t.Run("an unreadable account snapshot", func(t *testing.T) {
		r := newPrefixVfy(t)
		r.serviceSession()
		r.v.acct.err = errors.New("the account store is down")
		r.register(testPrefix, func(context.Context, string, authn.ClientInfo) (bearer.Presented, error) {
			return presentedSecret(), nil
		})
		got := r.verify(testPrefix + "the-secret")
		if outcomeOf(got) != verdict.Unavailable {
			t.Fatalf("the verdict is %s, want unavailable", outcomeOf(got))
		}
		if !errors.Is(causeOf(got), authn.ErrUnavailable) {
			t.Errorf("the cause %v does not wrap ErrUnavailable", causeOf(got))
		}
	})
}

// TestWithCheckSessionOffAPresentedCredentialReadsNoSession skips the session
// step and takes the bound tenant from the presented value, while the account
// snapshot still runs.
func TestWithCheckSessionOffAPresentedCredentialReadsNoSession(t *testing.T) {
	r := newPrefixVfy(t)
	r.serviceSession()
	r.v.st.setBool(checkSessionPath, false)
	r.v.sess.err = errors.New("the session store must not be read")
	r.v.sess.status.BoundTenant = "tenant-from-row"
	r.register(testPrefix, func(context.Context, string, authn.ClientInfo) (bearer.Presented, error) {
		return presentedSecret(), nil
	})

	got := r.verify(testPrefix + "the-secret")
	if outcomeOf(got) != verdict.Authenticated {
		t.Fatalf("with check-session off the presented credential is %s, want authenticated", outcomeOf(got))
	}
	p := principalOf(got)
	if p.BoundTenant != "tenant-row" {
		t.Errorf("the bound tenant is %q, want the presented tenant-row", p.BoundTenant)
	}
	if !p.AuthTime.Equal(r.v.clk.Now()) {
		t.Errorf("the auth time is %v, want the clock's now %v", p.AuthTime, r.v.clk.Now())
	}

	r = newPrefixVfy(t)
	r.serviceSession()
	r.v.st.setBool(checkSessionPath, false)
	r.v.acct.accounts[vfyAlice] = authn.Account{ID: vfyAlice, Status: authn.StatusDisabled}
	r.register(testPrefix, func(context.Context, string, authn.ClientInfo) (bearer.Presented, error) {
		return presentedSecret(), nil
	})
	requireDenied(t, r.verify(testPrefix+"the-secret"))
}

// TestDirectOnlyDeploymentAuthenticatesPresentedSecretsAndDeniesServiceJWTs
// checks that without a client_credentials handler a presented secret still
// authenticates while an earlier service JWT is denied.
func TestDirectOnlyDeploymentAuthenticatesPresentedSecretsAndDeniesServiceJWTs(t *testing.T) {
	r := newPrefixVfy(t)
	r.serviceSession()
	delete(r.v.p.grantsHandlers, grant.ClientCredentials)
	r.v.p.sealGrants()
	r.register(testPrefix, func(context.Context, string, authn.ClientInfo) (bearer.Presented, error) {
		return presentedSecret(), nil
	})

	if got := outcomeOf(r.verify(testPrefix + "the-secret")); got != verdict.Authenticated {
		t.Fatalf("presented secret outcome = %s, want authenticated", got)
	}
	requireDenied(t, r.v.verify(r.v.sign(serviceClaims("tenant-row"), r.v.header())))
}
