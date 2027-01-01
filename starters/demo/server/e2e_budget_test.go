package main

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/settings"
)

type e2eWidenedBudget struct {
	namespace string
	key       string
}

var e2eWidenedBudgets = []e2eWidenedBudget{
	{"authn.sms", "per-source-hourly"},
	{"authn.sms", "per-source-daily"},
	{"authn.sms", "per-source-distinct-hourly"},
	{"authn.sms", "per-source-distinct-daily"},
	{"authn.sms", "per-source-attempt-hourly"},
	{"authn.login", "email-per-account-daily"},
	{"authn.login", "email-per-source-hourly"},
	{"authn.login", "email-per-source-daily"},
}

// TestE2EWidensTheSendBudgets holds that each widened key is seeded, inside its declared domain, and
// above the declared default.
func TestE2EWidensTheSendBudgets(t *testing.T) {
	t.Parallel()
	var seed seedInput
	readEffective(t, "the e2e configuration", "file:e2e/config.yaml", "seed", &seed)

	seeded := make(map[string]string, len(seed.Settings))
	for _, item := range seed.Settings {
		seeded[item.Key] = item.Value
	}

	for _, budget := range e2eWidenedBudgets {
		key := budget.namespace + "." + budget.key
		raw, present := seeded[key]
		if !present {
			t.Errorf("the e2e configuration seeds no %s", key)
			continue
		}
		value, err := strconv.Atoi(raw)
		if err != nil {
			t.Errorf("the e2e configuration seeds %s as %q, which is not a whole number", key, raw)
			continue
		}
		item, fallback := declaredIntegerSetting(t, budget)
		if value <= fallback {
			t.Errorf("the e2e configuration seeds %s as %d, which is not above the declared default %d",
				key, value, fallback)
		}
		kind := item.Domain.Kind()
		if kind == settings.RuleNone {
			continue
		}
		lo, hi := item.Domain.Bounds()
		low, lowOK := lo.(int)
		high, highOK := hi.(int)
		if kind != settings.RuleIntegersBetween || !lowOK || !highOK {
			t.Errorf("the setting %s states a domain of kind %q, which this case cannot read", key, kind)
			continue
		}
		if value < low || value > high {
			t.Errorf("the e2e configuration seeds %s as %d, outside its declared domain %d to %d",
				key, value, low, high)
		}
	}
}

func declaredIntegerSetting(t *testing.T, budget e2eWidenedBudget) (settings.Item, int) {
	t.Helper()
	for _, resource := range core.Resources[settings.Schema](core.ProcessRegistry) {
		if resource.Value.Namespace != budget.namespace {
			continue
		}
		item, declared := resource.Value.Items[budget.key]
		if !declared {
			t.Fatalf("the module %q declares no setting %q", budget.namespace, budget.key)
		}
		fallback, found := mountIntegerDefault(resource.Value.Mounts, budget.key)
		if !found {
			t.Fatalf("the module %q carries no %q integer field in its settings mount",
				budget.namespace, budget.key)
		}
		return item, fallback
	}
	t.Fatalf("the binary declares no settings schema for %q", budget.namespace)
	return settings.Item{}, 0
}

func mountIntegerDefault(mounts []settings.Mount, key string) (int, bool) {
	for _, mount := range mounts {
		value := reflect.ValueOf(mount.Value)
		if value.Kind() == reflect.Pointer {
			value = value.Elem()
		}
		if value.Kind() != reflect.Struct {
			continue
		}
		typ := value.Type()
		for i := 0; i < typ.NumField(); i++ {
			tag, _, _ := strings.Cut(typ.Field(i).Tag.Get("config"), ",")
			if tag != key {
				continue
			}
			fallback, ok := reflect.TypeAssert[int](value.Field(i))
			return fallback, ok
		}
	}
	return 0, false
}
