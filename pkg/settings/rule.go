package settings

import (
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Integer is the integer types a structured rule bounds. time.Duration is in it
// by its underlying type; a duration is bounded with DurationsBetween or
// DurationsAtLeast, and an integer rule over one is a declaration defect.
type Integer interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 | ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64
}

// RuleKind is the form a domain's rule takes. The zero value is the zero Domain's.
type RuleKind string

const (
	// RuleNone is the kind of the zero Domain.
	RuleNone RuleKind = ""
	// RuleText is the kind of a text rule, which DomainOf builds.
	RuleText RuleKind = "text"
	// RuleIntegersBetween is the kind IntegersBetween builds.
	RuleIntegersBetween RuleKind = "integers-between"
	// RuleIntegersAtLeast is the kind IntegersAtLeast builds.
	RuleIntegersAtLeast RuleKind = "integers-at-least"
	// RuleDurationsBetween is the kind DurationsBetween builds.
	RuleDurationsBetween RuleKind = "durations-between"
	// RuleDurationsAtLeast is the kind DurationsAtLeast builds.
	RuleDurationsAtLeast RuleKind = "durations-at-least"
	// RuleBytesAtLeast is the kind BytesAtLeast builds.
	RuleBytesAtLeast RuleKind = "bytes-at-least"
	// RuleOneOf is the kind OneOf builds.
	RuleOneOf RuleKind = "one-of"
)

// IntegersBetween builds the domain of an integer item whose structured rule is
// the integers from lo to hi. admits judges a write as it does for DomainOf.
func IntegersBetween[T Integer](lo, hi T, admits func(value T) bool) Domain {
	return between(RuleIntegersBetween, "integers", lo, hi, formatInteger[T], admits)
}

// IntegersAtLeast builds the domain of an integer item whose structured rule is
// the integers of at least lo. admits judges a write as it does for DomainOf.
func IntegersAtLeast[T Integer](lo T, admits func(value T) bool) Domain {
	return atLeast(RuleIntegersAtLeast, "integers", lo, formatInteger[T], admits)
}

// DurationsBetween builds the domain of a time.Duration item whose structured
// rule is the durations from lo to hi. admits judges a write as it does for
// DomainOf.
func DurationsBetween(lo, hi time.Duration, admits func(value time.Duration) bool) Domain {
	return between(RuleDurationsBetween, "durations", lo, hi, formatDuration, admits)
}

// DurationsAtLeast builds the domain of a time.Duration item whose structured
// rule is the durations of at least lo. admits judges a write as it does for
// DomainOf.
func DurationsAtLeast(lo time.Duration, admits func(value time.Duration) bool) Domain {
	return atLeast(RuleDurationsAtLeast, "durations", lo, formatDuration, admits)
}

// BytesAtLeast builds the domain of an integer item counting bytes whose
// structured rule is the sizes of at least lo. admits judges a write as it does
// for DomainOf.
func BytesAtLeast[T Integer](lo T, admits func(value T) bool) Domain {
	return atLeast(RuleBytesAtLeast, "sizes", lo, formatBytes[T], admits)
}

// OneOf builds the domain of a string item whose structured rule is the closed
// set of values, in the order given; later changes to values do not reach it.
// admits judges a write as it does for DomainOf.
func OneOf[T ~string](values []T, admits func(value T) bool) Domain {
	texts := make([]string, len(values))
	quoted := make([]string, len(values))
	for i, value := range values {
		texts[i], quoted[i] = string(value), strconv.Quote(string(value))
	}
	rule := strings.Join(quoted, "")
	if n := len(quoted); n > 1 {
		rule = strings.Join(quoted[:n-1], ", ") + " or " + quoted[n-1]
	}
	d := DomainOf(rule, admits)
	judge := d.judge
	judge.kind, judge.values = RuleOneOf, texts
	if len(texts) == 0 {
		judge.shape = "its closed set is empty, so no write could store anything"
	}
	for i, text := range texts {
		if slices.Contains(texts[:i], text) {
			judge.shape = fmt.Sprintf("its closed set lists %q twice", text)
			break
		}
	}
	judge.describes = func(value any) bool {
		typed, ok := value.(T)
		return ok && slices.Contains(texts, string(typed))
	}
	judge.probe = func() string {
		for _, text := range texts {
			if !admits(T(text)) {
				return probeDefect(rule, "refuses "+strconv.Quote(text)+", one of the values the rule lists")
			}
		}
		return ""
	}
	return d
}

// Kind is the form of the domain's rule: RuleNone for the zero Domain, RuleText
// for DomainOf, the constructor's kind for a structured rule.
func (d Domain) Kind() RuleKind {
	if d.judge == nil {
		return RuleNone
	}
	return d.judge.kind
}

// Bounds is a structured rule's bounds as values of the declared type: lo and hi
// of a range, lo and nil of a lower bound, nil and nil for any other kind.
func (d Domain) Bounds() (lo, hi any) {
	if d.judge == nil {
		return nil, nil
	}
	return d.judge.lo, d.judge.hi
}

// Values is a copy of a OneOf rule's values in the order given, nil for any other kind.
func (d Domain) Values() []string {
	if d.judge == nil {
		return nil
	}
	return slices.Clone(d.judge.values)
}

func between[T Integer](kind RuleKind, noun string, lo, hi T, format func(T) string, admits func(value T) bool) Domain {
	rule := fmt.Sprintf("%s from %s to %s", noun, format(lo), format(hi))
	d := DomainOf(rule, admits)
	judge := d.judge
	judge.kind, judge.lo, judge.hi = kind, lo, hi
	if lo > hi {
		judge.shape = fmt.Sprintf("its rule, %s, puts the lower bound above the upper bound, so it "+
			"describes no value", rule)
	}
	judge.describes = func(value any) bool {
		typed, ok := value.(T)
		return ok && lo <= typed && typed <= hi
	}
	judge.probe = func() string {
		lowest, highest := typeLimits[T]()
		switch {
		case !admits(lo):
			return probeDefect(rule, "refuses "+format(lo)+", the lower bound")
		case !admits(hi):
			return probeDefect(rule, "refuses "+format(hi)+", the upper bound")
		case lo > lowest && admits(lo-1):
			return probeDefect(rule, "admits "+format(lo-1)+", one step below the lower bound")
		case hi < highest && admits(hi+1):
			return probeDefect(rule, "admits "+format(hi+1)+", one step above the upper bound")
		}
		return ""
	}
	return d
}

func atLeast[T Integer](kind RuleKind, noun string, lo T, format func(T) string, admits func(value T) bool) Domain {
	rule := fmt.Sprintf("%s of at least %s", noun, format(lo))
	d := DomainOf(rule, admits)
	judge := d.judge
	judge.kind, judge.lo = kind, lo
	judge.describes = func(value any) bool {
		typed, ok := value.(T)
		return ok && typed >= lo
	}
	judge.probe = func() string {
		lowest, highest := typeLimits[T]()
		switch {
		case !admits(lo):
			return probeDefect(rule, "refuses "+format(lo)+", the lower bound")
		case lo > lowest && admits(lo-1):
			return probeDefect(rule, "admits "+format(lo-1)+", one step below the lower bound")
		case !admits(highest):
			return probeDefect(rule, "refuses "+format(highest)+", the largest value of the declared type")
		}
		return ""
	}
	return d
}

func probeDefect(rule, finding string) string {
	return fmt.Sprintf("its rule, %s, is not what its predicate judges: the predicate %s. The rule "+
		"takes its bounds from the constants the predicate uses", rule, finding)
}

// kindDefect reports a structured rule whose kind does not fit the declared type.
func kindDefect(judge *domainJudge, entry keyEntry) string {
	switch judge.kind {
	case RuleIntegersBetween, RuleIntegersAtLeast, RuleBytesAtLeast:
		switch entry.kind {
		case kindInt, kindUint:
			return ""
		case kindDuration:
			return fmt.Sprintf("its rule, %s, bounds integers, and the item is a time.Duration. A "+
				"duration is bounded with DurationsBetween or DurationsAtLeast", judge.rule)
		}
	case RuleOneOf:
		if entry.kind == kindString {
			return ""
		}
	default:
		return ""
	}
	return fmt.Sprintf("its rule, %s, describes plain values, and the item is declared as %s, which "+
		"is written in its own text form, so its domain is built with DomainOf", judge.rule, typeName(entry.typ))
}

// describedDefect probes a structured rule's bounds against its predicate and
// holds the default, which the predicate admits, to the set the rule describes.
func describedDefect(judge *domainJudge, entry keyEntry, value any) string {
	if judge.probe == nil {
		return ""
	}
	if defect := judge.probe(); defect != "" {
		return defect
	}
	switch {
	case judge.describes(value):
		return ""
	case entry.item.Sensitive:
		return fmt.Sprintf("its default is outside the set its rule, %s, describes, so a surface "+
			"showing the rule would leave out the value the item holds. The default is withheld: "+
			"the item is marked sensitive", judge.rule)
	}
	return fmt.Sprintf("its default, %q, is outside the set its rule, %s, describes, so a surface "+
		"showing the rule would leave out the value the item holds", entry.defText, judge.rule)
}

func typeLimits[T Integer]() (lowest, highest T) {
	shift := 64 - reflect.TypeFor[T]().Bits()
	low, high := reflect.ValueOf(&lowest).Elem(), reflect.ValueOf(&highest).Elem()
	if high.CanUint() {
		high.SetUint(math.MaxUint64 >> shift)
	} else {
		low.SetInt(math.MinInt64 >> shift)
		high.SetInt(math.MaxInt64 >> shift)
	}
	return lowest, highest
}

func formatInteger[T Integer](value T) string {
	v := reflect.ValueOf(value)
	if v.CanInt() {
		return strconv.FormatInt(v.Int(), 10)
	}
	return strconv.FormatUint(v.Uint(), 10)
}

var durationUnits = [...]struct {
	size time.Duration
	name string
}{
	{time.Hour, "h"},
	{time.Minute, "m"},
	{time.Second, "s"},
	{time.Millisecond, "ms"},
	{time.Microsecond, "µs"},
	{time.Nanosecond, "ns"},
}

// formatDuration writes d with hours as its largest unit, so the text is one
// time.ParseDuration reads back. The arithmetic stays signed: the magnitude of
// math.MinInt64 does not fit in a time.Duration.
func formatDuration(d time.Duration) string {
	if d == 0 {
		return "0s"
	}
	var b strings.Builder
	sign := time.Duration(1)
	if d < 0 {
		b.WriteByte('-')
		sign = -1
	}
	for _, unit := range durationUnits {
		if count := d / unit.size * sign; count != 0 {
			b.WriteString(strconv.FormatInt(int64(count), 10))
			b.WriteString(unit.name)
			d %= unit.size
		}
	}
	return b.String()
}

var byteUnits = [...]string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}

func formatBytes[T Integer](value T) string {
	exact := formatInteger(value)
	v := reflect.ValueOf(value)
	var size uint64
	if !v.CanInt() || v.Int() > 0 {
		size = v.Convert(reflect.TypeFor[uint64]()).Uint()
	}
	unit := 0
	for size >= 1024 && size%1024 == 0 {
		size /= 1024
		unit++
	}
	switch {
	case unit > 0:
		return fmt.Sprintf("%d %s (%s bytes)", size, byteUnits[unit-1], exact)
	case exact == "1":
		return "1 byte"
	}
	return exact + " bytes"
}
