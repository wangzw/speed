package config

import (
	"errors"
	"strings"
	"testing"
)

// TestInvocationDecodeJoinsConstraintViolationsFromEveryLayer checks that
// Invocation.Decode reports a violating flag, environment value and default together.
func TestInvocationDecodeJoinsConstraintViolationsFromEveryLayer(t *testing.T) {
	type params struct {
		Flag int
		Env  int
		Def  int
	}
	prototype := params{Flag: 1, Env: 1, Def: -3}
	spec := ClientSpec{
		Params: &prototype,
		Items: map[string]Item{
			"flag": {Origins: OriginFlag, FlagName: "flag", Constraints: []Constraint{testPositiveConstraint{}}},
			"env": {
				Origins: OriginEnv, EnvName: "MYAPP_TASK_ENV",
				Constraints: []Constraint{testPositiveConstraint{}},
			},
			"def": {Origins: OriginFlag, FlagName: "def", Constraints: []Constraint{testPositiveConstraint{}}},
		},
	}
	var got params
	ran, err := executeClientFailure(t,
		map[string]string{"MYAPP_TASK_ENV": "-2"},
		[]string{"task", "submit", "--flag=-1"},
		true, spec, &got)
	if !ran {
		t.Fatal("the action did not run, so the failures came before Decode")
	}
	if !errors.Is(err, ErrConstraintViolated) {
		t.Fatalf("Decode returned %v, want ErrConstraintViolated", err)
	}
	failures := checkJoinedKeyErrors(t, err, []string{"flag", "env", "def"}, nil)
	want := []struct {
		layer Layer
		value string
	}{
		{LayerCommandLine, "-1"},
		{LayerEnvironment, "-2"},
		{LayerDefault, "-3"},
	}
	for i, failure := range failures {
		if failure.Expected != "greater than zero" || failure.Value != want[i].value ||
			failure.Layer != want[i].layer || failure.Redacted || failure.Spelled != nil {
			t.Fatalf("failure %d = %+v, want Expected=greater than zero, Layer=%d, Value=%q, not redacted",
				i, *failure, want[i].layer, want[i].value)
		}
	}
}

// TestInvocationDecodeChecksContainerConstraintsFromDefaultAndEnvironment
// checks that a client command's container leaf is checked whether its value
// comes from the Params default or from the environment's JSON.
func TestInvocationDecodeChecksContainerConstraintsFromDefaultAndEnvironment(t *testing.T) {
	type params struct {
		Labels map[string]string
		Tags   map[string]string
	}
	prototype := params{
		Labels: map[string]string{},
		Tags:   map[string]string{"team": "core"},
	}
	spec := ClientSpec{
		Params: &prototype,
		Items: map[string]Item{
			"labels": {
				Origins: OriginEnv, EnvName: "MYAPP_TASK_LABELS",
				Constraints: []Constraint{testNonEmptyConstraint{}},
			},
			"tags": {
				Origins: OriginEnv, EnvName: "MYAPP_TASK_TAGS",
				Constraints: []Constraint{testNonEmptyConstraint{}},
			},
		},
	}
	var got params
	ran, err := executeClientFailure(t,
		map[string]string{"MYAPP_TASK_TAGS": "{}"},
		[]string{"task", "submit"}, true, spec, &got)
	if !ran {
		t.Fatal("the action did not run, so the failures came before Decode")
	}
	if !errors.Is(err, ErrConstraintViolated) {
		t.Fatalf("Decode returned %v, want ErrConstraintViolated", err)
	}
	failures := checkJoinedKeyErrors(t, err, []string{"labels", "tags"}, ErrConstraintViolated)
	want := []struct {
		layer Layer
		value string
	}{
		{LayerDefault, "'map[]'"},
		{LayerEnvironment, "'map[]'"},
	}
	for i, failure := range failures {
		if failure.Expected != "not empty" || failure.Value != want[i].value ||
			failure.Layer != want[i].layer || failure.Redacted || failure.Spelled != nil {
			t.Fatalf("failure %d = %+v, want Expected=not empty, Layer=%d, Value=%q, not redacted",
				i, *failure, want[i].layer, want[i].value)
		}
	}
}

// TestInvocationDecodeConstraintFailureOnSensitiveFlagRedactsTheValue checks
// that a sensitive flag's violating value stays out of its failure.
func TestInvocationDecodeConstraintFailureOnSensitiveFlagRedactsTheValue(t *testing.T) {
	const distinctive = "-987654321"
	type params struct{ Count int }
	prototype := params{Count: 5}
	spec := ClientSpec{
		Params: &prototype,
		Items: map[string]Item{
			"count": {
				Origins: OriginFlag, FlagName: "count",
				Sensitive: true, Description: "a secret count",
				Constraints: []Constraint{testPositiveConstraint{}},
			},
		},
	}
	var got params
	ran, err := executeClientFailure(t,
		nil, []string{"task", "submit", "--count=" + distinctive}, true, spec, &got)
	if !ran {
		t.Fatal("the action did not run, so the failure came before Decode")
	}
	failures := checkJoinedKeyErrors(t, err, []string{"count"}, ErrConstraintViolated)
	ke := failures[0]
	if ke.Expected != "greater than zero" || ke.Layer != LayerCommandLine || !ke.Redacted || ke.Value != "" {
		t.Fatalf("KeyError = %+v, want Expected=greater than zero, layer command line, redacted and empty value", *ke)
	}
	if strings.Contains(err.Error(), "987654321") {
		t.Fatalf("the failure reads %q, which repeats the sensitive value", err)
	}
}

// TestInvocationDecodeStillPanicsOnAnIllegalTarget checks that Decode panics
// on a target it cannot write into.
func TestInvocationDecodeStillPanicsOnAnIllegalTarget(t *testing.T) {
	in := &invocation{plan: &clientPlan{byPath: map[string]*manifestItem{}}}
	for name, target := range map[string]any{
		"a value":               struct{}{},
		"a nil pointer":         (*int)(nil),
		"a pointer to a scalar": new(int),
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatalf("decoding into %s returned, and there is nowhere to write", name)
				}
			}()
			_ = in.Decode(target)
		})
	}
}
