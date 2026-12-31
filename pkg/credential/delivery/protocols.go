package delivery

import (
	"strings"
	"time"
)

// valueCall is a helper request parsed under one value convention.
type valueCall struct {
	// fetch reports that the call asks for a credential.
	fetch bool
	// host is the normalized host the request names, empty when the
	// convention carries none or the request names none.
	host string
	// target is the server address as the request sent it, trimmed of
	// surrounding white space; only docker-credential sets it.
	target string
	// reply answers a call that is not a fetch.
	reply HelperReply
}

// valueProtocol is a calling convention answered with credential values:
// every convention but ssh-agent.
type valueProtocol interface {
	// slots returns the slot names a route may fill, in the order the reply
	// writes them.
	slots() []string
	// parse reads the arguments and the standard input of r.
	parse(r HelperRequest) valueCall
	// reply answers the fetch c from the rendered content of the slots the
	// route declares and the earliest expiry of the values used, zero when
	// none expires. It reports false when the content cannot be written under
	// the convention.
	reply(c valueCall, slots map[string]string, expiry time.Time) (HelperReply, bool)
	// none answers a fetch that has no credential.
	none() HelperReply
}

var valueProtocols = map[string]valueProtocol{
	protocolGit:    gitCredential{},
	protocolAWS:    awsCredentialProcess{},
	protocolDocker: dockerCredential{},
	protocolPlain:  plainValue{},
}

// lookupValueProtocol returns the value convention named name, or false for
// ssh-agent and for a name that is not known.
func lookupValueProtocol(name string) (valueProtocol, bool) {
	p, ok := valueProtocols[name]
	return p, ok
}

// normalizeHost reduces s to a lower-case host or host:port, dropping a
// scheme, a user name and a path. An IPv6 literal keeps its brackets, and an
// empty s stays empty.
func normalizeHost(s string) string {
	s = strings.TrimSpace(s)
	if _, rest, ok := strings.Cut(s, "://"); ok {
		s = rest
	}
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	if i := strings.LastIndexByte(s, '@'); i >= 0 {
		s = s[i+1:]
	}
	return strings.ToLower(s)
}

// plainValue is the plain convention: every call is a fetch, answered with
// the value slot as it renders.
type plainValue struct{}

func (plainValue) slots() []string { return []string{"value"} }

func (plainValue) parse(HelperRequest) valueCall { return valueCall{fetch: true} }

func (plainValue) reply(_ valueCall, slots map[string]string, _ time.Time) (HelperReply, bool) {
	v, ok := slots["value"]
	if !ok || v == "" {
		return HelperReply{}, true
	}
	return HelperReply{Stdout: []byte(v)}, true
}

func (plainValue) none() HelperReply { return HelperReply{ExitCode: 1} }
