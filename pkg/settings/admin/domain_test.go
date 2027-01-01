package admin

import (
	"cmp"
	"context"
	"math"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/i18n/catalog"
	"github.com/vislake/speed/pkg/settings"
)

// engineLocalizer assembles the i18n engine over this module's catalog alone.
func engineLocalizer(t *testing.T) i18n.Localizer {
	t.Helper()
	reader := authntest.ConfigReaderAll(t, "{}", catalog.Module())

	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(reader, config.ModuleName)
	reg.Register(catalog.Module())
	reg.Register(core.Module{Name: "stand-in.settings.admin", Resources: []any{messageCatalog}})

	var localizer i18n.Localizer
	err := reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageNew,
		Participants: []string{catalog.ModuleName, config.ModuleName},
		Action: func(_ context.Context, reg *core.Registry) error {
			var resolveErr error
			localizer, resolveErr = core.Resolve[i18n.Localizer](reg)
			return resolveErr
		},
	})
	if err != nil {
		t.Fatalf("assembling the i18n engine over the settings.admin catalog: %v", err)
	}
	return localizer
}

func admitsBetween[T cmp.Ordered](lo, hi T) func(T) bool {
	return func(v T) bool { return lo <= v && v <= hi }
}

func admitsAtLeast[T cmp.Ordered](lo T) func(T) bool {
	return func(v T) bool { return v >= lo }
}

func admitsOneOf(values ...string) func(string) bool {
	return func(v string) bool { return slices.Contains(values, v) }
}

func domainItem(typ reflect.Type, domain settings.Domain) settings.DeclaredItem {
	return settings.DeclaredItem{
		Key:         "app.bounded",
		Module:      "app",
		Type:        typ,
		Description: "a bounded item",
		Domain:      domain,
	}
}

var (
	intItemType      = reflect.TypeFor[int]()
	durationItemType = reflect.TypeFor[time.Duration]()
	stringItemType   = reflect.TypeFor[string]()
)

// TestViewOfRendersAStructuredDomainInTheRequestsLanguage checks that each
// structured rule is rendered from the shared templates in zh-CN and en-US.
func TestViewOfRendersAStructuredDomainInTheRequestsLanguage(t *testing.T) {
	localizer := engineLocalizer(t)
	cases := []struct {
		name      string
		typ       reflect.Type
		domain    settings.Domain
		sensitive bool
		zh, en    string
	}{
		{"integers-between small", intItemType, settings.IntegersBetween(1, 10, admitsBetween(1, 10)), false, "1 到 10 的整数", "integers from 1 to 10"},
		{"integers-between grouped", intItemType, settings.IntegersBetween(1, 1000000, admitsBetween(1, 1000000)), false, "1 到 1,000,000 的整数", "integers from 1 to 1,000,000"},
		{"integers-between negative", reflect.TypeFor[int8](), settings.IntegersBetween(-128, 127, admitsBetween[int8](-128, 127)), false, "-128 到 127 的整数", "integers from -128 to 127"},
		{"integers-at-least one", intItemType, settings.IntegersAtLeast(1, admitsAtLeast(1)), false, "不小于 1 的整数", "integers of at least 1"},
		{"integers-at-least zero", intItemType, settings.IntegersAtLeast(0, admitsAtLeast(0)), false, "不小于 0 的整数", "integers of at least 0"},
		{"durations-between minute to hours", durationItemType, settings.DurationsBetween(time.Minute, 24*time.Hour, admitsBetween(time.Minute, 24*time.Hour)), false, "1 分钟到 24 小时", "durations from 1 minute to 24 hours"},
		{"durations-between seconds to hour", durationItemType, settings.DurationsBetween(10*time.Second, time.Hour, admitsBetween(10*time.Second, time.Hour)), false, "10 秒到 1 小时", "durations from 10 seconds to 1 hour"},
		{"durations-between uneven units", durationItemType, settings.DurationsBetween(1500*time.Millisecond, 90*time.Minute, admitsBetween(1500*time.Millisecond, 90*time.Minute)), false, "1,500 毫秒到 90 分钟", "durations from 1,500 milliseconds to 90 minutes"},
		{"durations-between zero to a year", durationItemType, settings.DurationsBetween(0, 8760*time.Hour, admitsBetween(0, 8760*time.Hour)), false, "0 秒到 8,760 小时", "durations from 0 seconds to 8,760 hours"},
		{"durations-between microsecond", durationItemType, settings.DurationsBetween(time.Microsecond, time.Millisecond, admitsBetween(time.Microsecond, time.Millisecond)), false, "1 微秒到 1 毫秒", "durations from 1 microsecond to 1 millisecond"},
		{"durations-between negative", durationItemType, settings.DurationsBetween(-90*time.Minute, time.Hour, admitsBetween(-90*time.Minute, time.Hour)), false, "-90 分钟到 1 小时", "durations from -90 minutes to 1 hour"},
		{"durations-at-least millisecond", durationItemType, settings.DurationsAtLeast(time.Millisecond, admitsAtLeast(time.Millisecond)), false, "不短于 1 毫秒", "durations of at least 1 millisecond"},
		{"durations-at-least second", durationItemType, settings.DurationsAtLeast(time.Second, admitsAtLeast(time.Second)), false, "不短于 1 秒", "durations of at least 1 second"},
		{"durations-at-least microseconds", durationItemType, settings.DurationsAtLeast(1500*time.Microsecond, admitsAtLeast(1500*time.Microsecond)), false, "不短于 1,500 微秒", "durations of at least 1,500 microseconds"},
		{"durations-at-least nanosecond", durationItemType, settings.DurationsAtLeast(time.Nanosecond, admitsAtLeast(time.Nanosecond)), false, "不短于 1 纳秒", "durations of at least 1 nanosecond"},
		{"durations-at-least nanoseconds", durationItemType, settings.DurationsAtLeast(1500*time.Nanosecond, admitsAtLeast(1500*time.Nanosecond)), false, "不短于 1,500 纳秒", "durations of at least 1,500 nanoseconds"},
		{"bytes-at-least MiB", intItemType, settings.BytesAtLeast(16<<20, admitsAtLeast(16<<20)), false, "不小于 16 MiB（16,777,216 字节）", "sizes of at least 16 MiB (16,777,216 bytes)"},
		{"bytes-at-least KiB", intItemType, settings.BytesAtLeast(3072, admitsAtLeast(3072)), false, "不小于 3 KiB（3,072 字节）", "sizes of at least 3 KiB (3,072 bytes)"},
		{"bytes-at-least uneven", intItemType, settings.BytesAtLeast(1536, admitsAtLeast(1536)), false, "不小于 1,536 字节", "sizes of at least 1,536 bytes"},
		{"bytes-at-least one byte", intItemType, settings.BytesAtLeast(1, admitsAtLeast(1)), false, "不小于 1 字节", "sizes of at least 1 byte"},
		{"one-of one value", stringItemType, settings.OneOf([]string{"a"}, admitsOneOf("a")), false, "“a”", `"a"`},
		{"one-of two values", stringItemType, settings.OneOf([]string{"closed", "open"}, admitsOneOf("closed", "open")), false, "“closed”或“open”", `"closed" or "open"`},
		{"one-of three values", stringItemType, settings.OneOf([]string{"a", "b", "c"}, admitsOneOf("a", "b", "c")), false, "“a”、“b”或“c”", `"a", "b" or "c"`},
		{"one-of empty value", stringItemType, settings.OneOf([]string{"", "on"}, admitsOneOf("", "on")), false, "“”或“on”", `"" or "on"`},
		{"none zero domain", intItemType, settings.Domain{}, false, "", ""},
		{"integers-between sensitive", intItemType, settings.IntegersBetween(1, 10, admitsBetween(1, 10)), true, "1 到 10 的整数", "integers from 1 to 10"},
	}
	for _, tc := range cases {
		for _, want := range []struct {
			locale i18n.Locale
			text   string
		}{{"zh-CN", tc.zh}, {"en-US", tc.en}} {
			t.Run(tc.name+"/"+string(want.locale), func(t *testing.T) {
				item := domainItem(tc.typ, tc.domain)
				item.Sensitive = tc.sensitive
				ctx := i18n.WithLocale(context.Background(), want.locale)
				v := viewOf(ctx, localizer, item, "", false, "")
				if v.Domain != want.text {
					t.Errorf("domain is %q, want %q (the English rule is %q)", v.Domain, want.text, tc.domain.Rule())
				}
			})
		}
	}
}

// TestViewOfRendersATextDomainFromItsRuleKey checks that a text rule is rendered
// from its rule key and falls back to the declared English rule without an entry
// or a localizer.
func TestViewOfRendersATextDomainFromItsRuleKey(t *testing.T) {
	item := domainItem(intItemType, settings.DomainOf("zero or at least 16", func(v int) bool { return v == 0 || v >= 16 }))
	item.RuleKey = "app.slots.rule"
	for name, tc := range map[string]struct {
		localizer i18n.Localizer
		want      string
	}{
		"entry":        {localizerStub{"app.slots.rule": "0 或不小于 16"}, "0 或不小于 16"},
		"no entry":     {localizerStub{}, "zero or at least 16"},
		"no localizer": {nil, "zero or at least 16"},
	} {
		t.Run(name, func(t *testing.T) {
			v := viewOf(context.Background(), tc.localizer, item, "", false, "")
			if v.Domain != tc.want {
				t.Errorf("domain is %q, want %q", v.Domain, tc.want)
			}
		})
	}
}

// TestViewOfFallsBackToTheEnglishDomainWithoutTheTemplates checks that a
// structured rule is the whole English rule when the localizer, a template or a
// helper entry it needs is missing.
func TestViewOfFallsBackToTheEnglishDomainWithoutTheTemplates(t *testing.T) {
	cases := []struct {
		name    string
		item    settings.DeclaredItem
		partial localizerStub
	}{
		{"integers-between", domainItem(intItemType, settings.IntegersBetween(1, 10, admitsBetween(1, 10))), nil},
		{"integers-at-least", domainItem(intItemType, settings.IntegersAtLeast(1, admitsAtLeast(1))), nil},
		{"durations-between", domainItem(durationItemType, settings.DurationsBetween(time.Minute, 24*time.Hour, admitsBetween(time.Minute, 24*time.Hour))), localizerStub{
			"settings.admin.domain.durations-between": "{{lo}}到 {{hi}}",
			"settings.admin.domain.duration.hour":     "{{n}} 小时",
		}},
		{"durations-at-least", domainItem(durationItemType, settings.DurationsAtLeast(time.Millisecond, admitsAtLeast(time.Millisecond))), nil},
		{"bytes-at-least", domainItem(intItemType, settings.BytesAtLeast(16<<20, admitsAtLeast(16<<20))), localizerStub{
			"settings.admin.domain.bytes-at-least": "不小于 {{lo}}",
		}},
		{"one-of", domainItem(stringItemType, settings.OneOf([]string{"closed", "open"}, admitsOneOf("closed", "open"))), localizerStub{
			"settings.admin.domain.one-of.last":      "{{rest}}或{{last}}",
			"settings.admin.domain.one-of.separator": "、",
		}},
	}
	for _, tc := range cases {
		localizers := map[string]i18n.Localizer{"no localizer": nil, "no entries": localizerStub{}}
		if tc.partial != nil {
			localizers["no helper entry"] = tc.partial
		}
		for situation, localizer := range localizers {
			t.Run(tc.name+"/"+situation, func(t *testing.T) {
				v := viewOf(context.Background(), localizer, tc.item, "", false, "")
				if want := tc.item.Domain.Rule(); v.Domain != want {
					t.Errorf("domain is %q, want the English rule %q", v.Domain, want)
				}
			})
		}
	}
}

// TestViewOfFallsBackForADomainBoundTheTemplatesCannotHold checks that a bound
// the templates cannot carry gives the whole English rule, while the smallest
// int64 bound still renders.
func TestViewOfFallsBackForADomainBoundTheTemplatesCannotHold(t *testing.T) {
	localizer := engineLocalizer(t)
	zh := i18n.WithLocale(context.Background(), "zh-CN")
	for name, item := range map[string]settings.DeclaredItem{
		"an unsigned bound above math.MaxInt64": domainItem(reflect.TypeFor[uint64](),
			settings.IntegersBetween(0, math.MaxUint64, func(uint64) bool { return true })),
		"an unsigned size above math.MaxInt64": domainItem(reflect.TypeFor[uint64](),
			settings.BytesAtLeast(1<<63, admitsAtLeast[uint64](1<<63))),
		"a duration of math.MinInt64 nanoseconds": domainItem(durationItemType,
			settings.DurationsAtLeast(time.Duration(math.MinInt64), func(time.Duration) bool { return true })),
	} {
		t.Run(name, func(t *testing.T) {
			v := viewOf(zh, localizer, item, "", false, "")
			if want := item.Domain.Rule(); v.Domain != want {
				t.Errorf("domain is %q, want the English rule %q", v.Domain, want)
			}
		})
	}

	lowest := domainItem(reflect.TypeFor[int64](),
		settings.IntegersAtLeast(math.MinInt64, func(int64) bool { return true }))
	for locale, want := range map[i18n.Locale]string{
		"zh-CN": "不小于 -9,223,372,036,854,775,808 的整数",
		"en-US": "integers of at least -9,223,372,036,854,775,808",
	} {
		t.Run("the smallest int64 bound/"+string(locale), func(t *testing.T) {
			v := viewOf(i18n.WithLocale(context.Background(), locale), localizer, lowest, "", false, "")
			if v.Domain != want {
				t.Errorf("domain is %q, want %q", v.Domain, want)
			}
		})
	}
}
