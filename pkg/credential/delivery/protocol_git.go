package delivery

import (
	"strconv"
	"strings"
	"time"
)

// gitCredential is the git-credential convention. Only get is a fetch; every
// other action, known or not, is answered with nothing and a zero exit.
type gitCredential struct{}

func (gitCredential) slots() []string { return []string{"username", "password"} }

func (gitCredential) parse(r HelperRequest) valueCall {
	if len(r.Args) == 0 || r.Args[0] != "get" {
		return valueCall{}
	}
	var host string
	for line := range strings.Lines(string(r.Stdin)) {
		line = strings.TrimSuffix(line, "\n")
		if line == "" {
			break
		}
		// A repeated key overrides the earlier one, as git reads it.
		if key, value, ok := strings.Cut(line, "="); ok && key == "host" {
			host = value
		}
	}
	return valueCall{fetch: true, host: normalizeHost(host)}
}

func (g gitCredential) reply(_ valueCall, slots map[string]string, expiry time.Time) (HelperReply, bool) {
	var b strings.Builder
	for _, slot := range g.slots() {
		v, ok := slots[slot]
		if !ok {
			continue
		}
		// A line break would start another attribute and git takes values
		// as C strings, so neither byte can be written.
		if strings.ContainsAny(v, "\n\x00") {
			return HelperReply{}, false
		}
		b.WriteString(slot)
		b.WriteByte('=')
		b.WriteString(v)
		b.WriteByte('\n')
	}
	if !expiry.IsZero() {
		b.WriteString("password_expiry_utc=")
		b.WriteString(strconv.FormatInt(expiry.Unix(), 10))
		b.WriteByte('\n')
	}
	if b.Len() == 0 {
		return HelperReply{}, true
	}
	return HelperReply{Stdout: []byte(b.String())}, true
}

func (gitCredential) none() HelperReply { return HelperReply{} }
