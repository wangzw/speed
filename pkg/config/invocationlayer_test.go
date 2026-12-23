package config

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
)

type clientQueryResult struct {
	layers    map[string]Layer
	layerErrs map[string]error
	decodeErr error
	execErr   error
	ran       bool
}

func runClientQuery(t *testing.T, root bool, args []string, env map[string]string, spec ClientSpec, paths []string, decoded any) clientQueryResult {
	t.Helper()
	for name, value := range env {
		t.Setenv(name, value)
	}
	reg := treeRegistry(t, &treeRun{}, nil)
	var result clientQueryResult
	action := func(_ context.Context, in Invocation) error {
		result.ran = true
		if decoded != nil {
			result.decodeErr = in.Decode(decoded)
		}
		result.layers = make(map[string]Layer, len(paths))
		result.layerErrs = make(map[string]error, len(paths))
		for _, path := range paths {
			result.layers[path], result.layerErrs[path] = InvocationLayer(in, path)
		}
		return nil
	}
	if root {
		a, _, _ := treeApp(reg, args...)
		a.Root().Client(spec, action)
		result.execErr = executesWithoutPanicking(t, a)
	} else {
		full := append([]string{"task", "submit"}, args...)
		a, _, _ := treeApp(reg, full...)
		a.Root().Sub("task").Sub("submit").Client(spec, action)
		result.execErr = executesWithoutPanicking(t, a)
	}
	if !result.ran {
		t.Fatal("the client command's action did not run")
	}
	return result
}

func parsePathName(root bool) string {
	if root {
		return "root"
	}
	return "nested"
}

// TestInvocationLayerReportsFlagAndEnvironmentLayersOnBothParsePaths checks the command-line and environment layers and that each answer agrees with the value Decode writes on a nested and a root client command.
func TestInvocationLayerReportsFlagAndEnvironmentLayersOnBothParsePaths(t *testing.T) {
	const envName = "MYAPP_INVOCATIONLAYER_SERVER"
	cases := []struct {
		name      string
		args      []string
		env       map[string]string
		wantLayer Layer
		wantValue string
	}{
		{name: "flag given", args: []string{"--server=from-flag"}, wantLayer: LayerCommandLine, wantValue: "from-flag"},
		{name: "flag given empty", args: []string{"--server="}, wantLayer: LayerCommandLine, wantValue: ""},
		{name: "environment given", env: map[string]string{envName: "from-env"}, wantLayer: LayerEnvironment, wantValue: "from-env"},
		{name: "environment given empty", env: map[string]string{envName: ""}, wantLayer: LayerEnvironment, wantValue: ""},
		{
			name: "flag and environment given",
			args: []string{"--server=from-flag"}, env: map[string]string{envName: "from-env"},
			wantLayer: LayerCommandLine, wantValue: "from-flag",
		},
		{name: "neither given", wantLayer: LayerDefault, wantValue: "field-server"},
	}
	for _, root := range []bool{false, true} {
		for _, c := range cases {
			t.Run(parsePathName(root)+"/"+c.name, func(t *testing.T) {
				prototype := struct{ Server string }{Server: "field-server"}
				var got struct{ Server string }
				result := runClientQuery(t, root, c.args, c.env, ClientSpec{
					Params: &prototype,
					Items: map[string]Item{
						"server": {Origins: OriginFlag | OriginEnv, FlagName: "server", EnvName: envName},
					},
				}, []string{"server"}, &got)
				if result.execErr != nil {
					t.Fatalf("the client run failed: %v", result.execErr)
				}
				if result.decodeErr != nil {
					t.Fatalf("Decode failed: %v", result.decodeErr)
				}
				if err := result.layerErrs["server"]; err != nil {
					t.Fatalf("InvocationLayer returned %v", err)
				}
				if layer := result.layers["server"]; layer != c.wantLayer {
					t.Errorf("server reports layer %v, want %v", layer, c.wantLayer)
				}
				if got.Server != c.wantValue {
					t.Errorf("Decode reads server %q, want %q", got.Server, c.wantValue)
				}
			})
		}
	}
}

// TestInvocationLayerReportsPositionalLayers checks required, optional and variadic positional arguments, including absent optional and variadic leaves.
func TestInvocationLayerReportsPositionalLayers(t *testing.T) {
	type params struct {
		Text     string
		Optional string
		Tags     []string
	}
	type want struct {
		layer Layer
		value string
	}
	cases := []struct {
		name string
		args []string
		want map[string]want
	}{
		{
			name: "only the required positional",
			args: []string{"hello"},
			want: map[string]want{
				"text":     {layer: LayerCommandLine, value: "hello"},
				"optional": {layer: LayerDefault, value: "field-optional"},
				"tags":     {layer: LayerDefault},
			},
		},
		{
			name: "optional and variadic given",
			args: []string{"hello", "world", "a", "b"},
			want: map[string]want{
				"text":     {layer: LayerCommandLine, value: "hello"},
				"optional": {layer: LayerCommandLine, value: "world"},
				"tags":     {layer: LayerCommandLine},
			},
		},
	}
	wantTags := map[string][]string{
		"only the required positional": {"field-tag"},
		"optional and variadic given":  {"a", "b"},
	}
	for _, root := range []bool{false, true} {
		for _, c := range cases {
			t.Run(parsePathName(root)+"/"+c.name, func(t *testing.T) {
				prototype := params{Optional: "field-optional", Tags: []string{"field-tag"}}
				var got params
				result := runClientQuery(t, root, c.args, nil, ClientSpec{
					Params: &prototype,
					Args: []Arg{
						{Path: "text", Name: "TEXT", Required: true},
						{Path: "optional", Name: "OPTIONAL"},
						{Path: "tags", Name: "TAG", Variadic: true},
					},
				}, []string{"text", "optional", "tags"}, &got)
				if result.execErr != nil {
					t.Fatalf("the client run failed: %v", result.execErr)
				}
				if result.decodeErr != nil {
					t.Fatalf("Decode failed: %v", result.decodeErr)
				}
				for path, expected := range c.want {
					if err := result.layerErrs[path]; err != nil {
						t.Fatalf("InvocationLayer(%q) returned %v", path, err)
					}
					if layer := result.layers[path]; layer != expected.layer {
						t.Errorf("%s reports layer %v, want %v", path, layer, expected.layer)
					}
				}
				if got.Text != c.want["text"].value {
					t.Errorf("Decode reads text %q, want %q", got.Text, c.want["text"].value)
				}
				if got.Optional != c.want["optional"].value {
					t.Errorf("Decode reads optional %q, want %q", got.Optional, c.want["optional"].value)
				}
				if !slices.Equal(got.Tags, wantTags[c.name]) {
					t.Errorf("Decode reads tags %v, want %v", got.Tags, wantTags[c.name])
				}
			})
		}
	}
}

// TestInvocationLayerReportsASensitiveLeafLayer checks that a sensitive leaf answers its layer without the value entering the answer.
func TestInvocationLayerReportsASensitiveLeafLayer(t *testing.T) {
	const secret = "top-secret-pin"
	const envName = "MYAPP_INVOCATIONLAYER_PIN"
	cases := []struct {
		name      string
		args      []string
		env       map[string]string
		wantLayer Layer
		wantPin   string
	}{
		{name: "flag gives it", args: []string{"--pin=" + secret}, wantLayer: LayerCommandLine, wantPin: secret},
		{name: "environment gives it", env: map[string]string{envName: secret}, wantLayer: LayerEnvironment, wantPin: secret},
		{name: "neither gives it", wantLayer: LayerDefault, wantPin: "field-pin"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			prototype := struct{ Pin string }{Pin: "field-pin"}
			var got struct{ Pin string }
			result := runClientQuery(t, false, c.args, c.env, ClientSpec{
				Params: &prototype,
				Items: map[string]Item{
					"pin": {
						Origins: OriginFlag | OriginEnv, FlagName: "pin", EnvName: envName,
						Sensitive: true, Description: "the unlock PIN",
					},
				},
			}, []string{"pin"}, &got)
			if result.execErr != nil {
				t.Fatalf("the client run failed: %v", result.execErr)
			}
			if result.decodeErr != nil {
				t.Fatalf("Decode failed: %v", result.decodeErr)
			}
			if err := result.layerErrs["pin"]; err != nil {
				t.Fatalf("InvocationLayer returned %v", err)
			}
			if layer := result.layers["pin"]; layer != c.wantLayer {
				t.Errorf("pin reports layer %v, want %v", layer, c.wantLayer)
			}
			if got.Pin != c.wantPin {
				t.Errorf("Decode reads pin %q, want %q", got.Pin, c.wantPin)
			}
		})
	}
}

// TestInvocationLayerRejectsAnUndeclaredOrNonLeafPath checks that an undeclared path, an intermediate struct path and the empty path return layer 0 and an error naming the path and command.
func TestInvocationLayerRejectsAnUndeclaredOrNonLeafPath(t *testing.T) {
	type inner struct{ Value string }
	type params struct {
		Project string
		Nested  inner
	}
	const commandPath = "app task submit"
	prototype := params{}
	result := runClientQuery(t, false, []string{"--project=p"}, nil, ClientSpec{
		Params: &prototype,
		Items: map[string]Item{
			"project":      {Origins: OriginFlag, FlagName: "project"},
			"nested.value": {Origins: OriginFlag, FlagName: "nested-value"},
		},
	}, []string{"missing", "nested", ""}, nil)
	if result.execErr != nil {
		t.Fatalf("the client run failed: %v", result.execErr)
	}
	for _, path := range []string{"missing", "nested", ""} {
		t.Run(fmt.Sprintf("%q", path), func(t *testing.T) {
			if layer := result.layers[path]; layer != 0 {
				t.Errorf("%q reports layer %v, want 0", path, layer)
			}
			err := result.layerErrs[path]
			if err == nil {
				t.Fatalf("%q returned no error", path)
			}
			message := err.Error()
			if !strings.HasPrefix(message, "config: InvocationLayer") {
				t.Errorf("the error reads %q, want the InvocationLayer prefix", message)
			}
			if !strings.Contains(message, commandPath) {
				t.Errorf("the error reads %q, want the client command path %q", message, commandPath)
			}
			if !strings.Contains(message, fmt.Sprintf("%q", path)) {
				t.Errorf("the error reads %q, want the path %q", message, path)
			}
		})
	}
}

type foreignInvocation struct{}

func (foreignInvocation) Decode(any) error { return nil }

// TestInvocationLayerRejectsANilOrForeignInvocation checks that a nil Invocation and a foreign implementation return layer 0 and an error without panicking.
func TestInvocationLayerRejectsANilOrForeignInvocation(t *testing.T) {
	cases := []struct {
		name     string
		in       Invocation
		wantType string
	}{
		{name: "nil", in: nil, wantType: "<nil>"},
		{name: "foreign implementation", in: foreignInvocation{}, wantType: "foreignInvocation"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var layer Layer
			var err error
			func() {
				defer func() {
					if raised := recover(); raised != nil {
						t.Fatalf("InvocationLayer panicked: %v", raised)
					}
				}()
				layer, err = InvocationLayer(c.in, "project")
			}()
			if layer != 0 {
				t.Errorf("the rejected invocation reports layer %v, want 0", layer)
			}
			if err == nil {
				t.Fatal("the rejected invocation returned no error")
			}
			message := err.Error()
			if !strings.HasPrefix(message, "config: InvocationLayer") {
				t.Errorf("the error reads %q, want the InvocationLayer prefix", message)
			}
			if !strings.Contains(message, c.wantType) {
				t.Errorf("the error reads %q, want the type %q", message, c.wantType)
			}
			if !strings.Contains(message, "Pass the Invocation the action received") {
				t.Errorf("the error reads %q, want it to say to pass the Invocation the action received", message)
			}
		})
	}
}

// TestInvocationLayerAnswersAfterTheActionAndFromManyGoroutines checks that the query is a pure read usable after the action returns and concurrently.
func TestInvocationLayerAnswersAfterTheActionAndFromManyGoroutines(t *testing.T) {
	const envName = "MYAPP_INVOCATIONLAYER_AFTER"
	t.Setenv(envName, "from-env")
	reg := treeRegistry(t, &treeRun{}, nil)
	prototype := struct{ Server string }{Server: "field-server"}
	var captured Invocation
	a, _, _ := treeApp(reg, "task", "submit")
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Params: &prototype,
		Items: map[string]Item{
			"server": {Origins: OriginFlag | OriginEnv, FlagName: "server", EnvName: envName},
		},
	}, func(_ context.Context, in Invocation) error {
		captured = in
		return nil
	})
	if err := executesWithoutPanicking(t, a); err != nil {
		t.Fatalf("the client run failed: %v", err)
	}
	if captured == nil {
		t.Fatal("the action received no Invocation")
	}
	if layer, err := InvocationLayer(captured, "server"); err != nil || layer != LayerEnvironment {
		t.Fatalf("after the action returns InvocationLayer reported (%v, %v), want (LayerEnvironment, nil)", layer, err)
	}
	var decoded struct{ Server string }
	if err := captured.Decode(&decoded); err != nil {
		t.Fatalf("Decode after the action returned %v", err)
	}
	if decoded.Server != "from-env" {
		t.Errorf("Decode after the action read %q, want the environment value", decoded.Server)
	}

	failures := make(chan error, 8)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				layer, err := InvocationLayer(captured, "server")
				if err != nil {
					failures <- fmt.Errorf("InvocationLayer failed: %w", err)
					return
				}
				if layer != LayerEnvironment {
					failures <- fmt.Errorf("InvocationLayer reported layer %v, want LayerEnvironment", layer)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
}
