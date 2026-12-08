package resolve

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/vislake/speed/pkg/authn"
)

// indexedAnswer is one concurrent login's result, with the slot it belongs to.
type indexedAnswer struct {
	slot int
	answer
}

// TestAClaimRaceLoserSignsInToTheWinnersAccount holds that two concurrent claim
// logins of one identity both pass the username check and reach Create; the one
// whose Create fails with the username's uniqueness reads the binding back and
// signs in to the account the other made.
func TestAClaimRaceLoserSignsInToTheWinnersAccount(t *testing.T) {
	e := newEnv(t, withClaimProvider(authn.UsernameClaimPreferredUsername))
	proof := enterpriseWithUsername("u1", "ann@acme.com", "shared")

	var (
		mu       sync.Mutex
		arrived  int
		returned int
	)
	bothInCreate := newRendezvous(2)
	winnerCreated := make(chan struct{})

	e.s.beforeCreate = func(authn.CreateAccount) {
		mu.Lock()
		arrived++
		order := arrived
		mu.Unlock()
		// Both logins have passed the claim's username check and are now at Create.
		bothInCreate.wait()
		if order == 2 {
			// Let the first Create complete, then fail this one the way the
			// username's uniqueness would.
			<-winnerCreated
			mu.Lock()
			e.s.failCreate = authn.ErrAccountExists
			mu.Unlock()
		}
	}
	e.s.afterCreate = func() {
		mu.Lock()
		returned++
		order := returned
		mu.Unlock()
		if order == 1 {
			close(winnerCreated)
		}
	}
	results := make(chan indexedAnswer, 2)
	for slot := 0; slot < 2; slot++ {
		go func(slot int) {
			res, err := e.r.Resolve(context.Background(), Request{Proof: proof, Purpose: authn.PurposeLogin})
			results <- indexedAnswer{slot: slot, answer: answer{res: res, err: err}}
		}(slot)
	}

	answers := make([]answer, 2)
	for range 2 {
		r := <-results
		answers[r.slot] = r.answer
	}

	var winner authn.AccountID
	var created, bound int
	for _, a := range answers {
		if a.err != nil {
			t.Fatalf("login: %v; the loser must read the binding back and sign in to the winner", a.err)
		}
		switch a.res.Outcome {
		case OutcomeCreated:
			created++
			winner = a.res.Account
		case OutcomeBound:
			bound++
		default:
			t.Errorf("login: outcome %v, want one created and one bound", a.res.Outcome)
		}
	}
	if created != 1 || bound != 1 {
		t.Errorf("%d created and %d bound, want one of each", created, bound)
	}
	if winner == "" {
		t.Fatal("no login created the account")
	}
	for _, a := range answers {
		if a.res.Outcome == OutcomeBound && a.res.Account != winner {
			t.Errorf("the loser landed on %s, the created account is %s", a.res.Account, winner)
		}
	}
}

// TestAClaimPreCheckReadsTheBindingBack holds that a claim username the
// pre-check finds held is read back to its binding: the login signs in to the
// account the identity is bound to, rather than answering the username is taken.
// The winner has committed its account and binding, so this is the claim
// strategy itself reading the binding the race already decided.
func TestAClaimPreCheckReadsTheBindingBack(t *testing.T) {
	e := newEnv(t, withClaimProvider(authn.UsernameClaimPreferredUsername))
	const claimed = "shared"
	winner := e.s.seed(t, seed{
		id: "winner", status: authn.StatusActive, username: claimed,
		bindings: [][2]string{{"oidc:" + idpAcme, "u1"}},
		tenants:  []string{tenantAcme},
	})
	ext := &authn.External{
		Provider: "oidc:" + idpAcme, Subject: "u1", Email: "ann@acme.com", Tenant: tenantAcme,
		PreferredUsername: claimed,
	}

	res, err := e.r.claimEnterprise(context.Background(), e.s.providers[idpAcme], ext, nil)
	if err != nil {
		t.Fatalf("the claim login = %v; a held claim whose identity is bound signs in, it is not a taken username", err)
	}
	if res.Account != winner || res.Outcome != OutcomeBound {
		t.Errorf("the claim login = %+v, want the bound account %s as OutcomeBound", res, winner)
	}
}

// TestAnAddressTakenDuringCreateSignsInToTheBoundAccount holds that a Create
// failing with ErrContactTaken is read back to its binding: the login signs in
// to the account a concurrent link left holding the address.
func TestAnAddressTakenDuringCreateSignsInToTheBoundAccount(t *testing.T) {
	e := newEnv(t, withSignup(SignupOpen))
	link := authn.ExternalLink{Provider: "google", Subject: "g1", Email: "ann@home.org", EmailVerified: true}

	pending, err := e.pending(social("google", "g1", "ann@home.org", true))
	if err != nil || pending.Pending == nil {
		t.Fatalf("Resolve = %+v, %v, want a pending signup", pending, err)
	}

	var winner authn.AccountID
	e.s.beforeCreate = func(authn.CreateAccount) {
		// Between the resolution and the write, another account takes the
		// address but not yet the identity.
		winner = e.s.seed(e.t, seed{id: "winner", status: authn.StatusActive, email: "ann@home.org", emailVia: "idp:google"})
	}
	e.s.afterCreate = func() {
		// A concurrent link binds the identity to that account before Create returns.
		_ = adminView{s: e.s}.LinkExternal(context.Background(), winner, link)
	}

	res, err := e.r.Create(context.Background(), *pending.Pending, "loser", passwordOf(*pending.Pending), "")
	if err != nil {
		t.Fatalf("Create = %v; the identity is bound by the time Create returns, so the login signs in", err)
	}
	if res.Account != winner || res.Outcome != OutcomeBound {
		t.Errorf("Create = %+v, want the bound account %s as OutcomeBound", res, winner)
	}
}

// TestAPendingSignupAnsweredAHeldUsernameSignsInToTheBoundAccount holds that a
// pending signup whose answered username another account holds signs in to the
// account this identity is already bound to.
func TestAPendingSignupAnsweredAHeldUsernameSignsInToTheBoundAccount(t *testing.T) {
	e := newEnv(t, withSignup(SignupOpen))
	firstPending, err := e.pending(social("google", "g1", "", false))
	if err != nil || firstPending.Pending == nil {
		t.Fatalf("Resolve = %+v, %v, want a pending signup", firstPending, err)
	}
	secondPending, err := e.pending(social("google", "g1", "", false))
	if err != nil || secondPending.Pending == nil {
		t.Fatalf("Resolve = %+v, %v, want a second pending signup", secondPending, err)
	}
	first, err := e.r.Create(context.Background(), *firstPending.Pending, "chosen", passwordOf(*firstPending.Pending), "")
	if err != nil || first.Outcome != OutcomeCreated {
		t.Fatalf("the first pending signup = %+v, %v, want an account", first, err)
	}
	second, err := e.r.Create(context.Background(), *secondPending.Pending, "chosen", passwordOf(*secondPending.Pending), "")
	if err != nil {
		t.Fatalf("the second pending signup = %v; a held username whose identity is bound signs in", err)
	}
	if second.Account != first.Account || second.Outcome != OutcomeBound {
		t.Errorf("the second pending signup = %+v, want the bound account %s as OutcomeBound", second, first.Account)
	}
}

// TestTheClaimPreCheckRefusesADisabledBoundAccount holds that the claim
// pre-check's read-back checks the bound account can log in.
func TestTheClaimPreCheckRefusesADisabledBoundAccount(t *testing.T) {
	e := newEnv(t, withClaimProvider(authn.UsernameClaimPreferredUsername))
	const claimed = "shared"
	winner := e.s.seed(t, seed{
		id: "disabled-winner", status: authn.StatusDisabled, username: claimed,
		bindings: [][2]string{{"oidc:" + idpAcme, "u1"}}, tenants: []string{tenantAcme},
	})
	ext := &authn.External{
		Provider: "oidc:" + idpAcme, Subject: "u1", Email: "ann@acme.com", Tenant: tenantAcme,
		PreferredUsername: claimed,
	}
	if _, err := e.r.claimEnterprise(context.Background(), e.s.providers[idpAcme], ext, nil); !errors.Is(err, authn.ErrAccountUnavailable) {
		t.Fatalf("the claim login = %v, want ErrAccountUnavailable", err)
	}
	if live := e.s.live(); len(live) != 1 || live[0] != winner {
		t.Errorf("accounts = %v, want only the disabled winner %s", live, winner)
	}
}

// TestTheCreateReadbackRefusesADisabledBoundAccount holds that the Create
// read-back checks the bound account can log in.
func TestTheCreateReadbackRefusesADisabledBoundAccount(t *testing.T) {
	e := newEnv(t, withSignup(SignupOpen))
	pending, err := e.pending(social("google", "g1", "", false))
	if err != nil || pending.Pending == nil {
		t.Fatalf("Resolve = %+v, %v, want a pending signup", pending, err)
	}
	winner := e.s.seed(t, seed{
		id: "disabled-winner", status: authn.StatusDisabled,
		bindings: [][2]string{{"google", "g1"}},
	})
	_, err = e.r.Create(context.Background(), *pending.Pending, "chosen", passwordOf(*pending.Pending), "")
	if !errors.Is(err, authn.ErrAccountUnavailable) {
		t.Fatalf("Create = %v, want ErrAccountUnavailable", err)
	}
	if live := e.s.live(); len(live) != 1 || live[0] != winner {
		t.Errorf("accounts = %v, want only the disabled winner %s", live, winner)
	}
}

// TestTheCreateReadbackReturnsAReadFailure holds that a binding read that fails
// after Create rolled back is the login's failure, not "no binding".
func TestTheCreateReadbackReturnsAReadFailure(t *testing.T) {
	e := newEnv(t, withSignup(SignupOpen))
	pending, err := e.pending(social("google", "g1", "", false))
	if err != nil || pending.Pending == nil {
		t.Fatalf("Resolve = %+v, %v, want a pending signup", pending, err)
	}
	e.s.seed(t, seed{id: "winner", status: authn.StatusActive, bindings: [][2]string{{"google", "g1"}}})
	boom := errors.New("binding store down")
	e.s.failByExt = boom
	if _, err := e.r.Create(context.Background(), *pending.Pending, "chosen", passwordOf(*pending.Pending), ""); !errors.Is(err, boom) {
		t.Fatalf("Create = %v, want the binding read's failure", err)
	}
}

// TestTheClaimPreCheckReturnsAReadFailure holds that a binding read that fails
// before the claim pre-check answers is the login's failure, not a taken name.
func TestTheClaimPreCheckReturnsAReadFailure(t *testing.T) {
	e := newEnv(t, withClaimProvider(authn.UsernameClaimPreferredUsername))
	const claimed = "shared"
	e.s.seed(t, seed{
		id: "winner", status: authn.StatusActive, username: claimed,
		bindings: [][2]string{{"oidc:" + idpAcme, "u1"}}, tenants: []string{tenantAcme},
	})
	boom := errors.New("binding store down")
	e.s.failByExt = boom
	ext := &authn.External{
		Provider: "oidc:" + idpAcme, Subject: "u1", Email: "ann@acme.com", Tenant: tenantAcme,
		PreferredUsername: claimed,
	}
	if _, err := e.r.claimEnterprise(context.Background(), e.s.providers[idpAcme], ext, nil); !errors.Is(err, boom) {
		t.Fatalf("the claim login = %v, want the binding read's failure", err)
	}
}

// TestThePendingSignupReadbackRefusesADisabledBoundAccount holds that the
// pending signup's username pre-check checks the bound account can log in.
func TestThePendingSignupReadbackRefusesADisabledBoundAccount(t *testing.T) {
	e := newEnv(t, withSignup(SignupOpen))
	pending, err := e.pending(social("google", "g1", "", false))
	if err != nil || pending.Pending == nil {
		t.Fatalf("Resolve = %+v, %v, want a pending signup", pending, err)
	}
	winner := e.s.seed(t, seed{
		id: "disabled-winner", status: authn.StatusDisabled, username: "chosen",
		bindings: [][2]string{{"google", "g1"}},
	})
	_, err = e.r.Create(context.Background(), *pending.Pending, "chosen", passwordOf(*pending.Pending), "")
	if !errors.Is(err, authn.ErrAccountUnavailable) {
		t.Fatalf("Create = %v, want ErrAccountUnavailable", err)
	}
	if live := e.s.live(); len(live) != 1 || live[0] != winner {
		t.Errorf("accounts = %v, want only the disabled winner %s", live, winner)
	}
}

// TestThePendingSignupReadbackReturnsAReadFailure holds that a binding read
// that fails during the pending username pre-check is the login's failure, not
// a taken username.
func TestThePendingSignupReadbackReturnsAReadFailure(t *testing.T) {
	e := newEnv(t, withSignup(SignupOpen))
	pending, err := e.pending(social("google", "g1", "", false))
	if err != nil || pending.Pending == nil {
		t.Fatalf("Resolve = %+v, %v, want a pending signup", pending, err)
	}
	e.s.seed(t, seed{
		id: "winner", status: authn.StatusActive, username: "chosen",
		bindings: [][2]string{{"google", "g1"}},
	})
	boom := errors.New("binding store down")
	e.s.failByExt = boom
	if _, err := e.r.Create(context.Background(), *pending.Pending, "chosen", passwordOf(*pending.Pending), ""); !errors.Is(err, boom) {
		t.Fatalf("Create = %v, want the binding read's failure", err)
	}
}
