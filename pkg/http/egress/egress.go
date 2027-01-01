// Package egress builds the restricted outbound HTTP client for requests whose
// destination an outside party decides. The client speaks https only, connects
// only to public unicast addresses unless an option opens loopback or the
// private ranges, verifies certificates, uses no proxy, caps response bodies
// and takes the deadline of each call from its context.
//
// The restrictions live in the client's Transport and the redirect policy in
// its CheckRedirect: a caller may wrap the Transport from outside, such as to
// carry a trace, but replacing either drops what it carries. To trust a
// private certificate authority besides the system roots, append it to the
// pool [x509.SystemCertPool] returns and set that pool as [Options].RootCAs.
package egress

import (
	"crypto/x509"
	"fmt"
	"net/http"

	internal "github.com/vislake/speed/pkg/internal/egress"
)

var (
	// ErrDestinationDenied is the failure of a connection attempt to an address
	// the options do not admit.
	ErrDestinationDenied = internal.ErrDestinationDenied

	// ErrSchemeNotHTTPS is the failure of a request whose URL scheme is not
	// https, returned before a connection is opened.
	ErrSchemeNotHTTPS = internal.ErrSchemeNotHTTPS

	// ErrBodyTooLarge is the read error of a response body that carries more
	// than the client's cap.
	ErrBodyTooLarge = internal.ErrBodyTooLarge

	// ErrRedirectRefused is the failure of a call under [RedirectSameOrigin]
	// whose redirect leads to another origin or past the tenth redirect. The
	// call returns the redirect response, its body closed, with the error.
	ErrRedirectRefused = internal.ErrRedirectRefused
)

// Redirect is what a client does with a redirect response.
type Redirect int

const (
	// RedirectNone hands the redirect response back as it is and makes no
	// second request. It is the zero value.
	RedirectNone Redirect = iota

	// RedirectSameOrigin follows a redirect whose target has the origin of
	// the call's first request: the same scheme, the same host with its ASCII
	// letters compared without regard to case and every other byte as it is,
	// and the same port, a missing one counting as the scheme's default. It
	// follows at most ten in one call, and each request it makes is judged
	// like the first.
	RedirectSameOrigin
)

// Options configures [New]. The zero value is the production client.
type Options struct {
	// AllowLoopback admits loopback addresses, 127.0.0.0/8 and ::1, and
	// nothing else.
	AllowLoopback bool

	// AllowPrivate admits the private ranges as well: 10.0.0.0/8,
	// 172.16.0.0/12, 192.168.0.0/16, 100.64.0.0/10, 127.0.0.0/8, fc00::/7 and
	// ::1/128. The whole link-local range (169.254.0.0/16 and fe80::/10),
	// unspecified, multicast, documentation and the other reserved blocks stay
	// refused, and so do private addresses written inside NAT64 or 6to4. The
	// known cloud metadata hosts inside the opened ranges stay refused; a
	// metadata endpoint not on that list is outside what the option guarantees.
	AllowPrivate bool

	// RootCAs is the pool the peer's certificate is verified against, in
	// place of the system roots; nil means the system roots. Verification is
	// never switched off.
	RootCAs *x509.CertPool

	// MaxBodyBytes is the most a response body may carry, whatever its
	// status; zero means 1 MiB. [New] panics on a negative value.
	MaxBodyBytes int64

	// Redirect is what the client does with a redirect; the zero value is
	// [RedirectNone]. [New] panics on a value that is not declared.
	Redirect Redirect
}

// New returns the restricted client. It carries no total timeout, so each call
// takes its deadline from its context.
func New(o Options) *http.Client {
	return internal.New(internal.Options{
		AllowLoopback: o.AllowLoopback,
		AllowPrivate:  o.AllowPrivate,
		RootCAs:       o.RootCAs,
		MaxBodyBytes:  o.MaxBodyBytes,
		Redirect:      redirectOf(o.Redirect),
	})
}

func redirectOf(r Redirect) internal.Redirect {
	switch r {
	case RedirectNone:
		return internal.RedirectNone
	case RedirectSameOrigin:
		return internal.RedirectSameOrigin
	}
	panic(fmt.Sprintf("egress: Options.Redirect is not a declared policy: %d", r))
}
