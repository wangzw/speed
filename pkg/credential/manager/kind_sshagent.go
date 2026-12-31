package manager

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/vislake/speed/pkg/credential"
)

// The registered fields of the ssh-agent kind.
const (
	sshAgentFieldAgent        = "agent"
	sshAgentFieldFingerprints = "fingerprints"
)

// sshAgentTimeout bounds one connection to a host agent, from the dial to the
// last reply, whatever the deadline of the caller's context.
const sshAgentTimeout = 30 * time.Second

// sshAgentSigner is the Signer of the built-in ssh-agent kind: the credential
// names an agent the configuration declares under agents.<name>, and the
// module forwards to that agent's socket. It holds no secret and keeps no
// connection between calls.
type sshAgentSigner struct{}

func newSSHAgentSigner(*manager) credential.Signer { return sshAgentSigner{} }

// Check answers an error wrapping credential.ErrInvalidSpec for a credential
// owned by a user, an agent the configuration does not declare, a tenant the
// agent's tenants list leaves out, or a fingerprints field that is not a list
// of SHA-256 fingerprints. It connects to nothing.
func (sshAgentSigner) Check(_ context.Context, s credential.Support, owner credential.Owner, fields map[string][]byte) error {
	if owner.User != "" {
		return fmt.Errorf("%w: ssh-agent: a credential of this kind belongs to the tenant, not to a user",
			credential.ErrInvalidSpec)
	}
	name := string(fields[sshAgentFieldAgent])
	if name == "" {
		return fmt.Errorf("%w: ssh-agent: %s is missing", credential.ErrInvalidSpec, sshAgentFieldAgent)
	}
	if !validAgentName(name) {
		return fmt.Errorf("%w: ssh-agent: %q is not a legal agent name", credential.ErrInvalidSpec, name)
	}
	if _, ok := s.Config(sshAgentSocketKey(name)); !ok {
		return fmt.Errorf("%w: ssh-agent: the configuration declares no agent %q", credential.ErrInvalidSpec, name)
	}
	if !sshAgentTenantAllowed(s, name) {
		return fmt.Errorf("%w: ssh-agent: the agent %q is not open to this tenant", credential.ErrInvalidSpec, name)
	}
	_, err := sshAgentFingerprints(fields)
	return err
}

// Available reports the credential usable while its agent is declared and
// open to the tenant, and provider-missing otherwise. It connects to nothing.
func (sshAgentSigner) Available(_ context.Context, s credential.Support, state map[string][]byte) (credential.Reason, bool) {
	if _, _, ok := sshAgentResolve(s, state); !ok {
		return credential.ReasonProviderMissing, false
	}
	return "", true
}

// Keys lists the keys the agent holds, keeping only those the fingerprints
// field names when it names any.
func (sshAgentSigner) Keys(ctx context.Context, s credential.Support, state map[string][]byte) ([]credential.PublicKey, error) {
	session, err := sshAgentOpen(ctx, s, state)
	if err != nil {
		return nil, err
	}
	defer session.close()
	keys, err := session.list()
	if err != nil {
		return nil, err
	}
	out := make([]credential.PublicKey, 0, len(keys))
	for _, k := range keys {
		out = append(out, credential.PublicKey{Blob: slices.Clone(k.Blob), Comment: k.Comment})
	}
	return out, nil
}

// Sign checks the flags, then lists the agent's keys and asks the agent to
// sign with r.Key, passing the flags through. A key the agent does not list,
// or one the fingerprints field leaves out, answers an error wrapping
// credential.ErrUnknownKey without a signing request: the agent answers every
// failure alike, so only the list tells a missing key from a failure.
func (sshAgentSigner) Sign(ctx context.Context, s credential.Support, state map[string][]byte, r credential.SignRequest) ([]byte, error) {
	if err := signingCheckFlags(r.Flags); err != nil {
		return nil, err
	}
	session, err := sshAgentOpen(ctx, s, state)
	if err != nil {
		return nil, err
	}
	defer session.close()
	keys, err := session.list()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(keys, func(k *agent.Key) bool { return bytes.Equal(k.Blob, r.Key) })
	if i < 0 {
		return nil, fmt.Errorf("%w: the ssh-agent %q offers no key %s",
			credential.ErrUnknownKey, session.name, signingFingerprint(r.Key))
	}
	signature, err := session.client.SignWithFlags(keys[i], r.Data, agent.SignatureFlags(r.Flags))
	if err != nil {
		return nil, session.failed("sign")
	}
	return ssh.Marshal(signature), nil
}

func sshAgentSocketKey(name string) string { return "agents." + name + ".socket" }

func sshAgentTenantsKey(name string) string { return "agents." + name + ".tenants" }

// sshAgentTenantAllowed reports whether the tenants list of the agent name
// holds the tenant of s.
func sshAgentTenantAllowed(s credential.Support, name string) bool {
	tenants, _ := s.ConfigList(sshAgentTenantsKey(name))
	return s.Tenant != "" && slices.Contains(tenants, s.Tenant)
}

// sshAgentResolve returns the agent name state carries and the socket the
// configuration declares for it, and false when the name is not a declared
// agent open to the tenant of s.
func sshAgentResolve(s credential.Support, state map[string][]byte) (name, socket string, ok bool) {
	name = string(state[sshAgentFieldAgent])
	if !validAgentName(name) {
		return "", "", false
	}
	socket, ok = s.Config(sshAgentSocketKey(name))
	if !ok || socket == "" || !sshAgentTenantAllowed(s, name) {
		return "", "", false
	}
	return name, socket, true
}

// sshAgentFingerprints returns the fingerprints the fingerprints field lists,
// nil when it is absent or empty. Entries are separated by white space or
// commas, and each is "SHA256:" and 43 characters of unpadded standard base64.
// A field that holds only separators lists nothing and is refused, so that a
// restriction meant by the owner is not silently dropped.
func sshAgentFingerprints(fields map[string][]byte) ([]string, error) {
	text, given := fields[sshAgentFieldFingerprints]
	if !given || len(text) == 0 {
		return nil, nil
	}
	items := strings.FieldsFunc(string(text), func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	if len(items) == 0 {
		return nil, fmt.Errorf("%w: ssh-agent: %s lists no fingerprint", credential.ErrInvalidSpec, sshAgentFieldFingerprints)
	}
	for i, item := range items {
		if !sshAgentFingerprintValid(item) {
			return nil, fmt.Errorf("%w: ssh-agent: entry %d of %s is not a SHA256: fingerprint",
				credential.ErrInvalidSpec, i+1, sshAgentFieldFingerprints)
		}
	}
	return items, nil
}

func sshAgentFingerprintValid(item string) bool {
	digest, ok := strings.CutPrefix(item, "SHA256:")
	if !ok || len(digest) != 43 {
		return false
	}
	sum, err := base64.RawStdEncoding.Strict().DecodeString(digest)
	return err == nil && len(sum) == 32
}

// sshAgentSession is one connection to a host agent, open for a single call.
type sshAgentSession struct {
	name   string
	allow  []string
	client agent.ExtendedAgent
	ctx    context.Context
	stop   func()
}

// sshAgentOpen checks that state names a declared agent open to the tenant,
// then connects to its socket. The connection closes when the caller's context
// is done or sshAgentTimeout has passed, whichever comes first. A name that no
// longer checks answers an error wrapping credential.ErrUnavailable; a socket
// that cannot be reached answers one wrapping credential.ErrUpstream.
func sshAgentOpen(ctx context.Context, s credential.Support, state map[string][]byte) (*sshAgentSession, error) {
	name, socket, ok := sshAgentResolve(s, state)
	if !ok {
		return nil, fmt.Errorf("%w: ssh-agent: %s", credential.ErrUnavailable, credential.ReasonProviderMissing)
	}
	allow, err := sshAgentFingerprints(state)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, sshAgentTimeout)
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err != nil {
		session := &sshAgentSession{name: name, ctx: ctx}
		failure := session.failed("connect")
		cancel()
		return nil, failure
	}
	// Closing the connection when ctx is done ends a blocked exchange, and
	// ctx.Err is already set when the exchange sees the closed connection.
	unwatch := context.AfterFunc(ctx, func() { _ = conn.Close() })
	return &sshAgentSession{
		name:   name,
		allow:  allow,
		client: agent.NewClient(conn),
		ctx:    ctx,
		stop: func() {
			unwatch()
			cancel()
			_ = conn.Close()
		},
	}, nil
}

func (a *sshAgentSession) close() { a.stop() }

// list returns the keys the agent holds that the fingerprints field allows.
func (a *sshAgentSession) list() ([]*agent.Key, error) {
	keys, err := a.client.List()
	if err != nil {
		return nil, a.failed("list the keys")
	}
	if a.allow == nil {
		return keys, nil
	}
	return slices.DeleteFunc(keys, func(k *agent.Key) bool {
		return !slices.Contains(a.allow, signingFingerprint(k.Blob))
	}), nil
}

// failed returns the error of an exchange with the agent that did not
// complete. It names the agent, never the socket path, and wraps the context's
// error when the context ended the exchange.
func (a *sshAgentSession) failed(action string) error {
	if cause := a.ctx.Err(); cause != nil {
		return fmt.Errorf("%w: ssh-agent %q: could not %s: %w", credential.ErrUpstream, a.name, action, cause)
	}
	return fmt.Errorf("%w: ssh-agent %q: could not %s", credential.ErrUpstream, a.name, action)
}
