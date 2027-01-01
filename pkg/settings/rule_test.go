package settings

import (
	"context"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core"
)

type ruled struct {
	Attempts int
	Count    int64
	Small    uint8
	Window   time.Duration
	Mode     string
	Level    level
	Tone     tone
}

type level int

func (l level) MarshalText() ([]byte, error) { return []byte(strconv.Itoa(int(l))), nil }

func (l *level) UnmarshalText(text []byte) error {
	n, err := strconv.Atoi(string(text))
	*l = level(n)
	return err
}

type tone string

func (t tone) MarshalText() ([]byte, error) { return []byte(t), nil }

func (t *tone) UnmarshalText(text []byte) error {
	*t = tone(text)
	return nil
}

const maxAttempts = 10

func ruledDefaults() ruled {
	return ruled{Attempts: 3, Count: 5, Small: 5, Window: time.Minute, Mode: "closed", Level: 3, Tone: "warm"}
}

func ruledModule(defaults ruled, items map[string]Item) core.Module {
	return declaring("test.ruled", Schema{
		Namespace: "ruled",
		Mounts:    []Mount{{Value: &defaults}},
		Items:     items,
	})
}

func attemptsInRange(v int) bool { return v >= 1 && v <= maxAttempts }

func admitsAll[T any](T) bool { return true }

func declarationDefect(t *testing.T, defaults ruled, key string, item Item) error {
	t.Helper()
	_, err := buildKeyTable(registryWith(t, ruledModule(defaults, map[string]Item{key: item})))
	return err
}

// TestAStructuredDomainReportsItsKindBoundsAndValues checks that a domain reports
// its constructor's kind, its bounds in the declared type and a copy of its values.
func TestAStructuredDomainReportsItsKindBoundsAndValues(t *testing.T) {
	cases := []struct {
		name   string
		domain Domain
		kind   RuleKind
		lo, hi any
		values []string
	}{
		{"IntegersBetween", IntegersBetween[int8](-3, 7, admitsAll), RuleIntegersBetween, int8(-3), int8(7), nil},
		{"IntegersAtLeast", IntegersAtLeast[uint16](1, admitsAll), RuleIntegersAtLeast, uint16(1), nil, nil},
		{"DurationsBetween", DurationsBetween(time.Second, time.Hour, admitsAll), RuleDurationsBetween, time.Second, time.Hour, nil},
		{"DurationsAtLeast", DurationsAtLeast(time.Millisecond, admitsAll), RuleDurationsAtLeast, time.Millisecond, nil, nil},
		{"BytesAtLeast", BytesAtLeast[int64](16<<20, admitsAll), RuleBytesAtLeast, int64(16 << 20), nil, nil},
		{"OneOf", OneOf([]boundedChannel{"mail", "sms"}, admitsAll), RuleOneOf, nil, nil, []string{"mail", "sms"}},
		{"DomainOf", DomainOf(positiveRule, func(v int) bool { return v > 0 }), RuleText, nil, nil, nil},
		{"the zero Domain", Domain{}, RuleNone, nil, nil, nil},
	}
	for _, c := range cases {
		if got := c.domain.Kind(); got != c.kind {
			t.Errorf("%s: Kind is %q, want %q", c.name, got, c.kind)
		}
		if lo, hi := c.domain.Bounds(); lo != c.lo || hi != c.hi {
			t.Errorf("%s: Bounds are %T(%v) and %T(%v), want %T(%v) and %T(%v)",
				c.name, lo, lo, hi, hi, c.lo, c.lo, c.hi, c.hi)
		}
		if got := c.domain.Values(); !slices.Equal(got, c.values) {
			t.Errorf("%s: Values are %q, want %q", c.name, got, c.values)
		}
	}

	given := []string{"closed", "open"}
	domain := OneOf(given, admitsAll)
	given[0] = "shut"
	if handed := domain.Values(); len(handed) > 0 {
		handed[0] = "ajar"
	}
	if got := domain.Values(); !slices.Equal(got, []string{"closed", "open"}) {
		t.Errorf("Values are %q after the given and the handed slices changed, want [closed open]", got)
	}
}

// TestAStructuredDomainStatesItsRuleInEnglish checks the English a structured
// rule is stated in, for every kind.
func TestAStructuredDomainStatesItsRuleInEnglish(t *testing.T) {
	cases := []struct {
		domain Domain
		want   string
	}{
		{IntegersBetween(1, 10, admitsAll), "integers from 1 to 10"},
		{IntegersBetween[int8](math.MinInt8, math.MaxInt8, admitsAll), "integers from -128 to 127"},
		{IntegersBetween[uint64](0, math.MaxUint64, admitsAll), "integers from 0 to 18446744073709551615"},
		{IntegersAtLeast(1, admitsAll), "integers of at least 1"},
		{DurationsBetween(time.Minute, 24*time.Hour, admitsAll), "durations from 1m to 24h"},
		{DurationsBetween(1500*time.Millisecond, 90*time.Minute, admitsAll), "durations from 1s500ms to 1h30m"},
		{DurationsBetween(0, 100*time.Hour, admitsAll), "durations from 0s to 100h"},
		{DurationsBetween(-90*time.Second, 0, admitsAll), "durations from -1m30s to 0s"},
		{DurationsAtLeast(time.Millisecond, admitsAll), "durations of at least 1ms"},
		{DurationsAtLeast(time.Nanosecond, admitsAll), "durations of at least 1ns"},
		{DurationsAtLeast(1500*time.Nanosecond, admitsAll), "durations of at least 1µs500ns"},
		{BytesAtLeast[int64](16<<20, admitsAll), "sizes of at least 16 MiB (16777216 bytes)"},
		{BytesAtLeast[int64](1, admitsAll), "sizes of at least 1 byte"},
		{BytesAtLeast[int64](1536, admitsAll), "sizes of at least 1536 bytes"},
		{BytesAtLeast[int64](3072, admitsAll), "sizes of at least 3 KiB (3072 bytes)"},
		{OneOf([]string{"a"}, admitsAll), `"a"`},
		{OneOf([]string{"closed", "open"}, admitsAll), `"closed" or "open"`},
		{OneOf([]string{"a", "b", "c"}, admitsAll), `"a", "b" or "c"`},
	}
	for _, c := range cases {
		got := c.domain.Rule()
		if got != c.want {
			t.Errorf("the rule reads %q, want %q", got, c.want)
		}
		if strings.HasPrefix(got, "the ") {
			t.Errorf("the rule %q starts with an article", got)
		}
	}
}

// TestAWriteOutsideAStructuredDomainNamesItsGeneratedRule checks that a write
// outside a structured domain is refused naming the generated rule, and a write
// on its bounds is stored.
func TestAWriteOutsideAStructuredDomainNamesItsGeneratedRule(t *testing.T) {
	keys := tableOf(t, ruledModule(ruledDefaults(), map[string]Item{
		"attempts": {Domain: IntegersBetween(1, maxAttempts, attemptsInRange)},
	}))
	store, _ := storeOf(t, keys, newRecordingBus())
	ctx := context.Background()

	for _, value := range []int{0, 11} {
		err := store.Set(ctx, Write{Layer: Global(), Key: "ruled.attempts", Value: value})
		if !errors.Is(err, ErrInvalidValue) {
			t.Errorf("writing %d answered %v, want ErrInvalidValue", value, err)
			continue
		}
		if !strings.Contains(err.Error(), "integers from 1 to 10") {
			t.Errorf("the refusal %q does not name the rule integers from 1 to 10", err)
		}
	}
	for _, value := range []int{1, 10} {
		if err := store.Set(ctx, Write{Layer: Global(), Key: "ruled.attempts", Value: value}); err != nil {
			t.Errorf("writing %d failed: %v, want it stored", value, err)
			continue
		}
		if got, err := Get[int](store, Global(), "ruled.attempts"); err != nil || got != value {
			t.Errorf("the attempts read %d (%v) after writing %d", got, err, value)
		}
	}
}

// TestAStructuredDomainTheDeclarationCannotBeHeldToIsADeclarationDefect checks
// each structured-rule and RuleKey defect found when the key table is built.
func TestAStructuredDomainTheDeclarationCannotBeHeldToIsADeclarationDefect(t *testing.T) {
	outsideTheRange := func(v int) bool { return v >= 1 && v <= maxAttempts || v == 100 }
	cases := []struct {
		name     string
		defaults ruled
		key      string
		item     Item
		carries  []string
		lacks    string
	}{
		{
			name: "an integer rule over a duration",
			key:  "window",
			item: Item{Domain: IntegersBetween(time.Second, time.Hour, func(v time.Duration) bool {
				return v >= time.Second && v <= time.Hour
			})},
			carries: []string{`"window"`, "time.Duration", "DurationsBetween"},
		},
		{
			name: "a size rule over a duration",
			key:  "window",
			item: Item{Domain: BytesAtLeast(time.Second, func(v time.Duration) bool {
				return v >= time.Second
			})},
			carries: []string{`"window"`, "time.Duration", "DurationsBetween"},
		},
		{
			name:    "a range whose bounds are reversed",
			key:     "attempts",
			item:    Item{Domain: IntegersBetween(10, 1, attemptsInRange)},
			carries: []string{`"attempts"`, "integers from 10 to 1", "lower bound above the upper bound"},
		},
		{
			name:    "an empty closed set",
			key:     "mode",
			item:    Item{Domain: OneOf([]string{}, admitsAll)},
			carries: []string{`"mode"`, "closed set is empty"},
		},
		{
			name: "a closed set listing a value twice",
			key:  "mode",
			item: Item{Domain: OneOf([]string{"closed", "open", "closed"}, func(v string) bool {
				return v == "closed" || v == "open"
			})},
			carries: []string{`"mode"`, `"closed" twice`},
		},
		{
			name:    "a RuleKey on a structured rule",
			key:     "attempts",
			item:    Item{RuleKey: "ruled.attempts.rule", Domain: IntegersBetween(1, maxAttempts, attemptsInRange)},
			carries: []string{`"attempts"`, "RuleKey", "ruled.attempts.rule"},
		},
		{
			name:    "a RuleKey on the zero domain",
			key:     "attempts",
			item:    Item{RuleKey: "ruled.attempts.rule"},
			carries: []string{`"attempts"`, "RuleKey", "ruled.attempts.rule"},
		},
		{
			name: "a predicate refusing the lower bound",
			key:  "attempts",
			item: Item{Domain: IntegersBetween(1, maxAttempts, func(v int) bool {
				return v >= 2 && v <= maxAttempts
			})},
			carries: []string{"integers from 1 to 10", "refuses 1, the lower bound"},
		},
		{
			name: "a predicate admitting one step below the lower bound",
			key:  "attempts",
			item: Item{Domain: IntegersBetween(1, maxAttempts, func(v int) bool {
				return v >= 0 && v <= maxAttempts
			})},
			carries: []string{"integers from 1 to 10", "admits 0, one step below the lower bound"},
		},
		{
			name: "a predicate refusing the upper bound",
			key:  "attempts",
			item: Item{Domain: IntegersBetween(1, maxAttempts, func(v int) bool {
				return v >= 1 && v < maxAttempts
			})},
			carries: []string{"integers from 1 to 10", "refuses 10, the upper bound"},
		},
		{
			name: "a predicate admitting one step above the upper bound",
			key:  "attempts",
			item: Item{Domain: IntegersBetween(1, maxAttempts, func(v int) bool {
				return v >= 1 && v <= maxAttempts+1
			})},
			carries: []string{"integers from 1 to 10", "admits 11, one step above the upper bound"},
		},
		{
			name: "a lower bound whose predicate refuses the type's largest value",
			key:  "count",
			item: Item{Domain: IntegersAtLeast(1, func(v int64) bool {
				return v >= 1 && v <= 100
			})},
			carries: []string{`"count"`, "integers of at least 1", "refuses 9223372036854775807"},
		},
		{
			name: "a closed set whose predicate refuses one of its values",
			key:  "mode",
			item: Item{Domain: OneOf([]string{"closed", "open"}, func(v string) bool {
				return v == "closed"
			})},
			carries: []string{`"closed" or "open"`, `refuses "open"`},
		},
		{
			name:     "a default outside the set the rule describes",
			defaults: ruled{Attempts: 100, Count: 5, Window: time.Minute, Mode: "closed"},
			key:      "attempts",
			item:     Item{Domain: IntegersBetween(1, maxAttempts, outsideTheRange)},
			carries:  []string{`"attempts"`, `"100"`, "integers from 1 to 10"},
		},
		{
			name:     "a sensitive default outside the set the rule describes",
			defaults: ruled{Attempts: 100, Count: 5, Window: time.Minute, Mode: "closed"},
			key:      "attempts",
			item:     Item{Sensitive: true, Domain: IntegersBetween(1, maxAttempts, outsideTheRange)},
			carries:  []string{`"attempts"`, "integers from 1 to 10", "withheld"},
			lacks:    "100",
		},
		{
			name:     "a default below the lower bound its rule describes",
			defaults: ruled{Attempts: -5, Count: 5, Small: 5, Window: time.Minute, Mode: "closed"},
			key:      "attempts",
			item:     Item{Domain: IntegersAtLeast(1, func(v int) bool { return v >= 1 || v == -5 })},
			carries:  []string{`"attempts"`, `"-5"`, "integers of at least 1"},
		},
		{
			name:     "a default outside the closed set its rule describes",
			defaults: ruled{Attempts: 3, Count: 5, Small: 5, Window: time.Minute, Mode: "ajar"},
			key:      "mode",
			item: Item{Domain: OneOf([]string{"closed", "open"}, func(v string) bool {
				return v == "closed" || v == "open" || v == "ajar"
			})},
			carries: []string{`"mode"`, `"ajar"`, `"closed" or "open"`},
		},
		{
			name: "an integer rule over an integer type with its own text form",
			key:  "level",
			item: Item{Domain: IntegersBetween(1, maxAttempts, func(v level) bool {
				return v >= 1 && v <= maxAttempts
			})},
			carries: []string{`"level"`, "own text form", "DomainOf"},
		},
		{
			name: "a closed set over a string type with its own text form",
			key:  "tone",
			item: Item{Domain: OneOf([]tone{"warm", "cold"}, func(v tone) bool {
				return v == "warm" || v == "cold"
			})},
			carries: []string{`"tone"`, "own text form", "DomainOf"},
		},
		{
			name:    "a structured rule over another integer type",
			key:     "count",
			item:    Item{Domain: IntegersBetween(1, maxAttempts, attemptsInRange)},
			carries: []string{`"count"`, "the domain is built over int64"},
			lacks:   "DomainOf[int64]",
		},
		{
			name:    "an unsigned lower bound whose predicate admits one step below it",
			key:     "small",
			item:    Item{Domain: IntegersAtLeast[uint8](1, admitsAll)},
			carries: []string{`"small"`, "integers of at least 1", "admits 0, one step below the lower bound"},
		},
		{
			name: "a narrow lower bound whose predicate refuses the type's largest value",
			key:  "small",
			item: Item{Domain: IntegersAtLeast(1, func(v uint8) bool {
				return v >= 1 && v < math.MaxUint8
			})},
			carries: []string{`"small"`, "refuses 255, the largest value of the declared type"},
		},
	}
	for _, c := range cases {
		defaults := c.defaults
		if defaults == (ruled{}) {
			defaults = ruledDefaults()
		}
		err := declarationDefect(t, defaults, c.key, c.item)
		if !errors.Is(err, ErrInvalidDeclaration) {
			t.Errorf("%s: building the key table answered %v, want ErrInvalidDeclaration", c.name, err)
			continue
		}
		for _, part := range append([]string{"test.ruled"}, c.carries...) {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("%s: the defect %q does not carry %s", c.name, err, part)
			}
		}
		if c.lacks != "" && strings.Contains(err.Error(), c.lacks) {
			t.Errorf("%s: the defect %q carries %s, which it must not", c.name, err, c.lacks)
		}
	}
}

// TestABoundThatDriftsFromThePredicatesConstantIsADeclarationDefect checks that a
// bound copied from an old value of the constant the predicate reads fails the
// build, naming the value that gives the drift away.
func TestABoundThatDriftsFromThePredicatesConstantIsADeclarationDefect(t *testing.T) {
	const (
		staleMaxAttempts = 8
		tightMaxAttempts = 6
		windowCeiling    = 30 * time.Minute
	)
	cases := []struct {
		name    string
		key     string
		item    Item
		carries []string
	}{
		{
			name:    "a constant raised past the rule",
			key:     "attempts",
			item:    Item{Domain: IntegersBetween(1, staleMaxAttempts, attemptsInRange)},
			carries: []string{"integers from 1 to 8", "admits 9, one step above the upper bound"},
		},
		{
			name: "a constant lowered below the rule",
			key:  "attempts",
			item: Item{Domain: IntegersBetween(1, staleMaxAttempts, func(v int) bool {
				return v >= 1 && v <= tightMaxAttempts
			})},
			carries: []string{"integers from 1 to 8", "refuses 8, the upper bound"},
		},
		{
			name: "a duration constant lowered below the rule",
			key:  "window",
			item: Item{Domain: DurationsBetween(time.Second, time.Hour, func(v time.Duration) bool {
				return v >= time.Second && v <= windowCeiling
			})},
			carries: []string{"durations from 1s to 1h", "refuses 1h, the upper bound"},
		},
	}
	for _, c := range cases {
		err := declarationDefect(t, ruledDefaults(), c.key, c.item)
		if !errors.Is(err, ErrInvalidDeclaration) {
			t.Errorf("%s: building the key table answered %v, want ErrInvalidDeclaration", c.name, err)
			continue
		}
		for _, part := range c.carries {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("%s: the defect %q does not carry %s", c.name, err, part)
			}
		}
	}
}

// TestDeclaredReportsAStructuredDomainAndItsRuleKey checks that the listing
// carries a structured domain's kind and bounds and a text rule's RuleKey.
func TestDeclaredReportsAStructuredDomainAndItsRuleKey(t *testing.T) {
	keys := tableOf(t, ruledModule(ruledDefaults(), map[string]Item{
		"attempts": {Domain: IntegersBetween(1, maxAttempts, attemptsInRange)},
		"mode": {RuleKey: "ruled.mode.rule", Domain: DomainOf("the two door positions", func(v string) bool {
			return v == "closed" || v == "open"
		})},
	}))
	store, _ := storeOf(t, keys, newRecordingBus())
	seen := map[string]bool{}
	for _, item := range store.Declared() {
		switch item.Key {
		case "ruled.attempts":
			seen[item.Key] = true
			if got := item.Domain.Kind(); got != RuleIntegersBetween {
				t.Errorf("%s reports the kind %q, want %q", item.Key, got, RuleIntegersBetween)
			}
			if lo, hi := item.Domain.Bounds(); lo != 1 || hi != maxAttempts {
				t.Errorf("%s reports the bounds %v and %v, want 1 and %d", item.Key, lo, hi, maxAttempts)
			}
		case "ruled.mode":
			seen[item.Key] = true
			if item.RuleKey != "ruled.mode.rule" || item.Domain.Kind() != RuleText {
				t.Errorf("%s reports the RuleKey %q on a %q rule, want ruled.mode.rule on a text rule",
					item.Key, item.RuleKey, item.Domain.Kind())
			}
		}
	}
	if len(seen) != 2 {
		t.Errorf("Declared lists %v of ruled.attempts and ruled.mode", seen)
	}
}

// TestABoundaryProbeStopsAtTheTypesOwnLimits checks that a bound at the limit of
// its type is not probed past it.
func TestABoundaryProbeStopsAtTheTypesOwnLimits(t *testing.T) {
	type limited struct {
		Level int8
		Huge  uint64
		Small uint8
		Span  time.Duration
	}
	prototype := limited{}
	tableOf(t, declaring("test.limited", Schema{
		Namespace: "limited",
		Mounts:    []Mount{{Value: &prototype}},
		Items: map[string]Item{
			"level": {Domain: IntegersBetween[int8](math.MinInt8, math.MaxInt8, admitsAll)},
			"huge":  {Domain: IntegersBetween[uint64](0, math.MaxUint64, admitsAll)},
			"small": {Domain: IntegersAtLeast[uint8](0, admitsAll)},
			"span":  {Domain: DurationsAtLeast(math.MinInt64, admitsAll)},
		},
	}))
}

// TestAStructuredDomainStaysComparable checks that a structured Domain equals its
// copy and differs from one built by a second call.
func TestAStructuredDomainStaysComparable(t *testing.T) {
	domain := OneOf([]string{"closed", "open"}, admitsAll)
	same := domain
	other := OneOf([]string{"closed", "open"}, admitsAll)
	if domain != same {
		t.Error("a structured Domain compares unequal to its copy")
	}
	if domain == other {
		t.Error("structured Domains from two calls compare equal")
	}
}

// TestAStructuredDomainNeedsAPredicateAndATextRuleTakesARuleKey checks that a
// structured domain with no predicate is a defect and a text rule with a RuleKey
// is not.
func TestAStructuredDomainNeedsAPredicateAndATextRuleTakesARuleKey(t *testing.T) {
	err := declarationDefect(t, ruledDefaults(), "attempts", Item{Domain: IntegersBetween(1, maxAttempts, nil)})
	if !errors.Is(err, ErrInvalidDeclaration) || !strings.Contains(err.Error(), "no predicate") {
		t.Errorf("a structured domain with no predicate answered %v, want a defect naming no predicate", err)
	}
	if err = declarationDefect(t, ruledDefaults(), "attempts", Item{
		RuleKey: "ruled.attempts.rule",
		Domain:  DomainOf(positiveRule, func(v int) bool { return v > 0 }),
	}); err != nil {
		t.Errorf("a text rule with a RuleKey failed the build: %v", err)
	}
}
