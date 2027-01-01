package egress

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"
)

// MaxBodyBytes is the response body cap of a client whose
// [Options].MaxBodyBytes is zero: 1 MiB.
const MaxBodyBytes = 1 << 20

// maxRedirects is the most redirects [RedirectSameOrigin] follows in one call.
const maxRedirects = 10

// maxHeaderBytes is the most a response's header block may carry.
const maxHeaderBytes = 64 << 10

var (
	// ErrDestinationDenied is the failure of a connection attempt to an address
	// that is not public unicast, the same failure for a literal, a name that
	// resolves to it, or one record among several.
	ErrDestinationDenied = errors.New("egress: destination address is not permitted")

	// ErrSchemeNotHTTPS is the failure of a request whose URL scheme is not
	// https. No connection has been opened when it is returned.
	ErrSchemeNotHTTPS = errors.New("egress: only https requests are permitted")

	// ErrBodyTooLarge is the read error of a response body that carries more
	// than the client's cap.
	ErrBodyTooLarge = errors.New("egress: response body exceeds the size limit")

	// ErrRedirectRefused is the failure of a call under [RedirectSameOrigin]
	// whose redirect leads to another origin or past the tenth redirect. The
	// call returns the redirect response, its body closed, with the error.
	ErrRedirectRefused = errors.New("egress: redirect not followed")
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
	// AllowLoopback admits connections to loopback addresses, for development
	// against an identity provider running on the same machine. Set alone, it
	// leaves every other non-public address refused.
	AllowLoopback bool

	// AllowPrivate admits connections to private addresses as well, for a
	// caller whose peer is declared to live on an internal network: 10.0.0.0/8,
	// 172.16.0.0/12, 192.168.0.0/16, 100.64.0.0/10, 127.0.0.0/8, fc00::/7 and
	// ::1/128. It contains AllowLoopback; with both set the client admits the
	// union, which is the same set. The whole link-local range (169.254.0.0/16
	// and fe80::/10), unspecified, multicast, documentation and the other
	// reserved blocks stay refused, and so do private addresses written inside
	// NAT64 or 6to4. A few cloud metadata hosts inside the opened ranges are
	// refused too, those the platforms' documentation names and the package
	// lists; any other metadata endpoint is outside what the option guarantees.
	AllowPrivate bool

	// RootCAs is the pool the peer's certificate is verified against, replacing
	// the transport's default of the system roots; nil means the system roots,
	// [RootCAsFromFile] appends to them, and verification is never switched off.
	RootCAs *x509.CertPool

	// MaxBodyBytes is the most a response body may carry, whatever its
	// status; zero means [MaxBodyBytes]. [New] panics on a negative value.
	MaxBodyBytes int64

	// Redirect is what the client does with a redirect; the zero value is
	// [RedirectNone]. [New] panics on a value that is not declared.
	Redirect Redirect
}

// New returns the restricted client; see the package documentation for what it
// refuses. The client carries no total timeout, so each call takes its deadline
// from its context.
func New(o Options) *http.Client {
	return build(o, hooks{})
}

type hooks struct {
	// lookup resolves a host name; nil means the system resolver.
	lookup func(ctx context.Context, host string) ([]netip.Addr, error)

	// control wraps the connection-time judgement; nil leaves it as it is.
	control func(next controlFunc) controlFunc
}

type controlFunc = func(network, address string, c syscall.RawConn) error

func build(o Options, h hooks) *http.Client {
	limit := bodyLimit(o.MaxBodyBytes)
	checkRedirect := redirectCheck(o.Redirect)
	lookup := h.lookup
	if lookup == nil {
		lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	control := judgeFor(o)
	if h.control != nil {
		control = h.control(control)
	}
	dialer := &net.Dialer{Control: control}

	transport := &http.Transport{
		// A nil Proxy means a direct connection, whatever the environment
		// says: through a proxy the judgement would see the proxy.
		Proxy:                  nil,
		DialContext:            dialAll(dialer, lookup),
		ForceAttemptHTTP2:      true,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: o.RootCAs},
		TLSHandshakeTimeout:    10 * time.Second,
		ExpectContinueTimeout:  time.Second,
		MaxResponseHeaderBytes: maxHeaderBytes,
		MaxIdleConns:           32,
		MaxIdleConnsPerHost:    2,
		IdleConnTimeout:        90 * time.Second,
	}

	return &http.Client{
		Transport:     &guarded{next: transport, limit: limit},
		CheckRedirect: checkRedirect,
	}
}

func bodyLimit(n int64) int64 {
	switch {
	case n < 0:
		panic(fmt.Sprintf("egress: Options.MaxBodyBytes is negative: %d", n))
	case n == 0:
		return MaxBodyBytes
	}
	return n
}

func redirectCheck(r Redirect) func(*http.Request, []*http.Request) error {
	switch r {
	case RedirectNone:
		return func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	case RedirectSameOrigin:
		return followSameOrigin
	}
	panic(fmt.Sprintf("egress: Options.Redirect is not a declared policy: %d", r))
}

func followSameOrigin(req *http.Request, via []*http.Request) error {
	if len(via) > maxRedirects {
		return fmt.Errorf("%w: more than %d redirects", ErrRedirectRefused, maxRedirects)
	}
	if !sameOrigin(via[0].URL, req.URL) {
		return fmt.Errorf("%w: the target is not the origin of the first request", ErrRedirectRefused)
	}
	return nil
}

func sameOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && asciiFoldEqual(a.Hostname(), b.Hostname()) && effectivePort(a) == effectivePort(b)
}

// asciiFoldEqual folds ASCII letters only: Unicode folding would equate hosts
// such as xσ.example and xς.example that IDNA maps to different names.
func asciiFoldEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		if lowerASCII(a[i]) != lowerASCII(b[i]) {
			return false
		}
	}
	return true
}

func lowerASCII(c byte) byte {
	if 'A' <= c && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" || u.Scheme != "https" {
		return p
	}
	return "443"
}

// judgeFor is the connection-time check for the switches of o. The address it
// receives is the one the socket is about to connect to, so it cannot be told
// one thing and connect to another. An address that does not parse is refused.
func judgeFor(o Options) controlFunc {
	return func(network, address string, _ syscall.RawConn) error {
		switch network {
		case "tcp", "tcp4", "tcp6":
		default:
			return fmt.Errorf("%w: network %q", ErrDestinationDenied, network)
		}
		ap, err := netip.ParseAddrPort(address)
		if err != nil || !admit(ap.Addr(), o.AllowLoopback, o.AllowPrivate) {
			return ErrDestinationDenied
		}
		return nil
	}
}

// dialAll resolves the host and connects to its addresses one after the other,
// judging only the resolved address; the dial context net/http supplies carries
// neither the call's deadline nor its cancellation, which [guarded] restores.
func dialAll(dialer *net.Dialer, lookup func(context.Context, string) ([]netip.Addr, error)) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		ctx, release := endWithCall(ctx)
		defer release()
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		addrs, err := resolve(ctx, lookup, host)
		if err != nil {
			return nil, err
		}

		var errs []error
		for i, addr := range addrs {
			if err := ctx.Err(); err != nil {
				errs = append(errs, err)
				break
			}
			attempt, cancel := shareOfDeadline(ctx, len(addrs)-i)
			conn, err := dialer.DialContext(attempt, network, net.JoinHostPort(addr.String(), port))
			cancel()
			if err == nil {
				return conn, nil
			}
			errs = append(errs, err)
		}
		return nil, errors.Join(errs...)
	}
}

type callKey struct{}

// endWithCall returns ctx bounded by the call it was started for: it ends when
// the call ends and carries its deadline, and a context with no call is
// returned unchanged. Release is called when the dial is over.
func endWithCall(ctx context.Context) (context.Context, context.CancelFunc) {
	call, ok := ctx.Value(callKey{}).(context.Context)
	if !ok {
		return ctx, func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(call, cancel)
	release := func() {
		stop()
		cancel()
	}
	if deadline, ok := call.Deadline(); ok {
		var cancelDeadline context.CancelFunc
		ctx, cancelDeadline = context.WithDeadline(ctx, deadline)
		return ctx, func() {
			cancelDeadline()
			release()
		}
	}
	return ctx, release
}

func resolve(ctx context.Context, lookup func(context.Context, string) ([]netip.Addr, error), host string) ([]netip.Addr, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{addr}, nil
	}
	addrs, err := lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("egress: no addresses for host %q", host)
	}
	return addrs, nil
}

// shareOfDeadline bounds one attempt to an equal share of what is left of the
// context's deadline, so that an unreachable first address cannot spend the
// time the later ones need. A context without a deadline is passed on as it is.
func shareOfDeadline(ctx context.Context, remaining int) (context.Context, context.CancelFunc) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, time.Until(deadline)/time.Duration(remaining))
}

type guarded struct {
	next  http.RoundTripper
	limit int64
}

func (g *guarded) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL == nil || req.URL.Scheme != "https" {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, ErrSchemeNotHTTPS
	}
	// The transport hands the dial a context detached from the request's.
	req = req.WithContext(context.WithValue(req.Context(), callKey{}, req.Context()))
	resp, err := g.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	resp.Body = &cappedBody{body: resp.Body, left: g.limit}
	return resp, nil
}

// CloseIdleConnections closes the idle connections of the transport behind the
// guard, which [http.Client.CloseIdleConnections] finds through this method.
func (g *guarded) CloseIdleConnections() {
	if c, ok := g.next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

// cappedBody fails the read that would deliver the byte past its cap. The bytes
// up to the cap are delivered first, so a reader sees the error only after the
// permitted part and never a silently shortened body.
type cappedBody struct {
	body io.ReadCloser
	left int64
	err  error
}

func (b *cappedBody) Read(p []byte) (int, error) {
	if b.err != nil {
		return 0, b.err
	}
	// One byte beyond what is left is read, to tell a body that ends at the
	// cap from one that goes past it; the comparison is written so that a cap
	// of math.MaxInt64 does not overflow.
	if int64(len(p))-1 > b.left {
		p = p[:b.left+1]
	}
	n, err := b.body.Read(p)
	if int64(n) > b.left {
		n = int(b.left)
		b.left = 0
		b.err = ErrBodyTooLarge
		return n, b.err
	}
	b.left -= int64(n)
	return n, err
}

func (b *cappedBody) Close() error {
	return b.body.Close()
}
