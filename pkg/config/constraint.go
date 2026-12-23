package config

import (
	"fmt"
	"math"
	"math/big"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Constraint is a check on one input item's own value. The set is closed: the
// values Range, OneOf, Positive and NonEmpty return are the only implementations.
type Constraint interface {
	fits(t reflect.Type) bool
	holds(v reflect.Value) bool
	requirement(t reflect.Type) string
}

// Range requires a numeric value to lie in the closed interval [min, max]. A
// bound may be ±Inf; a NaN bound, a lower bound above the upper bound or a
// fractional bound on an integer or unsigned leaf makes the declaration
// invalid, and a NaN value never satisfies it. It fits integer, unsigned and
// floating-point leaves, time.Duration included and compared in nanoseconds.
// A float32 leaf is compared at float32 precision, except that a finite bound
// whose magnitude exceeds math.MaxFloat32 is compared in float64.
func Range(min, max float64) Constraint {
	return rangeConstraint{min: min, max: max}
}

// OneOf requires a string value to equal one of values exactly, case-sensitive.
// It fits string leaves; an empty values list makes the declaration invalid.
func OneOf(values ...string) Constraint {
	return oneOfConstraint{values: slices.Clone(values)}
}

// Positive requires a numeric value greater than zero. It fits the numeric
// leaves Range fits.
func Positive() Constraint {
	return positiveConstraint{}
}

// NonEmpty requires a string, string list or container to hold at least one
// element; whitespace counts as content. It fits string, slice, array and map
// leaves.
func NonEmpty() Constraint {
	return nonEmptyConstraint{}
}

type rangeConstraint struct {
	min float64
	max float64
}

func (r rangeConstraint) fits(t reflect.Type) bool {
	return isNumericKind(t.Kind())
}

func (r rangeConstraint) holds(v reflect.Value) bool {
	if math.IsNaN(r.min) || math.IsNaN(r.max) {
		return false
	}
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return int64InRange(v.Int(), r.min, r.max)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return uint64InRange(v.Uint(), r.min, r.max)
	case reflect.Float32:
		return float32InRange(float32(v.Float()), r.min, r.max)
	case reflect.Float64:
		value := v.Float()
		return value >= r.min && value <= r.max
	}
	return false
}

// float32InRange compares a float32 leaf at float32 precision, except that a
// finite bound whose magnitude exceeds math.MaxFloat32 is compared in float64.
// Converting such a bound to float32 yields an infinity or rounds it to
// MaxFloat32, distorting the comparison.
func float32InRange(value float32, min, max float64) bool {
	if !float32BoundAtLeast(value, min) {
		return false
	}
	return float32BoundAtMost(value, max)
}

func float32BoundAtLeast(value float32, bound float64) bool {
	if !math.IsInf(bound, 0) && math.Abs(bound) > math.MaxFloat32 {
		return float64(value) >= bound
	}
	return value >= float32(bound)
}

func float32BoundAtMost(value float32, bound float64) bool {
	if !math.IsInf(bound, 0) && math.Abs(bound) > math.MaxFloat32 {
		return float64(value) <= bound
	}
	return value <= float32(bound)
}

func (r rangeConstraint) requirement(t reflect.Type) string {
	switch {
	case math.IsInf(r.max, 1):
		if math.IsInf(r.min, -1) {
			return "between " + formatBound(r.min, t) + " and " + formatBound(r.max, t)
		}
		return "at least " + formatBound(r.min, t)
	case math.IsInf(r.min, -1):
		return "at most " + formatBound(r.max, t)
	default:
		return "between " + formatBound(r.min, t) + " and " + formatBound(r.max, t)
	}
}

func (r rangeConstraint) defect() string {
	switch {
	case math.IsNaN(r.min):
		return "its lower bound is NaN"
	case math.IsNaN(r.max):
		return "its upper bound is NaN"
	case r.min > r.max:
		return fmt.Sprintf("its lower bound %s is greater than its upper bound %s",
			formatFloat(r.min), formatFloat(r.max))
	}
	return ""
}

func (r rangeConstraint) label() string {
	return "Range(" + formatFloat(r.min) + ", " + formatFloat(r.max) + ")"
}

// nonIntegralRangeDefect reports a finite fractional Range bound on an integer
// or unsigned leaf, which that leaf cannot compare against without rounding.
func nonIntegralRangeDefect(c Constraint, t reflect.Type) string {
	r, ok := c.(rangeConstraint)
	if !ok || !isIntegerKind(t.Kind()) {
		return ""
	}
	if isFractionalBound(r.min) {
		return fmt.Sprintf("its lower bound %s is not an integer, and %s holds integer values",
			formatFloat(r.min), t)
	}
	if isFractionalBound(r.max) {
		return fmt.Sprintf("its upper bound %s is not an integer, and %s holds integer values",
			formatFloat(r.max), t)
	}
	return ""
}

func isFractionalBound(bound float64) bool {
	return !math.IsInf(bound, 0) && !math.IsNaN(bound) && bound != math.Trunc(bound)
}

type oneOfConstraint struct {
	values []string
}

func (o oneOfConstraint) fits(t reflect.Type) bool {
	return t.Kind() == reflect.String
}

func (o oneOfConstraint) holds(v reflect.Value) bool {
	if v.Kind() != reflect.String {
		return false
	}
	return slices.Contains(o.values, v.String())
}

func (o oneOfConstraint) requirement(_ reflect.Type) string {
	return "one of " + quoteValues(o.values)
}

func (o oneOfConstraint) defect() string {
	if len(o.values) == 0 {
		return "it names no value"
	}
	return ""
}

func (o oneOfConstraint) label() string {
	return "OneOf(" + quoteValues(o.values) + ")"
}

type positiveConstraint struct{}

func (positiveConstraint) fits(t reflect.Type) bool {
	return isNumericKind(t.Kind())
}

func (positiveConstraint) holds(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int() > 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return v.Uint() > 0
	case reflect.Float32:
		return float32(v.Float()) > float32(0)
	case reflect.Float64:
		return v.Float() > 0
	}
	return false
}

func (positiveConstraint) requirement(_ reflect.Type) string {
	return "greater than zero"
}

func (positiveConstraint) label() string {
	return "Positive()"
}

type nonEmptyConstraint struct{}

func (nonEmptyConstraint) fits(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.String, reflect.Slice, reflect.Array, reflect.Map:
		return true
	}
	return false
}

func (nonEmptyConstraint) holds(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.String, reflect.Slice, reflect.Array, reflect.Map:
		return v.Len() > 0
	}
	return false
}

func (nonEmptyConstraint) requirement(_ reflect.Type) string {
	return "not empty"
}

func (nonEmptyConstraint) label() string {
	return "NonEmpty()"
}

type constraintDefectReporter interface {
	defect() string
}

type constraintLabeler interface {
	label() string
}

// constraintDefect reports what is wrong with c's own declaration, or the empty
// string when the declaration is well formed.
func constraintDefect(c Constraint) string {
	if c == nil {
		return "a nil constraint states no check"
	}
	if d, ok := c.(constraintDefectReporter); ok {
		return d.defect()
	}
	return ""
}

// constraintLabel renders a constraint for an ErrInvalidSchema failure.
func constraintLabel(c Constraint) string {
	if c == nil {
		return "nil"
	}
	if l, ok := c.(constraintLabeler); ok {
		return l.label()
	}
	return fmt.Sprintf("%T", c)
}

func stripPointers(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

func derefValue(v reflect.Value) (reflect.Value, bool) {
	for v.IsValid() && v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return reflect.Value{}, false
		}
		v = v.Elem()
	}
	if !v.IsValid() {
		return reflect.Value{}, false
	}
	return v, true
}

func isNumericKind(kind reflect.Kind) bool {
	switch kind {
	case reflect.Float32, reflect.Float64:
		return true
	}
	return isIntegerKind(kind)
}

func isIntegerKind(kind reflect.Kind) bool {
	switch kind {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return true
	}
	return false
}

func int64InRange(x int64, min, max float64) bool {
	return compareInt64(x, min) >= 0 && compareInt64(x, max) <= 0
}

func uint64InRange(x uint64, min, max float64) bool {
	return compareUint64(x, min) >= 0 && compareUint64(x, max) <= 0
}

// compareInt64 returns the sign of x minus the exactly compared float64 bound.
// It answers infinite bounds directly and compares the remaining finite bounds
// exactly; a NaN bound never reaches it.
func compareInt64(x int64, bound float64) int {
	switch {
	case math.IsInf(bound, -1):
		return 1
	case math.IsInf(bound, 1):
		return -1
	}
	return new(big.Rat).SetInt64(x).Cmp(new(big.Rat).SetFloat64(bound))
}

// compareUint64 returns the sign of x minus the exactly compared float64 bound.
// It answers infinite bounds directly and compares the remaining finite bounds
// exactly; a NaN bound never reaches it.
func compareUint64(x uint64, bound float64) int {
	switch {
	case math.IsInf(bound, -1):
		return 1
	case math.IsInf(bound, 1):
		return -1
	}
	return new(big.Rat).SetUint64(x).Cmp(new(big.Rat).SetFloat64(bound))
}

func formatBound(bound float64, t reflect.Type) string {
	if math.IsInf(bound, 0) || math.IsNaN(bound) {
		return formatFloat(bound)
	}
	switch {
	case t == durationType:
		return formatDurationBound(bound)
	case isIntegerKind(t.Kind()):
		return formatIntegerBound(bound)
	default:
		return formatFloat(bound)
	}
}

// formatIntegerBound writes the exact integer a float64 bound compares as,
// rather than the shortest decimal that parses back to the same float64.
func formatIntegerBound(bound float64) string {
	if bound != math.Trunc(bound) {
		return formatFloat(bound)
	}
	whole, _ := new(big.Float).SetFloat64(bound).Int(nil)
	return whole.String()
}

// formatDurationBound writes a duration bound as a readable duration when it
// fits in int64 nanoseconds, and as a number of nanoseconds otherwise, so the
// conversion to time.Duration never overflows.
func formatDurationBound(bound float64) string {
	const (
		minInt64Nanoseconds = -9223372036854775808.0
		maxInt64Exclusive   = 9223372036854775808.0
	)
	if bound >= minInt64Nanoseconds && bound < maxInt64Exclusive {
		return time.Duration(bound).String()
	}
	return formatIntegerBound(bound) + "ns"
}

func formatFloat(value float64) string {
	return strconv.FormatFloat(value, 'g', -1, 64)
}

func quoteValues(values []string) string {
	quoted := make([]string, len(values))
	for i, value := range values {
		quoted[i] = strconv.Quote(value)
	}
	return strings.Join(quoted, ", ")
}
