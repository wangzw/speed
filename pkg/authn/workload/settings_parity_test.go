package workload

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn/token"
	"github.com/vislake/speed/pkg/settings"
)

// TestTheAccessTTLConstantsMatchTheTokenDeclaration pins this module's copy of
// the token setting's default and domain to the token module's own declaration.
func TestTheAccessTTLConstantsMatchTheTokenDeclaration(t *testing.T) {
	var declared settings.Schema
	for _, resource := range token.Module().Resources {
		if schema, ok := resource.(settings.Schema); ok && schema.Namespace == token.ConfigNamespace {
			declared = schema
		}
	}
	if len(declared.Mounts) == 0 {
		t.Fatal("the token module declares no settings mount")
	}
	mount := reflect.ValueOf(declared.Mounts[0].Value)
	if mount.Kind() == reflect.Pointer {
		mount = mount.Elem()
	}
	field := mount.FieldByName("AccessTTL")
	if !field.IsValid() || field.Kind() != reflect.Int64 {
		t.Fatal("the token settings mount carries no AccessTTL duration field")
	}
	if got := time.Duration(field.Int()); got != accessTTLDefault {
		t.Errorf("this module's access-ttl default is %v, and the token module's is %v", accessTTLDefault, got)
	}

	item, ok := declared.Items["access-ttl"]
	if !ok {
		t.Fatal("the token module declares no access-ttl item")
	}
	rule := item.Domain.Rule()
	lo, hi, ok := boundsOfRule(rule)
	if !ok {
		t.Fatalf("the token module's access-ttl domain rule %q does not state its bounds", rule)
	}
	if lo != accessTTLMin || hi != accessTTLMax {
		t.Errorf("this module's access-ttl domain is %v to %v, and the token module's is %v to %v",
			accessTTLMin, accessTTLMax, lo, hi)
	}
}

// boundsOfRule reads the two durations of a "durations from X to Y" rule.
func boundsOfRule(rule string) (time.Duration, time.Duration, bool) {
	parts := strings.Fields(rule)
	for i := 0; i+3 < len(parts); i++ {
		if parts[i] != "from" || parts[i+2] != "to" {
			continue
		}
		lo, err := time.ParseDuration(parts[i+1])
		if err != nil {
			return 0, 0, false
		}
		hi, err := time.ParseDuration(parts[i+3])
		if err != nil {
			return 0, 0, false
		}
		return lo, hi, true
	}
	return 0, 0, false
}
