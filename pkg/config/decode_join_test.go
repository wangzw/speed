package config

import (
	"errors"
	"testing"
	"time"
)

func primaryLoader(t *testing.T, carrier any, content map[string]any) *loader {
	t.Helper()
	l := loadOver(t,
		declaring("cache", Schema{Namespace: "cache", Mounts: []Mount{{Value: carrier}}}),
		providing("transport",
			fakeSource{scheme: "test", data: []byte("ignored"), format: "yaml"},
			fakeFormat{name: "yaml", content: content}))
	if err := l.ReadPrimary(t.Context(), "test:///anywhere"); err != nil {
		t.Fatalf("reading the primary source failed: %v", err)
	}
	return l
}

func checkJoinedKeyErrors(t *testing.T, err error, wantPaths []string, class error) []*KeyError {
	t.Helper()
	if err == nil {
		t.Fatal("Decode returned nil, want a joined failure")
	}
	if class != nil && !errors.Is(err, class) {
		t.Fatalf("Decode returned %v, want %v", err, class)
	}
	var ke *KeyError
	if !errors.As(err, &ke) {
		t.Fatalf("Decode returned %v (%T), want a *KeyError among its failures", err, err)
	}
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		t.Fatalf("Decode returned %v (%T), and one Decode has to join every failing "+
			"leaf so Unwrap() []error recovers them all", err, err)
	}
	members := joined.Unwrap()
	if len(members) != len(wantPaths) {
		t.Fatalf("Decode returned %d failures (%v), want %d, one for each path %v",
			len(members), err, len(wantPaths), wantPaths)
	}
	failures := make([]*KeyError, len(members))
	for i, member := range members {
		var memberKey *KeyError
		if !errors.As(member, &memberKey) {
			t.Fatalf("failure %d is %v (%T), want a *KeyError", i, member, member)
		}
		if memberKey.Path != wantPaths[i] {
			t.Fatalf("failure %d names path %q, want %q; the joined failures must come in "+
				"the carrier struct's field order", i, memberKey.Path, wantPaths[i])
		}
		failures[i] = memberKey
	}
	if ke.Path != failures[0].Path {
		t.Fatalf("errors.As picked path %q, want the first failing path %q", ke.Path, failures[0].Path)
	}
	return failures
}

// TestDecodeJoinsEveryFailingLeaf checks that Decode joins every failing leaf
// in field order instead of stopping at the first.
func TestDecodeJoinsEveryFailingLeaf(t *testing.T) {
	t.Run("two conversion failures", func(t *testing.T) {
		type carrier struct {
			Port int
			TTL  time.Duration
		}
		var defaults carrier
		l := primaryLoader(t, &defaults, map[string]any{
			"cache": map[string]any{"port": "not-an-int", "ttl": "not-a-duration"},
		})
		var got carrier
		err := l.Reader().Decode("cache", &got)
		checkJoinedKeyErrors(t, err, []string{"cache.port", "cache.ttl"}, ErrTypeMismatch)
	})

	t.Run("a missing required leaf and a type mismatch", func(t *testing.T) {
		type carrier struct {
			Port  int
			Token string
		}
		var defaults carrier
		l := loadOver(t,
			declaring("cache", Schema{
				Namespace: "cache",
				Mounts:    []Mount{{Value: &defaults}},
				Items: map[string]Item{
					"token": {Required: true},
				},
			}),
			providing("transport",
				fakeSource{scheme: "test", data: []byte("ignored"), format: "yaml"},
				fakeFormat{name: "yaml", content: map[string]any{
					"cache": map[string]any{"port": "not-an-int"},
				}}))
		if err := l.ReadPrimary(t.Context(), "test:///anywhere"); err != nil {
			t.Fatalf("reading the primary source failed: %v", err)
		}
		var got carrier
		err := l.Reader().Decode("cache", &got)
		checkJoinedKeyErrors(t, err, []string{"cache.port", "cache.token"}, nil)
		if !errors.Is(err, ErrTypeMismatch) || !errors.Is(err, ErrMissingRequired) {
			t.Fatalf("Decode returned %v, want both ErrTypeMismatch and ErrMissingRequired", err)
		}
	})

	t.Run("an inlined embedded struct's leaf failure", func(t *testing.T) {
		type carrier struct {
			EmbeddedOptions
			Port int
		}
		var defaults carrier
		l := loadOver(t,
			declaring("cache", Schema{
				Namespace: "cache",
				Mounts:    []Mount{{Value: &defaults}},
				Items: map[string]Item{
					"addr": {Constraints: []Constraint{testNonEmptyConstraint{}}},
					"port": {Constraints: []Constraint{testPositiveConstraint{}}},
				},
			}),
			providing("transport",
				fakeSource{scheme: "test", data: []byte("ignored"), format: "yaml"},
				fakeFormat{name: "yaml", content: map[string]any{
					"cache": map[string]any{"addr": "", "port": 0},
				}}))
		if err := l.ReadPrimary(t.Context(), "test:///anywhere"); err != nil {
			t.Fatalf("reading the primary source failed: %v", err)
		}
		var got carrier
		err := l.Reader().Decode("cache", &got)
		failures := checkJoinedKeyErrors(t, err, []string{"cache.addr", "cache.port"}, ErrConstraintViolated)
		if failures[0].Expected != "not empty" || failures[1].Expected != "greater than zero" {
			t.Fatalf("joined failures = [%q, %q], want [not empty, greater than zero]",
				failures[0].Expected, failures[1].Expected)
		}
	})

	t.Run("a top-level, a nested and a pointer-nested failure", func(t *testing.T) {
		type nested struct {
			Port int
		}
		type carrier struct {
			Addr  string
			Redis nested
			Cache *nested
		}
		defaults := carrier{Cache: &nested{}}
		l := loadOver(t,
			declaring("cache", Schema{
				Namespace: "cache",
				Mounts:    []Mount{{Value: &defaults}},
			}),
			providing("transport",
				fakeSource{scheme: "test", data: []byte("ignored"), format: "yaml"},
				fakeFormat{name: "yaml", content: map[string]any{
					"cache": map[string]any{
						"addr":  42,
						"redis": map[string]any{"port": "not-an-int"},
						"cache": map[string]any{"port": "also-not-an-int"},
					},
				}}))
		if err := l.ReadPrimary(t.Context(), "test:///anywhere"); err != nil {
			t.Fatalf("reading the primary source failed: %v", err)
		}
		got := carrier{Cache: &nested{}}
		err := l.Reader().Decode("cache", &got)
		checkJoinedKeyErrors(t, err, []string{"cache.addr", "cache.redis.port", "cache.cache.port"}, ErrTypeMismatch)
	})
}
