package config

import (
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core"
)

type redisOptions struct {
	Addr     string
	PoolSize int
}

type cacheOptions struct {
	Addr   string
	TTL    time.Duration
	Labels map[string]string
	Nodes  []redisOptions
}

func cacheLoader(t *testing.T, items map[string]Item) *loader {
	t.Helper()
	defaults := cacheOptions{
		Addr:   "localhost:6379",
		TTL:    5 * time.Minute,
		Labels: map[string]string{"tier": "hot"},
	}
	return loadOver(t, declaring("cache", Schema{
		Namespace: "cache",
		Mounts:    []Mount{{Value: &defaults}},
		Items:     items,
	}))
}

func decodeCacheOptions(t *testing.T, l *loader) cacheOptions {
	t.Helper()
	var opts cacheOptions
	if err := l.Reader().Decode("cache", &opts); err != nil {
		t.Fatalf("decoding the cache mount failed: %v", err)
	}
	return opts
}

// TestPrimaryOverridesLeafWiseNotSubtree checks that primary overrides leaf wise not subtree.
func TestPrimaryOverridesLeafWiseNotSubtree(t *testing.T) {
	l := cacheLoader(t, nil)
	if err := givePrimary(t, l, map[string]any{
		"cache": map[string]any{"addr": "redis:6379"},
	}); err != nil {
		t.Fatalf("applying the primary source failed: %v", err)
	}
	opts := decodeCacheOptions(t, l)
	if opts.Addr != "redis:6379" {
		t.Fatalf("cache.addr decoded to %q, want the value the primary source gave", opts.Addr)
	}
	if opts.TTL != 5*time.Minute {
		t.Fatalf("cache.ttl decoded to %v, want the declared default: a sibling key nobody gave "+
			"must not be knocked back", opts.TTL)
	}
	if want := map[string]string{"tier": "hot"}; !reflect.DeepEqual(opts.Labels, want) {
		t.Fatalf("cache.labels decoded to %#v, want the declared default %#v", opts.Labels, want)
	}
}

// TestContainerReplacedWholesale checks that container replaced wholesale.
func TestContainerReplacedWholesale(t *testing.T) {
	l := cacheLoader(t, nil)
	if err := givePrimary(t, l, map[string]any{
		"cache": map[string]any{
			"labels": map[string]any{"zone": "b"},
			"nodes":  []any{map[string]any{"addr": "n1:1", "pool-size": float64(3)}},
		},
	}); err != nil {
		t.Fatalf("applying the primary source failed: %v", err)
	}
	opts := decodeCacheOptions(t, l)
	want := map[string]string{"zone": "b"}
	if !reflect.DeepEqual(opts.Labels, want) {
		t.Fatalf("cache.labels decoded to %#v, want %#v: the default entry is replaced, not "+
			"merged under the new one", opts.Labels, want)
	}
	wantNodes := []redisOptions{{Addr: "n1:1", PoolSize: 3}}
	if !reflect.DeepEqual(opts.Nodes, wantNodes) {
		t.Fatalf("cache.nodes decoded to %#v, want %#v", opts.Nodes, wantNodes)
	}
}

// TestKeysInsideContainerLeafNotValidated checks that keys inside container leaf not validated.
func TestKeysInsideContainerLeafNotValidated(t *testing.T) {
	l := cacheLoader(t, nil)
	err := givePrimary(t, l, map[string]any{
		"cache": map[string]any{
			"labels": map[string]any{"anything-at-all": "x", "cache.addr": "y"},
		},
	})
	if err != nil {
		t.Fatalf("keys inside a map were checked against the manifest: %v", err)
	}
}

// TestStructContainerUnknownMemberIsRefusedFromThePrimarySource checks that struct container unknown member is refused from the primary source.
func TestStructContainerUnknownMemberIsRefusedFromThePrimarySource(t *testing.T) {
	l := cacheLoader(t, nil)
	if err := givePrimary(t, l, map[string]any{
		"cache": map[string]any{
			"nodes": []any{map[string]any{"addr": "n1:1", "pool": float64(3)}},
		},
	}); err != nil {
		t.Fatalf("giving the primary source failed: %v", err)
	}
	var opts cacheOptions
	err := l.Reader().Decode("cache", &opts)
	if !errors.Is(err, ErrTypeMismatch) {
		t.Fatalf("an unknown member returned %v, want ErrTypeMismatch", err)
	}
	for _, want := range []string{"cache.nodes", "pool"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the rejection reads %q, which does not name %q", err, want)
		}
	}
}

// TestUnknownKeyNotInManifest checks that unknown key not in manifest.
func TestUnknownKeyNotInManifest(t *testing.T) {
	l := cacheLoader(t, nil)
	//nolint:misspell // "addres" is the test input, not prose: this case pins
	// that a key no module declares is refused, and spelling it correctly would
	// make it a known key and test nothing.
	err := givePrimary(t, l, map[string]any{"cache": map[string]any{"addres": "typo"}})
	if !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("a misspelled key returned %v, want ErrUnknownKey", err)
	}
	if !strings.Contains(err.Error(), "no module declares") {
		t.Fatalf("the rejection reads %q, which does not say the manifest has no such key", err)
	}
	if !strings.Contains(err.Error(), "cache.addres") {
		t.Fatalf("the rejection reads %q, which does not name the key", err)
	}
}

// TestUnknownKeyUnderAnItemLessNamespaceIsRefusedByItsFullPath checks that unknown key under an item less namespace is refused by its full path.
func TestUnknownKeyUnderAnItemLessNamespaceIsRefusedByItsFullPath(t *testing.T) {
	l := loadOver(t, declaring("cache", Schema{Namespace: "cache.sub"}))
	err := givePrimary(t, l, map[string]any{
		"cache": map[string]any{"sub": map[string]any{"ttl": "5m"}},
	})
	if !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("a key under a declared namespace returned %v, want ErrUnknownKey", err)
	}
	if !strings.Contains(err.Error(), "cache.sub.ttl") {
		t.Fatalf("the rejection reads %q, which does not name the key", err)
	}
}

// TestAValueAtAnItemLessNamespaceIsRefused checks that a value at an item less namespace is refused.
func TestAValueAtAnItemLessNamespaceIsRefused(t *testing.T) {
	l := loadOver(t, declaring("cache", Schema{Namespace: "cache.sub"}))
	err := givePrimary(t, l, map[string]any{
		"cache": map[string]any{"sub": "just a string"},
	})
	if !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("a value on a declared namespace returned %v, want ErrUnknownKey", err)
	}
	if !strings.Contains(err.Error(), "cache.sub") {
		t.Fatalf("the rejection reads %q, which does not name the path", err)
	}
	if !strings.Contains(err.Error(), "section") {
		t.Fatalf("the rejection reads %q, which does not say the path is a section", err)
	}
}

// TestKeyNotAcceptedFromPrimary checks that key not accepted from primary.
func TestKeyNotAcceptedFromPrimary(t *testing.T) {
	l := cacheLoader(t, map[string]Item{"addr": {Origins: OriginFlag, FlagName: "cache-addr"}})
	err := givePrimary(t, l, map[string]any{"cache": map[string]any{"addr": "redis:6379"}})
	if !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("a key the item does not take from the primary source returned %v, want ErrUnknownKey", err)
	}
	if !strings.Contains(err.Error(), "does not accept from the primary source") {
		t.Fatalf("the rejection reads %q, which does not tell this case from a key the manifest "+
			"has never heard of", err)
	}
}

// TestOnePathGivenTwiceIsRefused checks that one path given twice is refused.
func TestOnePathGivenTwiceIsRefused(t *testing.T) {
	for name, content := range map[string]map[string]any{
		"scalar": {"cache.addr": "flat:1", "cache": map[string]any{"addr": "nested:1"}},
		"container": {
			"cache.labels": map[string]any{"tier": "cold"},
			"cache":        map[string]any{"labels": map[string]any{"tier": "warm"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			err := givePrimary(t, cacheLoader(t, nil), content)
			if !errors.Is(err, ErrMalformedConfig) {
				t.Fatalf("one path written twice returned %v, want ErrMalformedConfig", err)
			}
			if !strings.Contains(err.Error(), "twice") {
				t.Errorf("the rejection reads %q, which does not say the path is given twice", err)
			}
		})
	}

	l := cacheLoader(t, nil)
	if err := givePrimary(t, l, map[string]any{
		"cache.addr": "flat:1",
		"cache":      map[string]any{"ttl": "1m"},
	}); err != nil {
		t.Fatalf("a section written both ways with different items in each returned %v", err)
	}
	if got := decodeCacheOptions(t, l); got.Addr != "flat:1" || got.TTL != time.Minute {
		t.Errorf("the section decoded to addr %q and ttl %v, want both spellings' items", got.Addr, got.TTL)
	}
}

// TestSectionGivenAValue checks that section given a value.
func TestSectionGivenAValue(t *testing.T) {
	l := cacheLoader(t, nil)
	err := givePrimary(t, l, map[string]any{"cache": "just a string"})
	if !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("a value on a section returned %v, want ErrUnknownKey", err)
	}
	if !strings.Contains(err.Error(), "section") {
		t.Fatalf("the rejection reads %q, which does not say the path is a section", err)
	}
}

// TestPrimaryValueTypeMismatch checks that primary value type mismatch.
func TestPrimaryValueTypeMismatch(t *testing.T) {
	l := cacheLoader(t, nil)
	if err := givePrimary(t, l, map[string]any{"cache": map[string]any{"ttl": "abc"}}); err != nil {
		t.Fatalf("applying the primary source failed: %v", err)
	}
	var opts cacheOptions
	err := l.Reader().Decode("cache", &opts)
	if !errors.Is(err, ErrTypeMismatch) {
		t.Fatalf("an unconvertible value returned %v, want ErrTypeMismatch", err)
	}
	if !strings.Contains(err.Error(), "cache.ttl") {
		t.Fatalf("the rejection reads %q, which does not name the path", err)
	}
}

// TestDecodeKeepsTheLeavesThatDecoded checks that a carrier with one illegal
// leaf still receives the values of the leaves that decoded, and that the
// failing leaf alone is reported.
func TestDecodeKeepsTheLeavesThatDecoded(t *testing.T) {
	l := cacheLoader(t, nil)
	if err := givePrimary(t, l, map[string]any{"cache": map[string]any{"addr": "redis:1", "ttl": "abc"}}); err != nil {
		t.Fatalf("applying the primary source failed: %v", err)
	}
	opts := cacheOptions{Addr: "untouched", TTL: time.Hour}
	err := l.Reader().Decode("cache", &opts)
	problems := keyProblems(t, err)
	if got, want := keyProblemPaths(problems), []string{"cache.ttl"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("the reported paths are %v, want %v", got, want)
	}
	if !errors.Is(err, ErrTypeMismatch) {
		t.Errorf("the failure %v does not match ErrTypeMismatch", err)
	}
	if opts.Addr != "redis:1" {
		t.Errorf("the legal leaf addr decoded to %q, want the primary value %q", opts.Addr, "redis:1")
	}
	if opts.Labels["tier"] != "hot" {
		t.Errorf("the legal leaf labels decoded to %v, want the default tier hot", opts.Labels)
	}
}

// TestProvenanceRecordsLayer checks that provenance records layer.
func TestProvenanceRecordsLayer(t *testing.T) {
	l := cacheLoader(t, nil)
	item := l.m.byPath["cache.addr"]
	if l.given(item) {
		t.Fatal("the default layer counts as somebody having given a value")
	}
	if err := givePrimary(t, l, map[string]any{"cache": map[string]any{"addr": "redis:6379"}}); err != nil {
		t.Fatalf("applying the primary source failed: %v", err)
	}
	if !l.given(item) {
		t.Fatal("a value the primary source gave does not count as given")
	}
}

// TestNoPrimarySourceStillYieldsDefaults checks that no primary source still yields defaults.
func TestNoPrimarySourceStillYieldsDefaults(t *testing.T) {
	l := cacheLoader(t, nil)
	opts := decodeCacheOptions(t, l)
	if opts.TTL != 5*time.Minute {
		t.Fatalf("cache.ttl decoded to %v with no primary source, want the declared default", opts.TTL)
	}
	if opts.Addr != "localhost:6379" {
		t.Fatalf("cache.addr decoded to %q with no primary source, want the declared default", opts.Addr)
	}
}

// TestDefaultsDoNotAliasThePrototype checks that defaults do not alias the prototype.
func TestDefaultsDoNotAliasThePrototype(t *testing.T) {
	defaults := cacheOptions{Labels: map[string]string{"tier": "hot"}}
	l := loadOver(t, declaring("cache", Schema{Namespace: "cache", Mounts: []Mount{{Value: &defaults}}}))
	held := decodeCacheOptions(t, l).Labels
	held["tier"] = "changed"
	if defaults.Labels["tier"] != "hot" {
		t.Fatal("writing through a decoded value reached the prototype the module declared")
	}
}

// TestPrimaryDocumentKeyFailuresCarryKeyError checks that each failure the
// primary source validator reports is a *KeyError carrying the path, the
// primary layer and the spellings of a path given twice.
func TestPrimaryDocumentKeyFailuresCarryKeyError(t *testing.T) {
	cases := []struct {
		name     string
		loader   func(*testing.T) *loader
		content  map[string]any
		sentinel error
		wantPath string
		spelled  [][]string
		redacted bool
	}{
		{
			name:     "a key no module declares",
			loader:   func(t *testing.T) *loader { return cacheLoader(t, nil) },
			content:  map[string]any{"cache": map[string]any{"unknown-setting": "x"}},
			sentinel: ErrUnknownKey,
			wantPath: "cache.unknown-setting",
		},
		{
			name: "a key the item does not accept from the primary source",
			loader: func(t *testing.T) *loader {
				return cacheLoader(t, map[string]Item{
					"addr": {Origins: OriginFlag, FlagName: "cache-addr"},
				})
			},
			content:  map[string]any{"cache": map[string]any{"addr": "redis:6379"}},
			sentinel: ErrUnknownKey,
			wantPath: "cache.addr",
		},
		{
			name: "a sensitive key the item does not accept from the primary source",
			loader: func(t *testing.T) *loader {
				return cacheLoader(t, map[string]Item{
					"addr": {
						Origins: OriginFlag, FlagName: "cache-addr",
						Sensitive: true, Description: "the cache address",
					},
				})
			},
			content:  map[string]any{"cache": map[string]any{"addr": "redis:6379"}},
			sentinel: ErrUnknownKey,
			wantPath: "cache.addr",
			redacted: true,
		},
		{
			name:     "a value where a section of input items belongs",
			loader:   func(t *testing.T) *loader { return cacheLoader(t, nil) },
			content:  map[string]any{"cache": "just a string"},
			sentinel: ErrUnknownKey,
			wantPath: "cache",
		},
		{
			name: "a value where a module declares a section",
			loader: func(t *testing.T) *loader {
				return loadOver(t, declaring("cache", Schema{Namespace: "cache.sub"}))
			},
			content:  map[string]any{"cache": map[string]any{"sub": "just a string"}},
			sentinel: ErrUnknownKey,
			wantPath: "cache.sub",
		},
		{
			name:   "a path given twice",
			loader: func(t *testing.T) *loader { return cacheLoader(t, nil) },
			content: map[string]any{
				"cache":      map[string]any{"addr": "nested:1"},
				"cache.addr": "flat:1",
			},
			sentinel: ErrMalformedConfig,
			wantPath: "cache.addr",
			spelled:  [][]string{{"cache", "addr"}, {"cache.addr"}},
		},
		{
			name: "a sensitive path given twice",
			loader: func(t *testing.T) *loader {
				return cacheLoader(t, map[string]Item{
					"addr": {Sensitive: true, Description: "the cache address"},
				})
			},
			content: map[string]any{
				"cache":      map[string]any{"addr": "nested:1"},
				"cache.addr": "flat:1",
			},
			sentinel: ErrMalformedConfig,
			wantPath: "cache.addr",
			spelled:  [][]string{{"cache", "addr"}, {"cache.addr"}},
			redacted: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := givePrimary(t, tc.loader(t), tc.content)
			if !errors.Is(err, tc.sentinel) {
				t.Fatalf("the failure %v (%T) does not match %v", err, err, tc.sentinel)
			}
			var ke *KeyError
			if !errors.As(err, &ke) {
				t.Fatalf("the failure %v (%T) is not a *KeyError", err, err)
			}
			if ke.Path != tc.wantPath {
				t.Errorf("KeyError.Path = %q, want %q", ke.Path, tc.wantPath)
			}
			if ke.Layer != LayerPrimary {
				t.Errorf("KeyError.Layer = %v, want LayerPrimary", ke.Layer)
			}
			if ke.Expected != "" {
				t.Errorf("KeyError.Expected = %q, want empty", ke.Expected)
			}
			if ke.Value != "" {
				t.Errorf("KeyError.Value = %q, want empty", ke.Value)
			}
			if ke.Redacted != tc.redacted {
				t.Errorf("KeyError.Redacted = %v, want %v", ke.Redacted, tc.redacted)
			}
			if !reflect.DeepEqual(ke.Spelled, tc.spelled) {
				t.Errorf("KeyError.Spelled = %v, want %v", ke.Spelled, tc.spelled)
			}
			if ke.Err == nil || ke.Error() != ke.Err.Error() {
				t.Errorf("KeyError text %q is not its Err's", ke.Error())
			}
		})
	}
}

// keyProblems returns the members of a joined document validation failure,
// each as the *KeyError its chain carries. It fails the test when the error is
// not a join or a member carries no *KeyError.
func keyProblems(t *testing.T, err error) []*KeyError {
	t.Helper()
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		t.Fatalf("the failure %v (%T) is not a joined error", err, err)
	}
	var out []*KeyError
	for _, member := range joined.Unwrap() {
		var ke *KeyError
		if !errors.As(member, &ke) {
			t.Fatalf("the member %v (%T) carries no *KeyError", member, member)
		}
		out = append(out, ke)
	}
	return out
}

// bareKeyProblem returns the *KeyError of a failure that must be one key
// problem returned as it is, not wrapped in a join.
func bareKeyProblem(t *testing.T, err error) *KeyError {
	t.Helper()
	if _, joined := err.(interface{ Unwrap() []error }); joined {
		t.Fatalf("one key problem returned the join %v, want the *KeyError itself", err)
	}
	var ke *KeyError
	if !errors.As(err, &ke) {
		t.Fatalf("the failure %v (%T) carries no *KeyError", err, err)
	}
	if err.Error() != ke.Error() {
		t.Fatalf("the failure reads %q, which is not the *KeyError's own %q", err, ke)
	}
	return ke
}

func keyProblemPaths(problems []*KeyError) []string {
	paths := make([]string, len(problems))
	for i, ke := range problems {
		paths[i] = ke.Path
	}
	return paths
}

func flagOnlyItem(flag string) Item {
	return Item{Origins: OriginFlag, FlagName: flag}
}

// TestPrimaryReportsEveryUnknownKey checks that a primary document with
// several keys no module declares is refused once, naming each of them.
func TestPrimaryReportsEveryUnknownKey(t *testing.T) {
	err := givePrimary(t, cacheLoader(t, nil), map[string]any{
		"cache":   map[string]any{"unknown-setting": "x"},
		"another": "y",
	})
	problems := keyProblems(t, err)
	if got, want := keyProblemPaths(problems), []string{"another", "cache.unknown-setting"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("the reported paths are %v, want %v", got, want)
	}
	for _, ke := range problems {
		if ke.Layer != LayerPrimary {
			t.Errorf("KeyError %q carries layer %v, want LayerPrimary", ke.Path, ke.Layer)
		}
	}
	if !errors.Is(err, ErrUnknownKey) {
		t.Errorf("the failure %v does not match ErrUnknownKey", err)
	}
}

// TestPrimaryReportsEveryKeyNotAcceptedFromPrimary checks that every item the
// primary source may not give is reported, not only the first.
func TestPrimaryReportsEveryKeyNotAcceptedFromPrimary(t *testing.T) {
	l := cacheLoader(t, map[string]Item{
		"addr": flagOnlyItem("cache-addr"),
		"ttl":  flagOnlyItem("cache-ttl"),
	})
	err := givePrimary(t, l, map[string]any{"cache": map[string]any{"addr": "redis:6379", "ttl": "1m"}})
	problems := keyProblems(t, err)
	if got, want := keyProblemPaths(problems), []string{"cache.addr", "cache.ttl"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("the reported paths are %v, want %v", got, want)
	}
	if !errors.Is(err, ErrUnknownKey) {
		t.Errorf("the failure %v does not match ErrUnknownKey", err)
	}
	for _, ke := range problems {
		if !strings.Contains(ke.Error(), "does not accept from the primary source") {
			t.Errorf("the member %q reads %q, which does not say the primary source may not give it", ke.Path, ke)
		}
	}
}

// TestPrimaryReportsEveryPathGivenTwice checks that every path written in two
// spellings is reported with both spellings.
func TestPrimaryReportsEveryPathGivenTwice(t *testing.T) {
	err := givePrimary(t, cacheLoader(t, nil), map[string]any{
		"cache":      map[string]any{"addr": "nested:1", "ttl": "1m"},
		"cache.ttl":  "2m",
		"cache.addr": "flat:1",
	})
	problems := keyProblems(t, err)
	if got, want := keyProblemPaths(problems), []string{"cache.addr", "cache.ttl"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("the reported paths are %v, want %v", got, want)
	}
	for _, ke := range problems {
		leaf := strings.TrimPrefix(ke.Path, "cache.")
		want := [][]string{{"cache", leaf}, {ke.Path}}
		if !reflect.DeepEqual(ke.Spelled, want) {
			t.Errorf("KeyError %q carries spellings %v, want %v", ke.Path, ke.Spelled, want)
		}
	}
	if !errors.Is(err, ErrMalformedConfig) {
		t.Errorf("the failure %v does not match ErrMalformedConfig", err)
	}
}

// TestPrimaryReportsMixedKeyProblemsInOrder checks that the three kinds of key
// problem are reported together, in the order the document is walked.
func TestPrimaryReportsMixedKeyProblemsInOrder(t *testing.T) {
	l := cacheLoader(t, map[string]Item{"ttl": flagOnlyItem("cache-ttl")})
	err := givePrimary(t, l, map[string]any{
		"cache": map[string]any{
			"aaa-unknown": "x",
			"addr":        "nested:1",
			"ttl":         "1m",
		},
		"cache.addr": "flat:1",
		"zzz":        "y",
	})
	problems := keyProblems(t, err)
	want := []string{"cache.aaa-unknown", "cache.ttl", "cache.addr", "zzz"}
	if got := keyProblemPaths(problems); !reflect.DeepEqual(got, want) {
		t.Fatalf("the reported paths are %v, want %v", got, want)
	}
	if !errors.Is(err, ErrUnknownKey) || !errors.Is(err, ErrMalformedConfig) {
		t.Errorf("the failure %v must match both ErrUnknownKey and ErrMalformedConfig", err)
	}
	var first *KeyError
	if !errors.As(err, &first) || first.Path != want[0] {
		t.Errorf("errors.As found %+v, want the first problem %q", first, want[0])
	}
	if len(problems[2].Spelled) != 2 {
		t.Errorf("the duplicate member carries spellings %v, want two", problems[2].Spelled)
	}
}

// TestPrimarySingleKeyProblemStaysBareKeyError checks that one key problem is
// returned as the *KeyError itself, not wrapped in a join.
func TestPrimarySingleKeyProblemStaysBareKeyError(t *testing.T) {
	err := givePrimary(t, cacheLoader(t, nil), map[string]any{
		"cache": map[string]any{"unknown-setting": "x"},
	})
	ke := bareKeyProblem(t, err)
	if ke.Path != "cache.unknown-setting" {
		t.Errorf("KeyError.Path = %q, want cache.unknown-setting", ke.Path)
	}
}

// TestPrimaryKeyProblemsKeepSensitiveValuesOut checks that each member of a
// joined failure is redacted on its own and none of them prints a value.
func TestPrimaryKeyProblemsKeepSensitiveValuesOut(t *testing.T) {
	l := cacheLoader(t, map[string]Item{
		"addr": {Origins: OriginFlag, FlagName: "cache-addr", Sensitive: true, Description: "the cache address"},
		"ttl":  {Sensitive: true, Description: "the cache ttl"},
	})
	err := givePrimary(t, l, map[string]any{
		"cache":     map[string]any{"addr": "s3cret-one:1", "ttl": "s3cret-two"},
		"cache.ttl": "s3cret-three",
	})
	problems := keyProblems(t, err)
	if len(problems) != 2 {
		t.Fatalf("got %d members (%v), want 2", len(problems), err)
	}
	for _, ke := range problems {
		if !ke.Redacted {
			t.Errorf("KeyError %q is not redacted", ke.Path)
		}
	}
	for _, leak := range []string{"s3cret-one", "s3cret-two", "s3cret-three"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("the failure text %q leaks %q", err, leak)
		}
	}
}

// TestUnparsablePrimarySourceCarriesNoKeyError checks that a primary document
// the parser refuses is ErrMalformedConfig and not a *KeyError.
func TestUnparsablePrimarySourceCarriesNoKeyError(t *testing.T) {
	parser := fakeFormat{name: "yaml", err: errors.New("line 1: mapping values are not allowed here")}
	reg := core.New()
	reg.Register(identifying("host", HostIdentity{Prefix: "MYAPP"}))
	reg.Register(providing("source.file", defaultSource()))
	reg.Register(providing("format.yaml", parser))
	reg.Register(declaring("cache", Schema{
		Namespace: "cache",
		Mounts:    []Mount{{Value: &cacheOptions{}}},
	}))
	l, err := newLoader(reg, io.Discard)
	if err != nil {
		t.Fatalf("collecting the declarations failed: %v", err)
	}
	err = l.ReadPrimary(t.Context(), "file:///app.yaml")
	if !errors.Is(err, ErrMalformedConfig) {
		t.Fatalf("an unparsable primary source returned %v, want ErrMalformedConfig", err)
	}
	if ke, ok := errors.AsType[*KeyError](err); ok {
		t.Fatalf("an unparsable primary source carried %+v, want no *KeyError", ke)
	}
}
