package mount

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/vislake/speed/pkg/authn"
)

// MaxReturnToBytes is the longest return target accepted, in bytes.
const MaxReturnToBytes = 2048

// CheckReturnTo accepts a well-formed relative path, or an absolute URL whose
// origin is one of trusted; anything else is an error wrapping
// authn.ErrInvalidArgument that says why.
func CheckReturnTo(value string, trusted []string) error {
	if value == "" {
		return fmt.Errorf("%w: the return target is empty", authn.ErrInvalidArgument)
	}
	if len(value) > MaxReturnToBytes {
		return fmt.Errorf("%w: the return target is longer than %d bytes", authn.ErrInvalidArgument, MaxReturnToBytes)
	}
	if strings.HasPrefix(value, "/") {
		if RelativeReturnTo(value) {
			return nil
		}
		return fmt.Errorf("%w: the return target is not a well-formed relative path", authn.ErrInvalidArgument)
	}
	origin, ok := originOf(value)
	if !ok {
		return fmt.Errorf("%w: the return target is neither a relative path nor an absolute URL", authn.ErrInvalidArgument)
	}
	if slices.Contains(trusted, origin) {
		return nil
	}
	return fmt.Errorf("%w: the return target's origin is not a trusted origin", authn.ErrInvalidArgument)
}

func originOf(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Opaque != "" {
		return "", false
	}
	bare := *u
	bare.Path, bare.RawPath = "", ""
	bare.RawQuery, bare.ForceQuery = "", false
	bare.Fragment, bare.RawFragment = "", ""
	origin, err := Origin(bare.String())
	if err != nil || origin == "" {
		return "", false
	}
	return origin, true
}

// RelativeReturnTo reports whether value is a relative path the rule accepts:
// a single leading "/", no "\", "@" or control character.
func RelativeReturnTo(value string) bool {
	if !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") {
		return false
	}
	for i := 0; i < len(value); i++ {
		ch := value[i]
		switch {
		case ch == '\\' || ch == '@':
			return false
		case ch < 0x20 || ch == 0x7f:
			return false
		}
	}
	return true
}
