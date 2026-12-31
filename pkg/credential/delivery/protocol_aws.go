package delivery

import (
	"encoding/json"
	"time"
	"unicode/utf8"
)

// awsCredentialProcess is the aws-credential-process convention: every call
// is a fetch and names no host.
type awsCredentialProcess struct{}

// awsCredentialOutput is the JSON object a credential process prints.
type awsCredentialOutput struct {
	Version         int     `json:"Version"`
	AccessKeyID     *string `json:"AccessKeyId,omitempty"`
	SecretAccessKey *string `json:"SecretAccessKey,omitempty"`
	SessionToken    *string `json:"SessionToken,omitempty"`
	Expiration      string  `json:"Expiration,omitempty"`
}

func (awsCredentialProcess) slots() []string {
	return []string{"AccessKeyId", "SecretAccessKey", "SessionToken"}
}

func (awsCredentialProcess) parse(HelperRequest) valueCall { return valueCall{fetch: true} }

func (a awsCredentialProcess) reply(_ valueCall, slots map[string]string, expiry time.Time) (HelperReply, bool) {
	if !validUTF8Slots(slots, a.slots()) {
		return HelperReply{}, false
	}
	out := awsCredentialOutput{
		Version:         1,
		AccessKeyID:     slotPointer(slots, "AccessKeyId"),
		SecretAccessKey: slotPointer(slots, "SecretAccessKey"),
		SessionToken:    slotPointer(slots, "SessionToken"),
	}
	if !expiry.IsZero() {
		out.Expiration = expiry.UTC().Format(time.RFC3339)
	}
	return jsonReply(out), true
}

func (awsCredentialProcess) none() HelperReply { return HelperReply{ExitCode: 1} }

// slotPointer returns the content of the slot, or nil when the route does not
// declare it.
func slotPointer(slots map[string]string, slot string) *string {
	v, ok := slots[slot]
	if !ok {
		return nil
	}
	return &v
}

// validUTF8Slots reports whether every slot among names that slots holds is
// valid UTF-8; JSON would otherwise replace the invalid bytes.
func validUTF8Slots(slots map[string]string, names []string) bool {
	for _, name := range names {
		if v, ok := slots[name]; ok && !utf8.ValidString(v) {
			return false
		}
	}
	return true
}

// jsonReply answers with v encoded as one line of JSON and a zero exit.
func jsonReply(v any) HelperReply {
	b, _ := json.Marshal(v) // the reply types hold only strings and ints
	return HelperReply{Stdout: append(b, '\n')}
}
