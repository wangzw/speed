package config

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core"
)

type (
	constrainedInt      int
	constrainedUint     uint
	constrainedFloat    float64
	constrainedString   string
	constrainedDuration time.Duration
	constrainedStrings  []string
	constrainedMap      map[string]string
)

// TestConstraintFits checks which leaf types each constructor accepts. fits
// receives the leaf type after pointers are stripped (see
// TestDecodeConstraintStripsPointersForFitsAndRequirement).
func TestConstraintFits(t *testing.T) {
	numeric := []reflect.Type{
		reflect.TypeFor[int](),
		reflect.TypeFor[int8](),
		reflect.TypeFor[int16](),
		reflect.TypeFor[int32](),
		reflect.TypeFor[int64](),
		reflect.TypeFor[uint](),
		reflect.TypeFor[uint8](),
		reflect.TypeFor[uint16](),
		reflect.TypeFor[uint32](),
		reflect.TypeFor[uint64](),
		reflect.TypeFor[uintptr](),
		reflect.TypeFor[float32](),
		reflect.TypeFor[float64](),
		reflect.TypeFor[time.Duration](),
		reflect.TypeFor[constrainedInt](),
		reflect.TypeFor[constrainedUint](),
		reflect.TypeFor[constrainedFloat](),
		reflect.TypeFor[constrainedDuration](),
	}
	for _, typ := range numeric {
		if !Range(0, 1).fits(typ) {
			t.Errorf("Range does not fit numeric leaf %s", typ)
		}
		if !Positive().fits(typ) {
			t.Errorf("Positive does not fit numeric leaf %s", typ)
		}
		for _, c := range []Constraint{OneOf("a"), NonEmpty()} {
			if c.fits(typ) {
				t.Errorf("%s fits numeric leaf %s", constraintLabel(c), typ)
			}
		}
	}

	for _, typ := range []reflect.Type{
		reflect.TypeFor[string](),
		reflect.TypeFor[bool](),
		reflect.TypeFor[[]string](),
		reflect.TypeFor[[]int](),
		reflect.TypeFor[map[string]string](),
		reflect.TypeFor[struct{}](),
		reflect.TypeFor[time.Time](),
	} {
		if Range(0, 1).fits(typ) {
			t.Errorf("Range fits non-numeric leaf %s", typ)
		}
		if Positive().fits(typ) {
			t.Errorf("Positive fits non-numeric leaf %s", typ)
		}
	}

	for _, typ := range []reflect.Type{
		reflect.TypeFor[string](),
		reflect.TypeFor[constrainedString](),
	} {
		if !OneOf("a").fits(typ) {
			t.Errorf("OneOf does not fit string leaf %s", typ)
		}
		if Range(0, 1).fits(typ) {
			t.Errorf("Range fits string leaf %s", typ)
		}
	}

	for _, typ := range []reflect.Type{
		reflect.TypeFor[string](),
		reflect.TypeFor[constrainedString](),
		reflect.TypeFor[[]string](),
		reflect.TypeFor[constrainedStrings](),
		reflect.TypeFor[[2]string](),
		reflect.TypeFor[[]int](),
		reflect.TypeFor[[1]int](),
		reflect.TypeFor[map[string]string](),
		reflect.TypeFor[constrainedMap](),
		reflect.TypeFor[[]byte](),
	} {
		if !NonEmpty().fits(typ) {
			t.Errorf("NonEmpty does not fit string or container leaf %s", typ)
		}
	}

	for _, typ := range []reflect.Type{
		reflect.TypeFor[int](),
		reflect.TypeFor[float64](),
		reflect.TypeFor[time.Duration](),
		reflect.TypeFor[bool](),
		reflect.TypeFor[struct{}](),
		reflect.TypeFor[time.Time](),
	} {
		if NonEmpty().fits(typ) {
			t.Errorf("NonEmpty fits scalar leaf %s", typ)
		}
	}
}

// TestRangeHolds checks Range's inclusive bounds, one-sided forms, NaN rejection and exact integer comparison.
func TestRangeHolds(t *testing.T) {
	inclusive := Range(1, 3)
	inside := []any{
		int(1), int(2), int(3),
		int8(1), int8(3),
		int16(1), int16(3),
		int32(1), int32(3),
		int64(1), int64(3),
		uint(1), uint(3),
		uint8(1), uint8(3),
		uint16(1), uint16(3),
		uint32(1), uint32(3),
		uint64(1), uint64(3),
		uintptr(1), uintptr(3),
		float32(1), float32(2.5), float32(3),
		float64(1), float64(2.5), float64(3),
		time.Duration(1), time.Duration(3),
		constrainedInt(2), constrainedUint(2), constrainedFloat(2), constrainedDuration(2),
	}
	for _, value := range inside {
		if !inclusive.holds(reflect.ValueOf(value)) {
			t.Errorf("Range(1, 3) rejects %v (%T)", value, value)
		}
	}
	outside := []any{
		int(0), int(4),
		int8(0), int8(4),
		int16(0), int16(4),
		int32(0), int32(4),
		int64(0), int64(4),
		uint(0), uint(4),
		uint8(0), uint8(4),
		uint16(0), uint16(4),
		uint32(0), uint32(4),
		uint64(0), uint64(4),
		uintptr(0), uintptr(4),
		float32(0), float32(4),
		float64(0), float64(4),
		time.Duration(0), time.Duration(4),
		constrainedInt(0), constrainedInt(4),
		constrainedUint(0), constrainedUint(4),
		constrainedFloat(0), constrainedFloat(4),
		constrainedDuration(0), constrainedDuration(4),
	}
	for _, value := range outside {
		if inclusive.holds(reflect.ValueOf(value)) {
			t.Errorf("Range(1, 3) accepts %v (%T)", value, value)
		}
	}

	atLeast := Range(2, math.Inf(1))
	for _, value := range []any{int(2), int(3), uint(2), float64(2), time.Duration(2), constrainedInt(2)} {
		if !atLeast.holds(reflect.ValueOf(value)) {
			t.Errorf("Range(2, +Inf) rejects %v (%T)", value, value)
		}
	}
	for _, value := range []any{int(1), uint(1), float64(1), time.Duration(1)} {
		if atLeast.holds(reflect.ValueOf(value)) {
			t.Errorf("Range(2, +Inf) accepts %v (%T)", value, value)
		}
	}

	atMost := Range(math.Inf(-1), 2)
	for _, value := range []any{int(2), int(1), uint(2), float64(2), time.Duration(2)} {
		if !atMost.holds(reflect.ValueOf(value)) {
			t.Errorf("Range(-Inf, 2) rejects %v (%T)", value, value)
		}
	}
	for _, value := range []any{int(3), uint(3), float64(3), time.Duration(3)} {
		if atMost.holds(reflect.ValueOf(value)) {
			t.Errorf("Range(-Inf, 2) accepts %v (%T)", value, value)
		}
	}

	everyFloat := Range(math.Inf(-1), math.Inf(1))
	if !everyFloat.holds(reflect.ValueOf(int(42))) || !everyFloat.holds(reflect.ValueOf(1.5)) {
		t.Error("Range(-Inf, +Inf) rejects a finite number")
	}
	for _, c := range []Constraint{Range(0, 10), everyFloat, Positive()} {
		for _, value := range []any{math.NaN(), float32(math.NaN())} {
			if c.holds(reflect.ValueOf(value)) {
				t.Errorf("%s accepts NaN (%T)", constraintLabel(c), value)
			}
		}
	}

	fractional := Range(1.5, 2.5)
	if !fractional.holds(reflect.ValueOf(int(2))) {
		t.Error("Range(1.5, 2.5) rejects int 2")
	}
	if fractional.holds(reflect.ValueOf(int(1))) || fractional.holds(reflect.ValueOf(int(3))) {
		t.Error("Range(1.5, 2.5) accepts an integer outside the interval")
	}

	const limit = 1 << 53
	upToLimit := Range(0, float64(limit))
	for _, value := range []any{int64(limit), uint64(limit), float64(limit)} {
		if !upToLimit.holds(reflect.ValueOf(value)) {
			t.Errorf("Range(0, 1<<53) rejects the bound %v (%T)", value, value)
		}
	}
	for _, value := range []any{int64(limit + 1), uint64(limit + 1)} {
		if upToLimit.holds(reflect.ValueOf(value)) {
			t.Errorf("Range(0, 1<<53) accepts %v (%T), compared after rounding to float64", value, value)
		}
	}
	if upToLimit.holds(reflect.ValueOf(int64(-1))) {
		t.Error("Range(0, 1<<53) accepts a negative integer")
	}

	signed := Range(-float64(limit), float64(limit))
	if signed.holds(reflect.ValueOf(int64(-limit - 1))) {
		t.Error("Range(-(1<<53), 1<<53) accepts -(1<<53)-1, compared after rounding to float64")
	}

	largeUnsigned := Range(0, float64(1<<63))
	if !largeUnsigned.holds(reflect.ValueOf(uint64(1 << 63))) {
		t.Error("Range(0, 2^63) rejects 2^63 on a uint64 leaf")
	}
	if largeUnsigned.holds(reflect.ValueOf(uint64(1<<63 + 1024))) {
		t.Error("Range(0, 2^63) accepts 2^63+1024 on a uint64 leaf, compared after rounding to float64")
	}

	float32Bounds := Range(0, 0.1)
	for _, value := range []float32{0, 0.1, 0.05} {
		if !float32Bounds.holds(reflect.ValueOf(value)) {
			t.Errorf("Range(0, 0.1) rejects float32 %v; a float32 leaf compares against bounds converted to float32", value)
		}
	}
	if float32Bounds.holds(reflect.ValueOf(float32(0.2))) {
		t.Error("Range(0, 0.1) accepts float32 0.2")
	}
}

// TestRangeFloat32BoundOutsideFloat32Range checks that a finite bound beyond
// math.MaxFloat32 is compared in float64, so an infinite leaf value never
// passes a finite bound.
func TestRangeFloat32BoundOutsideFloat32Range(t *testing.T) {
	positiveOverflow := Range(0, 1e39)
	if positiveOverflow.holds(reflect.ValueOf(float32(math.Inf(1)))) {
		t.Error("Range(0, 1e39) accepts float32 +Inf; a finite bound above math.MaxFloat32 compares in float64")
	}
	if !positiveOverflow.holds(reflect.ValueOf(float32(math.MaxFloat32))) {
		t.Error("Range(0, 1e39) rejects float32 MaxFloat32")
	}
	negativeOverflow := Range(-1e39, 0)
	if negativeOverflow.holds(reflect.ValueOf(float32(math.Inf(-1)))) {
		t.Error("Range(-1e39, 0) accepts float32 -Inf; a finite bound below -math.MaxFloat32 compares in float64")
	}
	if !negativeOverflow.holds(reflect.ValueOf(float32(-math.MaxFloat32))) {
		t.Error("Range(-1e39, 0) rejects float32 -MaxFloat32")
	}
	if !Range(0, math.Inf(1)).holds(reflect.ValueOf(float32(math.Inf(1)))) {
		t.Error("Range(0, +Inf) rejects float32 +Inf")
	}
}

// TestPositiveHolds checks Positive against zero, negatives and NaNs on every numeric kind it fits.
func TestPositiveHolds(t *testing.T) {
	positive := Positive()
	for _, value := range []any{
		int(1), int8(1), int16(1), int32(1), int64(1),
		uint(1), uint8(1), uint16(1), uint32(1), uint64(1), uintptr(1),
		float32(0.5), float32(math.SmallestNonzeroFloat32), float64(0.5), time.Duration(time.Nanosecond),
		constrainedInt(1), constrainedUint(1), constrainedFloat(0.5), constrainedDuration(1),
	} {
		if !positive.holds(reflect.ValueOf(value)) {
			t.Errorf("Positive rejects %v (%T)", value, value)
		}
	}
	for _, value := range []any{
		int(0), int(-1),
		int8(0), int8(-1),
		int16(0), int16(-1),
		int32(0), int32(-1),
		int64(0), int64(-1),
		uint(0), uint8(0), uint16(0), uint32(0), uint64(0), uintptr(0),
		float32(0), float32(-0.5), float64(0), float64(-0.5),
		math.NaN(), float32(math.NaN()),
		time.Duration(0), -time.Duration(time.Nanosecond),
		constrainedInt(0), constrainedInt(-1),
		constrainedUint(0),
		constrainedFloat(0), constrainedFloat(-0.5),
		constrainedDuration(0),
	} {
		if positive.holds(reflect.ValueOf(value)) {
			t.Errorf("Positive accepts %v (%T)", value, value)
		}
	}
}

// TestOneOfHolds checks that OneOf compares strings exactly and case-sensitively.
func TestOneOfHolds(t *testing.T) {
	choice := OneOf("debug", "info")
	for _, value := range []any{"debug", "info", constrainedString("debug")} {
		if !choice.holds(reflect.ValueOf(value)) {
			t.Errorf("OneOf rejects %v (%T)", value, value)
		}
	}
	for _, value := range []any{"Debug", "debug ", "debug\t", "de", "", "DEBUG", "info2"} {
		if choice.holds(reflect.ValueOf(value)) {
			t.Errorf("OneOf accepts %q", value)
		}
	}
}

// TestNonEmptyHolds checks NonEmpty on strings, string lists and containers.
func TestNonEmptyHolds(t *testing.T) {
	nonEmpty := NonEmpty()
	for _, value := range []any{
		" ", "\t\n", "a", constrainedString("x"),
		[]string{"a"},
		[]string{""},
		constrainedStrings{"a"},
		map[string]string{"a": ""},
		constrainedMap{"a": "b"},
		[]int{0},
		[1]int{},
		[]struct{ X int }{{}},
		[]byte{0},
	} {
		if !nonEmpty.holds(reflect.ValueOf(value)) {
			t.Errorf("NonEmpty rejects %v (%T)", value, value)
		}
	}
	for _, value := range []any{
		"", constrainedString(""),
		[]string(nil),
		[]string{},
		constrainedStrings(nil),
		constrainedStrings{},
		map[string]string(nil),
		map[string]string{},
		constrainedMap(nil),
		constrainedMap{},
		[]int{},
		[0]int{},
		[]struct{ X int }{},
		[]byte{},
	} {
		if nonEmpty.holds(reflect.ValueOf(value)) {
			t.Errorf("NonEmpty accepts %v (%T)", value, value)
		}
	}
}

// TestConstraintRequirement checks the requirement text each constructor gives for its leaf type.
func TestConstraintRequirement(t *testing.T) {
	cases := []struct {
		name       string
		constraint Constraint
		typ        reflect.Type
		want       string
	}{
		{"range on int", Range(1, 10), reflect.TypeFor[int](), "between 1 and 10"},
		{"range on int without a fraction", Range(0, float64(1<<53)), reflect.TypeFor[int64](), "between 0 and 9007199254740992"},
		{"range on int writes the exact integer bound", Range(0, 1.2345678901234568e20), reflect.TypeFor[int64](), "between 0 and 123456789012345683968"},
		{"range on uint writes the exact integer bound", Range(-1.2345678901234568e20, 0), reflect.TypeFor[uint64](), "between -123456789012345683968 and 0"},
		{"range on float", Range(0.5, 2.5), reflect.TypeFor[float64](), "between 0.5 and 2.5"},
		{"range on float32 keeps the declared bound", Range(0, 0.1), reflect.TypeFor[float32](), "between 0 and 0.1"},
		{"range with negative bounds", Range(-3, -1), reflect.TypeFor[int](), "between -3 and -1"},
		{"range with only a lower bound", Range(2, math.Inf(1)), reflect.TypeFor[int](), "at least 2"},
		{"range with only an upper bound", Range(math.Inf(-1), 2), reflect.TypeFor[int](), "at most 2"},
		{"range on duration", Range(float64(time.Second), float64(5*time.Second)), reflect.TypeFor[time.Duration](), "between 1s and 5s"},
		{"range on duration with a fraction", Range(float64(500*time.Millisecond), float64(1500*time.Millisecond)), reflect.TypeFor[time.Duration](), "between 500ms and 1.5s"},
		{"range on duration with only a lower bound", Range(float64(time.Second), math.Inf(1)), reflect.TypeFor[time.Duration](), "at least 1s"},
		{"range on duration with only an upper bound", Range(math.Inf(-1), float64(5*time.Second)), reflect.TypeFor[time.Duration](), "at most 5s"},
		{"range on duration beyond int64 nanoseconds above", Range(float64(1<<63), math.Inf(1)), reflect.TypeFor[time.Duration](), "at least 9223372036854775808ns"},
		{"range on duration beyond int64 nanoseconds below", Range(math.Inf(-1), -1e19), reflect.TypeFor[time.Duration](), "at most -10000000000000000000ns"},
		{"one of", OneOf("a", "b"), reflect.TypeFor[string](), `one of "a", "b"`},
		{"one of keeps declaration order", OneOf("b", "a"), reflect.TypeFor[string](), `one of "b", "a"`},
		{"one of quotes its values", OneOf(`a"b`), reflect.TypeFor[string](), `one of "a\"b"`},
		{"one of a single value", OneOf("only"), reflect.TypeFor[string](), `one of "only"`},
		{"positive", Positive(), reflect.TypeFor[int](), "greater than zero"},
		{"positive on duration", Positive(), reflect.TypeFor[time.Duration](), "greater than zero"},
		{"non empty", NonEmpty(), reflect.TypeFor[string](), "not empty"},
		{"non empty on container", NonEmpty(), reflect.TypeFor[[]string](), "not empty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.constraint.requirement(tc.typ); got != tc.want {
				t.Fatalf("requirement for %s reads %q, want %q", tc.typ, got, tc.want)
			}
		})
	}
}

// TestConstraintCollectionRejectsInvalidDeclarations checks that Load refuses a constraint that does not fit its leaf or is defective.
func TestConstraintCollectionRejectsInvalidDeclarations(t *testing.T) {
	type carrier struct {
		Int    int
		Uint   uint
		String string
		Labels map[string]string
		List   []string
		TTL    time.Duration
		Opt    *int
	}
	cases := []struct {
		name        string
		key         string
		constraints []Constraint
		want        []string
	}{
		{"OneOf on an int", "int", []Constraint{OneOf("a")}, []string{"server", `"int"`, "OneOf"}},
		{"Range on a string", "string", []Constraint{Range(1, 2)}, []string{"server", `"string"`, "Range"}},
		{"Positive on a container", "labels", []Constraint{Positive()}, []string{"server", `"labels"`, "Positive"}},
		{"NonEmpty on an int", "int", []Constraint{NonEmpty()}, []string{"server", `"int"`, "NonEmpty"}},
		{"a nil constraint", "int", []Constraint{nil}, []string{"server", `"int"`, "nil"}},
		{"Range with its bounds reversed", "int", []Constraint{Range(2, 1)}, []string{"server", `"int"`, "Range(2, 1)"}},
		{"Range with a NaN bound", "int", []Constraint{Range(math.NaN(), 1)}, []string{"server", `"int"`, "Range(NaN, 1)"}},
		{"Range with a fractional lower bound on an int", "int", []Constraint{Range(1.5, 3)}, []string{"server", `"int"`, "Range(1.5, 3)", "not an integer"}},
		{"Range with a fractional upper bound on an int", "int", []Constraint{Range(0, 2.5)}, []string{"server", `"int"`, "Range(0, 2.5)", "not an integer"}},
		{"Range with a fractional bound on a uint", "uint", []Constraint{Range(0.5, 3)}, []string{"server", `"uint"`, "Range(0.5, 3)", "not an integer"}},
		{"Range with a fractional bound on a pointer to int", "opt", []Constraint{Range(0, 2.5)}, []string{"server", `"opt"`, "Range(0, 2.5)", "not an integer"}},
		{"Range with a fractional bound on a duration", "ttl", []Constraint{Range(0.5, 10)}, []string{"server", `"ttl"`, "Range(0.5, 10)", "not an integer"}},
		{"OneOf with no values", "string", []Constraint{OneOf()}, []string{"server", `"string"`, "OneOf()"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := core.New()
			reg.Register(declaring("server", Schema{
				Mounts: mount(&carrier{}),
				Items:  map[string]Item{tc.key: {Constraints: tc.constraints}},
			}))
			_, err := Load(t.Context(), reg, nil)
			if !errors.Is(err, ErrInvalidSchema) {
				t.Fatalf("Load returned %v, want ErrInvalidSchema", err)
			}
			for _, fragment := range tc.want {
				if !strings.Contains(err.Error(), fragment) {
					t.Errorf("rejection reads %q, which does not mention %q", err, fragment)
				}
			}
		})
	}
}

// TestConstraintCollectionRejectsInvalidClientItem checks that Execute refuses an invalid constraint on a client command item.
func TestConstraintCollectionRejectsInvalidClientItem(t *testing.T) {
	run := &treeRun{}
	a, _, _ := treeApp(treeRegistry(t, run, nil), "task", "submit")
	params := struct{ Count int }{}
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Params: &params,
		Items: map[string]Item{
			"count": {Origins: OriginFlag, FlagName: "count", Constraints: []Constraint{OneOf("a")}},
		},
	}, nil)

	err := executesWithoutPanicking(t, a)
	if !errors.Is(err, ErrInvalidSchema) {
		t.Fatalf("Execute returned %v, want ErrInvalidSchema", err)
	}
	for _, fragment := range []string{"task submit", `"count"`, "OneOf"} {
		if !strings.Contains(err.Error(), fragment) {
			t.Errorf("rejection reads %q, which does not mention %q", err, fragment)
		}
	}
}

// TestConstraintCollectionRejectsFractionalRangeOnClientItem checks that
// Execute refuses a fractional range bound on a client command's integer item.
func TestConstraintCollectionRejectsFractionalRangeOnClientItem(t *testing.T) {
	run := &treeRun{}
	a, _, _ := treeApp(treeRegistry(t, run, nil), "task", "submit")
	params := struct{ Count int }{}
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Params: &params,
		Items: map[string]Item{
			"count": {Origins: OriginFlag, FlagName: "count", Constraints: []Constraint{Range(0.5, 10)}},
		},
	}, nil)

	err := executesWithoutPanicking(t, a)
	if !errors.Is(err, ErrInvalidSchema) {
		t.Fatalf("Execute returned %v, want ErrInvalidSchema", err)
	}
	for _, fragment := range []string{"task submit", `"count"`, "Range(0.5, 10)", "not an integer"} {
		if !strings.Contains(err.Error(), fragment) {
			t.Errorf("rejection reads %q, which does not mention %q", err, fragment)
		}
	}
}

// TestConstraintAcceptsPointerLeaf checks that a pointer leaf is judged by the type it points to.
func TestConstraintAcceptsPointerLeaf(t *testing.T) {
	type carrier struct {
		Count *int
	}
	schema := Schema{
		Mounts: mount(&carrier{}),
		Items:  map[string]Item{"count": {Constraints: []Constraint{Positive()}}},
	}
	if _, err := expandSchema("server", schema, ""); err != nil {
		t.Fatalf("expanding a pointer leaf with Positive failed: %v", err)
	}
	reg := core.New()
	reg.Register(declaring("server", schema))
	if _, err := Load(t.Context(), reg, nil); err != nil {
		t.Fatalf("loading a pointer leaf with Positive failed: %v", err)
	}
}

// TestConstraintAcceptsEachConstructorOnFittingLeaves checks that a declaration carrying every constructor is accepted.
func TestConstraintAcceptsEachConstructorOnFittingLeaves(t *testing.T) {
	type carrier struct {
		Count  int
		Ratio  float32
		Level  string
		Tags   []string
		Labels map[string]string
		TTL    time.Duration
	}
	items := map[string]Item{
		"count":  {Constraints: []Constraint{Range(1, 100), Positive()}},
		"ratio":  {Constraints: []Constraint{Range(0, 0.1), Positive()}},
		"level":  {Constraints: []Constraint{OneOf("debug", "info"), NonEmpty()}},
		"tags":   {Constraints: []Constraint{NonEmpty()}},
		"labels": {Constraints: []Constraint{NonEmpty()}},
		"ttl":    {Constraints: []Constraint{Positive(), Range(float64(time.Second), float64(time.Hour))}},
	}
	byPath := expandOne(t, Schema{Mounts: mount(&carrier{}), Items: items}, "")
	for key, item := range items {
		expanded := byPath[key]
		if expanded == nil {
			t.Fatalf("expansion produced paths %v, want %q", pathsOf(byPath), key)
		}
		if got := len(expanded.item.Constraints); got != len(item.Constraints) {
			t.Errorf("item %q carries %d constraints, want %d", key, got, len(item.Constraints))
		}
	}
}
