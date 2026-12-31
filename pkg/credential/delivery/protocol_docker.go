package delivery

import (
	"strings"
	"time"
	"unicode/utf8"
)

// dockerNotFound is the text docker reads as no credential for the server.
const dockerNotFound = "credentials not found in native keychain\n"

// dockerCredential is the docker-credential convention. get is a fetch for
// the server address on the standard input; list answers an empty table,
// store and erase do nothing, and any other call fails.
type dockerCredential struct{}

// dockerCredentialOutput is the JSON object get prints.
type dockerCredentialOutput struct {
	ServerURL string  `json:"ServerURL"`
	Username  *string `json:"Username,omitempty"`
	Secret    *string `json:"Secret,omitempty"`
}

func (dockerCredential) slots() []string { return []string{"Username", "Secret"} }

func (dockerCredential) parse(r HelperRequest) valueCall {
	if len(r.Args) == 0 {
		return valueCall{reply: HelperReply{ExitCode: 1}}
	}
	switch r.Args[0] {
	case "get":
		target := strings.TrimSpace(string(r.Stdin))
		return valueCall{fetch: true, host: normalizeHost(target), target: target}
	case "list":
		return valueCall{reply: HelperReply{Stdout: []byte("{}\n")}}
	case "store", "erase":
		return valueCall{}
	default:
		return valueCall{reply: HelperReply{ExitCode: 1}}
	}
}

func (d dockerCredential) reply(c valueCall, slots map[string]string, _ time.Time) (HelperReply, bool) {
	if !utf8.ValidString(c.target) || !validUTF8Slots(slots, d.slots()) {
		return HelperReply{}, false
	}
	return jsonReply(dockerCredentialOutput{
		ServerURL: c.target,
		Username:  slotPointer(slots, "Username"),
		Secret:    slotPointer(slots, "Secret"),
	}), true
}

func (dockerCredential) none() HelperReply {
	return HelperReply{Stdout: []byte(dockerNotFound), ExitCode: 1}
}
