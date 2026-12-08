package sso

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/vislake/speed/pkg/authn"
)

func notFoundDNS(name string) error {
	return &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}

func timeoutDNS(name string) error {
	return &net.DNSError{Err: "i/o timeout", Name: name, IsTimeout: true}
}

// TestVerifyDomainAnswersNoClaimForAMalformedDomainWithoutALookup checks that a domain that does not normalize is answered as a missing claim, before any lookup.
func TestVerifyDomainAnswersNoClaimForAMalformedDomainWithoutALookup(t *testing.T) {
	r := newRigSQLite(t)
	idp := r.putOIDC("tenant-a", "idp")
	lookups := 0
	r.p.lookup = func(context.Context, string) ([]string, error) {
		lookups++
		return nil, nil
	}

	err := r.p.VerifyDomain(context.Background(), idp.ID, "a b")
	if !errors.Is(err, authn.ErrDomainClaimNotFound) {
		t.Errorf("VerifyDomain of a malformed domain returned %v, want ErrDomainClaimNotFound", err)
	}
	if lookups != 0 {
		t.Errorf("VerifyDomain looked up %d times for a domain that does not normalize, want none", lookups)
	}
}

// TestVerifyDomainAnswersVerificationFailedForRecordsWithoutTheToken checks that a resolved lookup whose records lack the token is the verification-failed answer and changes nothing.
func TestVerifyDomainAnswersVerificationFailedForRecordsWithoutTheToken(t *testing.T) {
	r := newRigSQLite(t)
	idp := r.putOIDC("tenant-a", "idp")
	if _, err := r.p.ClaimDomain(context.Background(), idp.ID, "example.com"); err != nil {
		t.Fatalf("ClaimDomain: %v", err)
	}
	r.txt[txtName("example.com")] = []string{"speed-authn=another-token"}

	err := r.p.VerifyDomain(context.Background(), idp.ID, "example.com")
	if !errors.Is(err, authn.ErrDomainVerificationFailed) {
		t.Errorf("VerifyDomain with records lacking the token returned %v, want ErrDomainVerificationFailed", err)
	}
	if r.verifyState(idp.ID, "example.com") {
		t.Error("a verification without a matching record marked the claim verified")
	}
}

// TestVerifyDomainTreatsTheResolversNotFoundAnswerAsNoRecord checks that a lookup answered with no such name is a resolved lookup with no records, not a dependency failure.
func TestVerifyDomainTreatsTheResolversNotFoundAnswerAsNoRecord(t *testing.T) {
	r := newRigSQLite(t)
	idp := r.putOIDC("tenant-a", "idp")
	if _, err := r.p.ClaimDomain(context.Background(), idp.ID, "example.com"); err != nil {
		t.Fatalf("ClaimDomain: %v", err)
	}
	r.txtErr[txtName("example.com")] = notFoundDNS(txtName("example.com"))

	err := r.p.VerifyDomain(context.Background(), idp.ID, "example.com")
	if !errors.Is(err, authn.ErrDomainVerificationFailed) {
		t.Errorf("VerifyDomain over the resolver's not-found answer returned %v, want ErrDomainVerificationFailed", err)
	}
	if r.verifyState(idp.ID, "example.com") {
		t.Error("a verification over the resolver's not-found answer marked the claim verified")
	}
}

// TestVerifyDomainKeepsAFailedLookupUnavailable checks that a timeout or another resolver failure stays the unavailable answer and changes nothing.
func TestVerifyDomainKeepsAFailedLookupUnavailable(t *testing.T) {
	r := newRigSQLite(t)
	idp := r.putOIDC("tenant-a", "idp")
	if _, err := r.p.ClaimDomain(context.Background(), idp.ID, "example.com"); err != nil {
		t.Fatalf("ClaimDomain: %v", err)
	}
	r.txtErr[txtName("example.com")] = timeoutDNS(txtName("example.com"))

	err := r.p.VerifyDomain(context.Background(), idp.ID, "example.com")
	if !errors.Is(err, authn.ErrUnavailable) {
		t.Errorf("VerifyDomain over a timeout returned %v, want ErrUnavailable", err)
	}
	if errors.Is(err, authn.ErrDomainVerificationFailed) {
		t.Errorf("VerifyDomain over a timeout returned %v, which reads as a verification failure", err)
	}
	if r.verifyState(idp.ID, "example.com") {
		t.Error("a failed lookup marked the claim verified")
	}
}

// TestVerifyDomainKeepsAServerFailureUnavailable checks that a resolver failure that is neither the not-found answer nor a timeout stays a failed lookup: the verification answers unavailable and reverification keeps the verification.
func TestVerifyDomainKeepsAServerFailureUnavailable(t *testing.T) {
	r := newRigSQLite(t)
	idp := r.putOIDC("tenant-a", "idp")
	token, err := r.p.ClaimDomain(context.Background(), idp.ID, "example.com")
	if err != nil {
		t.Fatalf("ClaimDomain: %v", err)
	}
	r.publishTXT("example.com", token)
	if err = r.p.VerifyDomain(context.Background(), idp.ID, "example.com"); err != nil {
		t.Fatalf("VerifyDomain: %v", err)
	}
	r.txtErr[txtName("example.com")] = &net.DNSError{
		Err: "server misbehaving", Name: txtName("example.com"), IsTemporary: true,
	}

	err = r.p.VerifyDomain(context.Background(), idp.ID, "example.com")
	if !errors.Is(err, authn.ErrUnavailable) {
		t.Errorf("VerifyDomain over a server failure returned %v, want ErrUnavailable", err)
	}
	if errors.Is(err, authn.ErrDomainVerificationFailed) {
		t.Errorf("VerifyDomain over a server failure returned %v, which reads as a verification failure", err)
	}
	if err = r.p.ReverifyDomains(context.Background(), idp.ID); err == nil {
		t.Fatal("ReverifyDomains over a server failure returned no error")
	}
	if !r.verifyState(idp.ID, "example.com") {
		t.Error("a server failure withdrew the verification")
	}
}

// TestClaimDomainRefusesAMalformedDomainAsInvalidArgument checks that the claim of a domain that does not normalize is the invalid-argument class the management route answers 400.
func TestClaimDomainRefusesAMalformedDomainAsInvalidArgument(t *testing.T) {
	r := newRigSQLite(t)
	idp := r.putOIDC("tenant-a", "idp")

	if _, err := r.p.ClaimDomain(context.Background(), idp.ID, "a b"); !errors.Is(err, authn.ErrInvalidArgument) {
		t.Errorf("ClaimDomain of a malformed domain returned %v, want ErrInvalidArgument", err)
	}
	if r.count(domainTable) != 0 {
		t.Error("a refused claim wrote a row")
	}
}

// TestRemoveDomainIgnoresAMalformedDomain checks that a domain that does not normalize removes nothing and is not an error.
func TestRemoveDomainIgnoresAMalformedDomain(t *testing.T) {
	r := newRigSQLite(t)
	idp := r.putOIDC("tenant-a", "idp")
	if _, err := r.p.ClaimDomain(context.Background(), idp.ID, "example.com"); err != nil {
		t.Fatalf("ClaimDomain: %v", err)
	}

	if err := r.p.RemoveDomain(context.Background(), idp.ID, "a b"); err != nil {
		t.Fatalf("RemoveDomain of a malformed domain returned %v, want nil", err)
	}
	if r.count(domainTable) != 1 {
		t.Errorf("the claims held after a malformed removal = %d, want the one untouched claim", r.count(domainTable))
	}
}

// TestReverifyWithdrawsADomainTheResolverNoLongerFinds checks that the resolver's not-found answer withdraws the verification and publishes the change.
func TestReverifyWithdrawsADomainTheResolverNoLongerFinds(t *testing.T) {
	r := newRigSQLite(t)
	idp := r.putOIDC("tenant-a", "idp")
	token, err := r.p.ClaimDomain(context.Background(), idp.ID, "example.com")
	if err != nil {
		t.Fatalf("ClaimDomain: %v", err)
	}
	r.publishTXT("example.com", token)
	if err = r.p.VerifyDomain(context.Background(), idp.ID, "example.com"); err != nil {
		t.Fatalf("VerifyDomain: %v", err)
	}
	delete(r.txt, txtName("example.com"))
	r.txtErr[txtName("example.com")] = notFoundDNS(txtName("example.com"))

	if err = r.p.ReverifyDomains(context.Background(), idp.ID); err != nil {
		t.Fatalf("ReverifyDomains over the resolver's not-found answer returned %v, want nil", err)
	}
	if r.verifyState(idp.ID, "example.com") {
		t.Error("a domain the resolver no longer finds is still verified")
	}
	if got := r.bus.changes(idp.ID); !hasChange(got, changeDomainUnverified) {
		t.Errorf("the changes are %v, want domain-unverified", got)
	}
}

// TestReverifyKeepsAVerificationWhenTheLookupTimesOut checks that a failed lookup keeps the verification and is returned.
func TestReverifyKeepsAVerificationWhenTheLookupTimesOut(t *testing.T) {
	r := newRigSQLite(t)
	idp := r.putOIDC("tenant-a", "idp")
	token, err := r.p.ClaimDomain(context.Background(), idp.ID, "example.com")
	if err != nil {
		t.Fatalf("ClaimDomain: %v", err)
	}
	r.publishTXT("example.com", token)
	if err = r.p.VerifyDomain(context.Background(), idp.ID, "example.com"); err != nil {
		t.Fatalf("VerifyDomain: %v", err)
	}
	r.txtErr[txtName("example.com")] = timeoutDNS(txtName("example.com"))

	if err = r.p.ReverifyDomains(context.Background(), idp.ID); err == nil {
		t.Fatal("ReverifyDomains over a timeout returned no error")
	}
	if !r.verifyState(idp.ID, "example.com") {
		t.Error("a timed-out lookup withdrew the verification")
	}
}
