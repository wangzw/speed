package session

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/alexedwards/scs/v2"

	"github.com/vislake/speed/pkg/authn"
)

// maxDataBytes is the most the data column of a row may hold; the table refuses a
// longer text too, and refusing here first keeps the failure an invalid argument.
const maxDataBytes = 8192

const maxTokenLen = 256

const payloadKey = "p"

const maxMethods = 8

// errCorrupt marks a stored payload that does not decode, or that disagrees with
// the row it sits in. Such a row never authenticates anybody.
var errCorrupt = errors.New("session: the stored payload is not one this module wrote")

// payloadClient is the OAuth client a token session was approved for, as the
// payload stores it: the identifier an authorize request resolves against and
// the name the consent page showed.
type payloadClient struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// payload is what the data column holds: the facts a verifying backend builds an
// identity from that are not columns of their own. The identifier, account and
// kind repeat the row's, which is how a payload moved onto another row is caught.
type payload struct {
	SID         string            `json:"sid"`
	Account     string            `json:"account"`
	Kind        string            `json:"kind"`
	Methods     []authn.Method    `json:"methods"`
	Assurance   authn.Assurance   `json:"assurance"`
	IDPAssured  bool              `json:"idp_assured,omitempty"`
	AuthTime    time.Time         `json:"auth_time"`
	Provider    string            `json:"provider,omitempty"`
	Attributes  map[string]string `json:"attributes,omitempty"`
	OAuthClient payloadClient     `json:"oauth_client,omitzero"`
	BoundTenant string            `json:"bound_tenant,omitempty"`
	Expires     time.Time         `json:"exp,omitzero"`
	Idle        time.Time         `json:"idle,omitzero"`
}

type jsonCodec struct{}

var _ scs.Codec = jsonCodec{}

type envelope struct {
	Deadline time.Time                  `json:"deadline"`
	Values   map[string]json.RawMessage `json:"values"`
}

// Encode writes the deadline and the values as a JSON document. The only value
// this module puts is the payload.
func (jsonCodec) Encode(deadline time.Time, values map[string]any) ([]byte, error) {
	env := struct {
		Deadline time.Time      `json:"deadline"`
		Values   map[string]any `json:"values"`
	}{Deadline: deadline.UTC(), Values: values}
	return json.Marshal(env)
}

// Decode reads the document back. The payload is returned as a payload; a value
// under any other key is kept as the raw JSON it was.
func (jsonCodec) Decode(b []byte) (time.Time, map[string]any, error) {
	var env envelope
	if err := json.Unmarshal(b, &env); err != nil {
		return time.Time{}, nil, errCorrupt
	}
	values := make(map[string]any, len(env.Values))
	for k, raw := range env.Values {
		if k != payloadKey {
			values[k] = raw
			continue
		}
		var p payload
		if err := json.Unmarshal(raw, &p); err != nil {
			return time.Time{}, nil, errCorrupt
		}
		values[k] = p
	}
	return env.Deadline, values, nil
}

func encodePayload(p payload) ([]byte, error) {
	return jsonCodec{}.Encode(p.Expires, map[string]any{payloadKey: p})
}

func decodePayload(b []byte) (payload, bool, error) {
	_, values, err := jsonCodec{}.Decode(b)
	if err != nil {
		return payload{}, false, err
	}
	p, ok := values[payloadKey].(payload)
	return p, ok, nil
}

// storeKey is the key a token is kept under: the SHA-256 of the token in the
// encoding the token has, the library's own function, which this module computes
// itself for the rotation.
func storeKey(token string) string {
	sum := sha256.Sum256([]byte(token))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func newToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("session: drawing a token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func checkMethods(methods []authn.Method) error {
	if len(methods) == 0 || len(methods) > maxMethods {
		return fmt.Errorf("%w: the method set is empty or too large", authn.ErrInvalidArgument)
	}
	seen := make(map[authn.Method]struct{}, len(methods))
	for _, m := range methods {
		if !m.Valid() {
			return fmt.Errorf("%w: a method is outside the closed set", authn.ErrInvalidArgument)
		}
		if _, twice := seen[m]; twice {
			return fmt.Errorf("%w: a method is named twice", authn.ErrInvalidArgument)
		}
		seen[m] = struct{}{}
	}
	return nil
}

func checkAssurance(a authn.Assurance) error {
	if a != authn.AssuranceSingle && a != authn.AssuranceMulti {
		return fmt.Errorf("%w: the assurance level is not one a session records", authn.ErrInvalidArgument)
	}
	return nil
}

func checkProvider(s string) error {
	if s == "" {
		return nil
	}
	if len(s) != 36 {
		return fmt.Errorf("%w: the provider is not UUID text", authn.ErrInvalidArgument)
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return fmt.Errorf("%w: the provider is not UUID text", authn.ErrInvalidArgument)
			}
		default:
			if !lowerHexDigit(c) {
				return fmt.Errorf("%w: the provider is not UUID text", authn.ErrInvalidArgument)
			}
		}
	}
	return nil
}

func lowerHexDigit(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f'
}
