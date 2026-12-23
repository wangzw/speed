package config

import (
	"context"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core"
)

func numericKind(k reflect.Kind) bool {
	switch k {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64:
		return true
	}
	return false
}

func numericAsFloat(v reflect.Value) (float64, bool) {
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(v.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return float64(v.Uint()), true
	case reflect.Float32, reflect.Float64:
		return v.Float(), true
	}
	return 0, false
}

type testPositiveConstraint struct{}

func (testPositiveConstraint) fits(t reflect.Type) bool { return numericKind(t.Kind()) }

func (testPositiveConstraint) holds(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int() > 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return v.Uint() > 0
	case reflect.Float32, reflect.Float64:
		f := v.Float()
		return f > 0 && !math.IsNaN(f)
	}
	return false
}

func (testPositiveConstraint) requirement(reflect.Type) string { return "greater than zero" }

type testBetweenConstraint struct {
	min, max float64
	text     string
}

func (testBetweenConstraint) fits(t reflect.Type) bool { return numericKind(t.Kind()) }

func (c testBetweenConstraint) holds(v reflect.Value) bool {
	x, ok := numericAsFloat(v)
	return ok && x >= c.min && x <= c.max
}

func (c testBetweenConstraint) requirement(reflect.Type) string { return c.text }

type testOneOfConstraint struct {
	values []string
	text   string
}

func (testOneOfConstraint) fits(t reflect.Type) bool { return t.Kind() == reflect.String }

func (c testOneOfConstraint) holds(v reflect.Value) bool {
	for _, allowed := range c.values {
		if v.String() == allowed {
			return true
		}
	}
	return false
}

func (c testOneOfConstraint) requirement(reflect.Type) string { return c.text }

type testNonEmptyConstraint struct{}

func (testNonEmptyConstraint) fits(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.String, reflect.Map, reflect.Slice, reflect.Array:
		return true
	}
	return false
}

func (testNonEmptyConstraint) holds(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.String, reflect.Map, reflect.Slice, reflect.Array:
		return v.Len() > 0
	}
	return false
}

func (testNonEmptyConstraint) requirement(reflect.Type) string { return "not empty" }

type testAlwaysViolates struct{ text string }

func (testAlwaysViolates) fits(reflect.Type) bool { return true }

func (testAlwaysViolates) holds(reflect.Value) bool { return false }

func (c testAlwaysViolates) requirement(reflect.Type) string { return c.text }

type testTypeNamedConstraint struct{}

func (testTypeNamedConstraint) fits(t reflect.Type) bool { return t.Kind() == reflect.Int }

func (testTypeNamedConstraint) holds(reflect.Value) bool { return false }

func (testTypeNamedConstraint) requirement(t reflect.Type) string {
	return "an int greater than zero, not " + t.String()
}

type wantConstraintFailure struct {
	path     string
	expected string
	value    string
	layer    Layer
	redacted bool
}

func requireConstraintFailure(t *testing.T, r Reader, err error, want wantConstraintFailure) *KeyError {
	t.Helper()
	failures := checkJoinedKeyErrors(t, err, []string{want.path}, ErrConstraintViolated)
	ke := failures[0]
	if ke.Expected != want.expected || ke.Value != want.value || ke.Layer != want.layer ||
		ke.Redacted != want.redacted || ke.Spelled != nil {
		t.Fatalf("KeyError = %+v, want Path=%q Layer=%d Expected=%q Value=%q Redacted=%v Spelled=nil",
			*ke, want.path, want.layer, want.expected, want.value, want.redacted)
	}
	if r != nil {
		layer, layerErr := EffectiveLayer(r, want.path)
		if layerErr != nil {
			t.Fatalf("EffectiveLayer(%q) failed: %v", want.path, layerErr)
		}
		if ke.Layer != layer {
			t.Fatalf("KeyError.Layer = %d, EffectiveLayer(%q) reported %d", ke.Layer, want.path, layer)
		}
	}
	if ke.Err == nil {
		t.Fatal("KeyError.Err is nil")
	}
	if ke.Error() != ke.Err.Error() {
		t.Fatalf("KeyError.Error() = %q, want its Err's text %q", ke.Error(), ke.Err.Error())
	}
	if !errors.Is(ke, ErrConstraintViolated) {
		t.Fatalf("errors.Is(%v, ErrConstraintViolated) = false", ke)
	}
	return ke
}

// TestDecodeConstraintFailureFromEveryLayer checks that a violating leaf is a
// KeyError naming its path, requirement, value and layer from every source.
func TestDecodeConstraintFailureFromEveryLayer(t *testing.T) {
	type options struct {
		Port int
		TTL  time.Duration
	}
	schema := func(defaults *options) Schema {
		return Schema{
			Namespace: "svc",
			Mounts:    []Mount{{Value: defaults}},
			Items: map[string]Item{
				"port": {
					Origins:     OriginPrimary | OriginEnv | OriginFlag,
					FlagName:    "port",
					Constraints: []Constraint{testPositiveConstraint{}},
				},
				"ttl": {
					Origins:     OriginPrimary | OriginEnv,
					Constraints: []Constraint{testPositiveConstraint{}},
				},
			},
		}
	}

	t.Run("primary source", func(t *testing.T) {
		defaults := options{Port: 5, TTL: time.Second}
		l := loadOver(t,
			identifying("host", HostIdentity{Prefix: "MYAPP"}),
			declaring("svc", schema(&defaults)),
			providing("transport",
				fakeSource{scheme: "test", data: []byte("ignored"), format: "yaml"},
				fakeFormat{name: "yaml", content: map[string]any{
					"svc": map[string]any{"port": 0},
				}}))
		if err := l.ReadPrimary(t.Context(), "test:///anywhere"); err != nil {
			t.Fatalf("reading the primary source failed: %v", err)
		}
		r := l.Reader()
		var got options
		err := r.Decode("svc", &got)
		ke := requireConstraintFailure(t, r, err, wantConstraintFailure{
			path: "svc.port", expected: "greater than zero", value: "0", layer: LayerPrimary,
		})
		for _, want := range []string{"svc.port", "0", "greater than zero", "primary config source"} {
			if !strings.Contains(ke.Error(), want) {
				t.Errorf("the failure reads %q, which does not name %q", ke.Error(), want)
			}
		}
	})

	t.Run("environment", func(t *testing.T) {
		t.Setenv("MYAPP_SVC__PORT", "0")
		defaults := options{Port: 5, TTL: time.Second}
		l := loadOver(t,
			identifying("host", HostIdentity{Prefix: "MYAPP"}),
			declaring("svc", schema(&defaults)))
		r := l.Reader()
		var got options
		err := r.Decode("svc", &got)
		requireConstraintFailure(t, r, err, wantConstraintFailure{
			path: "svc.port", expected: "greater than zero", value: "0", layer: LayerEnvironment,
		})
	})

	t.Run("command line", func(t *testing.T) {
		defaults := options{Port: 5, TTL: time.Second}
		l := loadOver(t,
			identifying("host", HostIdentity{Prefix: "MYAPP"}),
			declaring("svc", schema(&defaults)))
		if err := giveFlags(t, l, []string{"svc"}, "--port=0"); err != nil {
			t.Fatalf("binding the command line failed: %v", err)
		}
		r := l.Reader()
		var got options
		err := r.Decode("svc", &got)
		requireConstraintFailure(t, r, err, wantConstraintFailure{
			path: "svc.port", expected: "greater than zero", value: "0", layer: LayerCommandLine,
		})
	})

	t.Run("prototype default", func(t *testing.T) {
		defaults := options{Port: 5, TTL: 0}
		l := loadOver(t,
			identifying("host", HostIdentity{Prefix: "MYAPP"}),
			declaring("svc", schema(&defaults)))
		r := l.Reader()
		var got options
		err := r.Decode("svc", &got)
		requireConstraintFailure(t, r, err, wantConstraintFailure{
			path: "svc.ttl", expected: "greater than zero", value: "0s", layer: LayerDefault,
		})
	})

	t.Run("one of a list of strings", func(t *testing.T) {
		type carrier struct{ Level string }
		defaults := carrier{Level: "info"}
		const requirement = `one of "debug", "info", "warn", "error"`
		l := loadOver(t,
			declaring("svc", Schema{
				Namespace: "svc",
				Mounts:    []Mount{{Value: &defaults}},
				Items: map[string]Item{
					"level": {
						Constraints: []Constraint{testOneOfConstraint{
							values: []string{"debug", "info", "warn", "error"},
							text:   requirement,
						}},
					},
				},
			}),
			providing("transport",
				fakeSource{scheme: "test", data: []byte("ignored"), format: "yaml"},
				fakeFormat{name: "yaml", content: map[string]any{
					"svc": map[string]any{"level": "verbose"},
				}}))
		if err := l.ReadPrimary(t.Context(), "test:///anywhere"); err != nil {
			t.Fatalf("reading the primary source failed: %v", err)
		}
		r := l.Reader()
		var got carrier
		err := r.Decode("svc", &got)
		requireConstraintFailure(t, r, err, wantConstraintFailure{
			path: "svc.level", expected: requirement, value: "verbose", layer: LayerPrimary,
		})
	})
}

// TestDecodeConstraintStripsPointersForFitsAndRequirement checks that a pointer
// leaf is judged and described by the type it points at.
func TestDecodeConstraintStripsPointersForFitsAndRequirement(t *testing.T) {
	type carrier struct{ Count *int }
	var defaults carrier
	l := loadOver(t,
		declaring("svc", Schema{
			Namespace: "svc",
			Mounts:    []Mount{{Value: &defaults}},
			Items: map[string]Item{
				"count": {Constraints: []Constraint{testTypeNamedConstraint{}}},
			},
		}),
		providing("transport",
			fakeSource{scheme: "test", data: []byte("ignored"), format: "yaml"},
			fakeFormat{name: "yaml", content: map[string]any{
				"svc": map[string]any{"count": 0},
			}}))
	if err := l.ReadPrimary(t.Context(), "test:///anywhere"); err != nil {
		t.Fatalf("reading the primary source failed: %v", err)
	}
	r := l.Reader()
	var got carrier
	err := r.Decode("svc", &got)
	ke := requireConstraintFailure(t, r, err, wantConstraintFailure{
		path:     "svc.count",
		expected: "an int greater than zero, not int",
		value:    "0",
		layer:    LayerPrimary,
	})
	if strings.Contains(ke.Expected, "*int") {
		t.Fatalf("KeyError.Expected = %q, and a pointer leaf is judged by the type it points at", ke.Expected)
	}
}

// TestDecodeConstraintJudgesFloat32LeavesAtFloat32Precision checks that Range
// and Positive compare a float32 leaf against bounds converted to float32 while
// the requirement text keeps the declared bound.
func TestDecodeConstraintJudgesFloat32LeavesAtFloat32Precision(t *testing.T) {
	type carrier struct {
		Ratio float32
		Scale float32
	}
	decode := func(t *testing.T, ratio, scale float64) (carrier, error) {
		t.Helper()
		var defaults carrier
		l := loadOver(t,
			declaring("svc", Schema{
				Namespace: "svc",
				Mounts:    []Mount{{Value: &defaults}},
				Items: map[string]Item{
					"ratio": {Constraints: []Constraint{Range(0, 0.1)}},
					"scale": {Constraints: []Constraint{Positive()}},
				},
			}),
			providing("transport",
				fakeSource{scheme: "test", data: []byte("ignored"), format: "yaml"},
				fakeFormat{name: "yaml", content: map[string]any{
					"svc": map[string]any{"ratio": ratio, "scale": scale},
				}}))
		if err := l.ReadPrimary(t.Context(), "test:///anywhere"); err != nil {
			t.Fatalf("reading the primary source failed: %v", err)
		}
		var got carrier
		err := l.Reader().Decode("svc", &got)
		return got, err
	}

	t.Run("the declared bound holds at float32 precision", func(t *testing.T) {
		got, err := decode(t, 0.1, 0.5)
		if err != nil {
			t.Fatalf("Decode rejected a float32 leaf at its declared bound: %v", err)
		}
		if got.Ratio != float32(0.1) || got.Scale != float32(0.5) {
			t.Fatalf("Decode wrote %+v, want Ratio=%v Scale=%v", got, float32(0.1), float32(0.5))
		}
	})

	t.Run("outside the range still fails", func(t *testing.T) {
		_, err := decode(t, 0.2, 0.5)
		failures := checkJoinedKeyErrors(t, err, []string{"svc.ratio"}, ErrConstraintViolated)
		if failures[0].Expected != "between 0 and 0.1" || failures[0].Value != "0.2" {
			t.Fatalf("KeyError = %+v, want Expected=%q Value=%q", *failures[0], "between 0 and 0.1", "0.2")
		}
	})

	t.Run("Positive rejects a negative float32", func(t *testing.T) {
		_, err := decode(t, 0.05, -0.5)
		failures := checkJoinedKeyErrors(t, err, []string{"svc.scale"}, ErrConstraintViolated)
		if failures[0].Expected != "greater than zero" {
			t.Fatalf("KeyError.Expected = %q, want greater than zero", failures[0].Expected)
		}
	})
}

// TestDecodeWritesValidLeavesAroundAFailingOne checks that a constraint
// violation does not stop Decode from writing the valid leaves around it.
func TestDecodeWritesValidLeavesAroundAFailingOne(t *testing.T) {
	type carrier struct {
		Addr    string
		Port    int
		Retries int
	}
	defaults := carrier{Addr: "default:1", Port: 5, Retries: 7}
	l := loadOver(t,
		declaring("svc", Schema{
			Namespace: "svc",
			Mounts:    []Mount{{Value: &defaults}},
			Items: map[string]Item{
				"port": {Constraints: []Constraint{testPositiveConstraint{}}},
			},
		}),
		providing("transport",
			fakeSource{scheme: "test", data: []byte("ignored"), format: "yaml"},
			fakeFormat{name: "yaml", content: map[string]any{
				"svc": map[string]any{"addr": "given:1", "port": 0, "retries": 3},
			}}))
	if err := l.ReadPrimary(t.Context(), "test:///anywhere"); err != nil {
		t.Fatalf("reading the primary source failed: %v", err)
	}
	r := l.Reader()
	var got carrier
	err := r.Decode("svc", &got)
	requireConstraintFailure(t, r, err, wantConstraintFailure{
		path: "svc.port", expected: "greater than zero", value: "0", layer: LayerPrimary,
	})
	if got.Addr != "given:1" || got.Retries != 3 {
		t.Fatalf("the decoded target is %+v, want the valid leaves around the failing one written", got)
	}
}

// TestDecodeReportsOnlyTheFirstFailingConstraintOfALeaf checks that a leaf
// reports only the first constraint it fails in declaration order.
func TestDecodeReportsOnlyTheFirstFailingConstraintOfALeaf(t *testing.T) {
	type carrier struct{ Count int }
	constraints := []Constraint{
		testPositiveConstraint{},
		testBetweenConstraint{min: 1, max: 10, text: "between 1 and 10"},
	}
	decode := func(t *testing.T, value int) error {
		t.Helper()
		var defaults carrier
		l := loadOver(t,
			declaring("svc", Schema{
				Namespace: "svc",
				Mounts:    []Mount{{Value: &defaults}},
				Items: map[string]Item{
					"count": {Constraints: constraints},
				},
			}),
			providing("transport",
				fakeSource{scheme: "test", data: []byte("ignored"), format: "yaml"},
				fakeFormat{name: "yaml", content: map[string]any{
					"svc": map[string]any{"count": value},
				}}))
		if err := l.ReadPrimary(t.Context(), "test:///anywhere"); err != nil {
			t.Fatalf("reading the primary source failed: %v", err)
		}
		var got carrier
		return l.Reader().Decode("svc", &got)
	}

	t.Run("the first constraint fails", func(t *testing.T) {
		err := decode(t, 0)
		failures := checkJoinedKeyErrors(t, err, []string{"svc.count"}, ErrConstraintViolated)
		if failures[0].Expected != "greater than zero" {
			t.Fatalf("KeyError.Expected = %q, want the first failing constraint's requirement", failures[0].Expected)
		}
		if strings.Contains(err.Error(), "between 1 and 10") {
			t.Fatalf("the failure reads %q, and it also reports a later constraint", err)
		}
	})

	t.Run("the first constraint holds and the second fails", func(t *testing.T) {
		err := decode(t, 11)
		failures := checkJoinedKeyErrors(t, err, []string{"svc.count"}, ErrConstraintViolated)
		if failures[0].Expected != "between 1 and 10" {
			t.Fatalf("KeyError.Expected = %q, want the second constraint's requirement", failures[0].Expected)
		}
	})
}

// TestDecodeConstraintFailureOnSensitiveItemRedactsTheValue checks that a
// sensitive item's violating value stays out of its failure.
func TestDecodeConstraintFailureOnSensitiveItemRedactsTheValue(t *testing.T) {
	const distinctive = "-987654321"
	t.Setenv("MYAPP_VAULT__PIN", distinctive)
	type carrier struct{ Pin int }
	defaults := carrier{Pin: 5}
	l := loadOver(t,
		identifying("host", HostIdentity{Prefix: "MYAPP"}),
		declaring("vault", Schema{
			Namespace: "vault",
			Mounts:    []Mount{{Value: &defaults}},
			Items: map[string]Item{
				"pin": {
					Origins:     OriginEnv,
					Sensitive:   true,
					Description: "the unlock PIN",
					Constraints: []Constraint{testPositiveConstraint{}},
				},
			},
		}))
	r := l.Reader()
	var got carrier
	err := r.Decode("vault", &got)
	ke := requireConstraintFailure(t, r, err, wantConstraintFailure{
		path: "vault.pin", expected: "greater than zero", layer: LayerEnvironment, redacted: true,
	})
	if strings.Contains(ke.Error(), "987654321") {
		t.Fatalf("the failure reads %q, which repeats the sensitive value", ke.Error())
	}
	if !strings.Contains(ke.Error(), "sensitive") {
		t.Fatalf("the failure reads %q, which does not say the value was left out as sensitive", ke.Error())
	}
}

// TestDecodeDoesNotCheckAnUnsetNilPointerMissingRequiredOrUnconvertedLeaf
// checks the three leaves whose constraints Decode leaves unchecked.
func TestDecodeDoesNotCheckAnUnsetNilPointerMissingRequiredOrUnconvertedLeaf(t *testing.T) {
	t.Run("a nil pointer nobody gave", func(t *testing.T) {
		type carrier struct{ Count *int }
		var defaults carrier
		l := loadOver(t,
			declaring("svc", Schema{
				Namespace: "svc",
				Mounts:    []Mount{{Value: &defaults}},
				Items: map[string]Item{
					"count": {Constraints: []Constraint{testPositiveConstraint{}}},
				},
			}))
		var got carrier
		if err := l.Reader().Decode("svc", &got); err != nil {
			t.Fatalf("decoding an unset nil pointer returned %v, want nil: a nil pointer means unset", err)
		}
		if got.Count != nil {
			t.Fatalf("the decoded target is %+v, want the pointer left unset", got)
		}
	})

	t.Run("a missing required leaf", func(t *testing.T) {
		type carrier struct{ Token string }
		var defaults carrier
		l := loadOver(t,
			declaring("svc", Schema{
				Namespace: "svc",
				Mounts:    []Mount{{Value: &defaults}},
				Items: map[string]Item{
					"token": {
						Required:    true,
						Constraints: []Constraint{testAlwaysViolates{text: "never holds"}},
					},
				},
			}))
		var got carrier
		err := l.Reader().Decode("svc", &got)
		checkJoinedKeyErrors(t, err, []string{"svc.token"}, ErrMissingRequired)
		if errors.Is(err, ErrConstraintViolated) {
			t.Fatalf("Decode returned %v, want only ErrMissingRequired; a leaf that got no value "+
				"has its constraints unchecked", err)
		}
	})

	t.Run("a leaf that failed conversion", func(t *testing.T) {
		type carrier struct{ Port int }
		var defaults carrier
		l := loadOver(t,
			declaring("svc", Schema{
				Namespace: "svc",
				Mounts:    []Mount{{Value: &defaults}},
				Items: map[string]Item{
					"port": {Constraints: []Constraint{testAlwaysViolates{text: "never holds"}}},
				},
			}),
			providing("transport",
				fakeSource{scheme: "test", data: []byte("ignored"), format: "yaml"},
				fakeFormat{name: "yaml", content: map[string]any{
					"svc": map[string]any{"port": "not-an-int"},
				}}))
		if err := l.ReadPrimary(t.Context(), "test:///anywhere"); err != nil {
			t.Fatalf("reading the primary source failed: %v", err)
		}
		var got carrier
		err := l.Reader().Decode("svc", &got)
		checkJoinedKeyErrors(t, err, []string{"svc.port"}, ErrTypeMismatch)
		if errors.Is(err, ErrConstraintViolated) {
			t.Fatalf("Decode returned %v, want only ErrTypeMismatch; a leaf that did not "+
				"convert has its constraints unchecked", err)
		}
	})
}

// TestDecodeChecksConstraintsOnContainerLeaves checks that a constraint on a
// map or list leaf is judged after the container is written into the field.
func TestDecodeChecksConstraintsOnContainerLeaves(t *testing.T) {
	t.Run("a map from the environment", func(t *testing.T) {
		t.Setenv("MYAPP_SVC__LABELS", "{}")
		type carrier struct{ Labels map[string]string }
		var defaults carrier
		l := loadOver(t,
			identifying("host", HostIdentity{Prefix: "MYAPP"}),
			declaring("svc", Schema{
				Namespace: "svc",
				Mounts:    []Mount{{Value: &defaults}},
				Items: map[string]Item{
					"labels": {
						Origins:     OriginPrimary | OriginEnv,
						Constraints: []Constraint{testNonEmptyConstraint{}},
					},
				},
			}))
		r := l.Reader()
		var got carrier
		err := r.Decode("svc", &got)
		ke := requireConstraintFailure(t, r, err, wantConstraintFailure{
			path: "svc.labels", expected: "not empty", value: `'map[]'`, layer: LayerEnvironment,
		})
		if ke.Redacted {
			t.Fatalf("KeyError.Redacted = true on an item that is not sensitive")
		}
	})

	t.Run("an empty list of structs from the primary source", func(t *testing.T) {
		type tier struct{ Name string }
		type carrier struct{ Tiers []tier }
		var defaults carrier
		l := loadOver(t,
			declaring("svc", Schema{
				Namespace: "svc",
				Mounts:    []Mount{{Value: &defaults}},
				Items: map[string]Item{
					"tiers": {Constraints: []Constraint{testNonEmptyConstraint{}}},
				},
			}),
			providing("transport",
				fakeSource{scheme: "test", data: []byte("ignored"), format: "yaml"},
				fakeFormat{name: "yaml", content: map[string]any{
					"svc": map[string]any{"tiers": []any{}},
				}}))
		if err := l.ReadPrimary(t.Context(), "test:///anywhere"); err != nil {
			t.Fatalf("reading the primary source failed: %v", err)
		}
		r := l.Reader()
		var got carrier
		err := r.Decode("svc", &got)
		requireConstraintFailure(t, r, err, wantConstraintFailure{
			path: "svc.tiers", expected: "not empty", value: `'[]'`, layer: LayerPrimary,
		})
	})
}

// TestDecodeSingleFailureStillReturnsAJoinedError checks that one failure
// still comes back as the errors.Join result with the same text.
func TestDecodeSingleFailureStillReturnsAJoinedError(t *testing.T) {
	type carrier struct{ Port int }
	var defaults carrier
	l := loadOver(t,
		declaring("svc", Schema{
			Namespace: "svc",
			Mounts:    []Mount{{Value: &defaults}},
			Items: map[string]Item{
				"port": {Constraints: []Constraint{testPositiveConstraint{}}},
			},
		}))
	var got carrier
	err := l.Reader().Decode("svc", &got)
	var ke *KeyError
	if !errors.As(err, &ke) {
		t.Fatalf("Decode returned %v (%T), want a *KeyError", err, err)
	}
	if err.Error() != ke.Error() {
		t.Fatalf("Decode text = %q, want the single failure's text %q", err.Error(), ke.Error())
	}
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		t.Fatalf("Decode returned %v (%T), want the errors.Join result even for one failure", err, err)
	}
	if members := joined.Unwrap(); len(members) != 1 || !errors.Is(members[0], ke) {
		t.Fatalf("Decode's joined members = %v, want the single *KeyError %v", joined.Unwrap(), ke)
	}
}

// TestDecodeConstraintOfAModuleOutsideRunLevelIsNotJudged checks that a
// violating value of a module outside run level decodes without the check.
func TestDecodeConstraintOfAModuleOutsideRunLevelIsNotJudged(t *testing.T) {
	type options struct{ Port int }
	reg := core.New()
	reg.Register(Module())
	reg.Register(identifying("host", HostIdentity{Prefix: "MYAPP"}))
	reg.Register(declaring("svc", Schema{
		Namespace: "svc",
		Mounts:    []Mount{{Value: &options{Port: 0}}},
		Items: map[string]Item{
			"port": {Constraints: []Constraint{testPositiveConstraint{}}},
		},
	}))
	reg.Supply(&treeProduct{name: "svc"}, "svc")

	reached := false
	a, _, _ := treeApp(reg, "version")
	a.Root().Sub("version").Do(core.StagePrepare, func(_ context.Context, reg *core.Registry) error {
		reached = true
		var got options
		if err := readerFrom(t, reg).Decode("svc", &got); err != nil {
			t.Errorf("decoding a module outside run level returned %v, and its constraints are not judged", err)
		}
		return nil
	})
	if err := a.Execute(t.Context()); err != nil {
		t.Fatalf("the run failed: %v", err)
	}
	if !reached {
		t.Fatal("the drive reached its depth without running the command's action")
	}
}
