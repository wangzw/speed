package config

import (
	"reflect"
	"testing"
)

// TestZeroOriginsMeansPrimaryAndEnv checks that zero origins means primary and env.
func TestZeroOriginsMeansPrimaryAndEnv(t *testing.T) {
	if got, want := (Item{}).Origins.resolved(), OriginPrimary|OriginEnv; got != want {
		t.Fatalf("the zero Origins resolves to %b, want %b", got, want)
	}
	if (Item{}).Origins.resolved().has(OriginFlag) {
		t.Fatal("the zero Origins reaches the command line, and a flag needs a name nobody gave")
	}

	type carrier struct {
		Addr string
	}
	byPath := expandOne(t, Schema{Mounts: mount(&carrier{})}, "MYAPP")
	item := byPath["addr"]
	if !item.origins.has(OriginPrimary) || !item.origins.has(OriginEnv) {
		t.Fatalf("an item declared without Items carries origins %b, want the primary source and the environment", item.origins)
	}
	if item.envName != "MYAPP_ADDR" {
		t.Fatalf("an item declared without Items reads %q, want MYAPP_ADDR", item.envName)
	}
}

// TestExplicitOriginsReplaceTheDefault checks that explicit origins replace the default.
func TestExplicitOriginsReplaceTheDefault(t *testing.T) {
	type carrier struct {
		Addr string
	}
	byPath := expandOne(t, Schema{
		Mounts: mount(&carrier{}),
		Items:  map[string]Item{"addr": {Origins: OriginFlag, FlagName: "addr"}},
	}, "MYAPP")
	if got := byPath["addr"].envName; got != "" {
		t.Fatalf("an item declaring the command line alone reads %q, want no environment variable", got)
	}
}

// TestItemCarriesConstraintsToTheManifest checks that Item.Constraints reaches the expanded item.
func TestItemCarriesConstraintsToTheManifest(t *testing.T) {
	type carrier struct {
		Count int
	}
	byPath := expandOne(t, Schema{
		Mounts: mount(&carrier{}),
		Items:  map[string]Item{"count": {Constraints: []Constraint{Range(1, 10), Positive()}}},
	}, "")
	item := byPath["count"]
	if item == nil {
		t.Fatalf("expansion produced paths %v, want count", pathsOf(byPath))
	}
	if got := len(item.item.Constraints); got != 2 {
		t.Fatalf("the expanded item carries %d constraints, want 2", got)
	}
	if got, want := item.item.Constraints[0].requirement(reflect.TypeFor[int]()), "between 1 and 10"; got != want {
		t.Fatalf("the first constraint requires %q, want %q", got, want)
	}
}
