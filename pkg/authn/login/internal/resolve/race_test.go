package resolve

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/vislake/speed/pkg/authn"
)

type answer struct {
	res Result
	err error
}

func resolveTogether(e *env, n int, p authn.Proof) []answer {
	out := make([]answer, n)
	var wg sync.WaitGroup
	for i := range out {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := e.r.Resolve(context.Background(), Request{Proof: p, Purpose: authn.PurposeLogin})
			if err == nil && res.Pending != nil {
				res, err = e.r.Create(context.Background(), *res.Pending, fmt.Sprintf("racer-%d", i), passwordOf(*res.Pending), "")
			}
			out[i] = answer{res, err}
		}()
	}
	wg.Wait()
	return out
}

func checkOneAccount(t *testing.T, e *env, answers []answer, wantBound int) {
	t.Helper()
	var created, bound int
	var id authn.AccountID
	for i, a := range answers {
		if a.err != nil {
			t.Fatalf("login %d: %v", i, a.err)
		}
		if id == "" {
			id = a.res.Account
		}
		if a.res.Account != id {
			t.Errorf("login %d landed on %s, another landed on %s", i, a.res.Account, id)
		}
		switch a.res.Outcome {
		case OutcomeCreated:
			created++
		case OutcomeBound:
			bound++
		default:
			t.Errorf("login %d: outcome %v", i, a.res.Outcome)
		}
	}
	if created != 1 || bound != wantBound {
		t.Errorf("%d created and %d bound, want 1 and %d", created, bound, wantBound)
	}
	if live := e.s.live(); len(live) != 1 || live[0] != id {
		t.Errorf("accounts = %v, want only %s", live, id)
	}
}

// TestConcurrentFirstLoginMakesOneAccount checks that two concurrent social first
// logins bind one account, with one binding kept and nothing deleted.
func TestConcurrentFirstLoginMakesOneAccount(t *testing.T) {
	e := newEnv(t, withSignup(SignupOpen))
	gate := newRendezvous(2)
	e.s.beforeCreate = func(authn.CreateAccount) { gate.wait() }
	answers := resolveTogether(e, 2, social("github", "gh1", "", false))
	checkOneAccount(t, e, answers, 1)
	if len(e.s.deleted) != 0 {
		t.Errorf("deleted %v, want nothing: a first login writes one account in one Create", e.s.deleted)
	}
	if bs := e.s.bindingsOf(answers[0].res.Account); len(bs) != 1 {
		t.Errorf("bindings = %v, want one", bs)
	}
}

// TestConcurrentFirstLoginWithAnAddressMakesOneAccount checks that two concurrent logins open one
// account: the loser reads the winner's binding and signs in to that account. The loser is the
// login in slot 0, whose Create waits until the other has returned.
func TestConcurrentFirstLoginWithAnAddressMakesOneAccount(t *testing.T) {
	e := newEnv(t, withSignup(SignupOpen))
	gate := newRendezvous(2)
	var once sync.Once
	winnerReturned := make(chan struct{})
	e.s.beforeCreate = func(in authn.CreateAccount) {
		gate.wait()
		if in.Username == "racer-0" {
			<-winnerReturned
		}
	}
	e.s.afterCreate = func() {
		once.Do(func() { close(winnerReturned) })
	}
	answers := resolveTogether(e, 2, social("google", "g1", "ann@home.org", true))
	var created, bound int
	var winner authn.AccountID
	for i, a := range answers {
		if a.err != nil {
			t.Fatalf("login %d: %v; the loser must read the binding back and sign in", i, a.err)
		}
		switch a.res.Outcome {
		case OutcomeCreated:
			created++
			winner = a.res.Account
		case OutcomeBound:
			bound++
		default:
			t.Errorf("login %d: outcome %v, want one created and one bound", i, a.res.Outcome)
		}
	}
	if created != 1 || bound != 1 {
		t.Errorf("%d created and %d bound, want one of each", created, bound)
	}
	if winner == "" {
		t.Fatal("no login created the account")
	}
	for i, a := range answers {
		if a.res.Outcome == OutcomeBound && a.res.Account != winner {
			t.Errorf("login %d landed on %s, the created account is %s", i, a.res.Account, winner)
		}
	}
	if len(e.s.deleted) != 0 {
		t.Errorf("deleted %v, want nothing: a first login writes one account in one Create", e.s.deleted)
	}
	live := e.s.live()
	if len(live) != 1 {
		t.Fatalf("accounts = %v, want one", live)
	}
	if owner, ok := e.s.boundTo("google", "g1"); !ok || owner != live[0] {
		t.Errorf("the identity is bound to %q, want the surviving account %s", owner, live[0])
	}
	if bs := e.s.bindingsOf(live[0]); len(bs) != 1 {
		t.Errorf("bindings = %v, want one", bs)
	}
	held := false
	for _, idf := range e.s.identifiersOf(live[0]) {
		if idf.Kind == authn.IdentifierEmail && idf.Value == "ann@home.org" {
			held = true
		}
	}
	if !held {
		t.Errorf("the surviving account does not hold the address: %+v", e.s.identifiersOf(live[0]))
	}
}

// TestConcurrentFirstLoginOfAPhoneMakesOneAccount checks that two concurrent
// first logins of one phone open one account.
func TestConcurrentFirstLoginOfAPhoneMakesOneAccount(t *testing.T) {
	e := newEnv(t, withSignup(SignupOpen))
	gate := newRendezvous(2)
	e.s.beforeCreate = func(authn.CreateAccount) { gate.wait() }
	answers := resolveTogether(e, 2, phone("+8613800000001"))
	checkOneAccount(t, e, answers, 1)
}

// TestConcurrentEnterpriseFirstLoginMakesOneAccountAndOneMembership checks that
// two concurrent enterprise first logins open one account with one binding and
// one membership.
func TestConcurrentEnterpriseFirstLoginMakesOneAccountAndOneMembership(t *testing.T) {
	e := newEnv(t, withProvider(authn.ProvisioningJIT, false))
	gate := newRendezvous(2)
	e.s.beforeCreate = func(authn.CreateAccount) { gate.wait() }
	answers := resolveTogether(e, 2, enterprise("u1", "ann@acme.com"))
	checkOneAccount(t, e, answers, 1)
	live := e.s.live()
	if bs := e.s.bindingsOf(live[0]); len(bs) != 1 {
		t.Errorf("bindings = %v, want one", bs)
	}
	if len(e.s.membershipPuts) != 1 {
		t.Errorf("%d membership writes, want one: only the winner's account gets a membership", len(e.s.membershipPuts))
	}
	if _, ok := e.s.membershipOf(tenantAcme, live[0]); !ok {
		t.Error("the surviving account has no membership")
	}
}
