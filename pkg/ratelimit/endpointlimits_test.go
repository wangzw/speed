package ratelimit

import (
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/clock"
)

type endpointLimitsValue struct {
	name   string
	text   string
	inside bool
}

var endpointLimitsValues = []endpointLimitsValue{
	{"an empty object", `{}`, true},
	{"the design example", `{"mcp": {"limit": 600, "window": "1m"}, "api": {"limit": 200}}`, true},
	{"a window alone", `{"api": {"window": "30s"}}`, true},
	{"a key carrying a colon", `{"a:b": {"limit": 1}}`, true},
	{"an upper-case key", `{"API": {"limit": 1}}`, true},
	{"keys that differ only in case", `{"api": {"limit": 1}, "API": {"limit": 2}}`, true},
	{"a limit as text", `{"api": {"limit": "1"}}`, false},
	{"an empty text", ``, false},
	{"an array", `[]`, false},
	{"null", `null`, false},
	{"a string", `"x"`, false},
	{"a number", `1`, false},
	{"an empty key", `{"": {"limit": 1}}`, false},
	{"the reserved name", `{"*": {"limit": 1}}`, false},
	{"a key with a space", `{"a b": {"limit": 1}}`, false},
	{"a key with a tab", `{"a\tb": {"limit": 1}}`, false},
	{"a key with a control character", `{"a\u0000b": {"limit": 1}}`, false},
	{"a null value", `{"api": null}`, false},
	{"an array value", `{"api": []}`, false},
	{"a string value", `{"api": "1"}`, false},
	{"a number value", `{"api": 1}`, false},
	{"a null limit", `{"api": {"limit": null}}`, false},
	{"a null window", `{"api": {"window": null}}`, false},
	{"an unknown member", `{"api": {"limit": 1, "burst": 2}}`, false},
	{"a zero limit", `{"api": {"limit": 0}}`, false},
	{"a negative limit", `{"api": {"limit": -1}}`, false},
	{"a fractional limit", `{"api": {"limit": 1.5}}`, false},
	{"a fractional limit of one", `{"api": {"limit": 1.0}}`, false},
	{"an exponent limit", `{"api": {"limit": 1e2}}`, false},
	{"a limit beyond int", `{"api": {"limit": 99999999999999999999}}`, false},
	{"a bad window", `{"api": {"window": "one minute"}}`, false},
	{"a zero window", `{"api": {"window": "0s"}}`, false},
	{"a negative window", `{"api": {"window": "-1m"}}`, false},
	{"a window as a number", `{"api": {"window": 60}}`, false},
	{"a window one past the longest", `{"api": {"window": "` + (maxWindow + time.Nanosecond).String() + `"}}`, false},
	{"a duplicate key", `{"api": {"limit": 1}, "api": {"limit": 2}}`, false},
	{"a duplicate member", `{"api": {"limit": 5, "limit": 1}}`, false},
	{"trailing data", `{} {}`, false},
	{"trailing garbage", `{}x`, false},
}

// TestTheEndpointLimitsReadHoldsTheDeclaredDomain checks the read predicate
// alone: every text is read inside or outside the domain as the table declares.
// The store's write refusal is checked by
// TestEndpointLimitsOutsideItsDomainIsRefusedWhereItIsWritten.
func TestTheEndpointLimitsReadHoldsTheDeclaredDomain(t *testing.T) {
	for _, v := range endpointLimitsValues {
		if got := endpointLimitsInDomain(v.text); got != v.inside {
			t.Errorf("%s: %q read inside the domain = %v, want %v", v.name, v.text, got, v.inside)
		}
	}
}

// TestEndpointLimitsCacheAnswersTheSameParseForAnUnchangedText checks that a
// repeated text is answered from the cache instead of being parsed again.
func TestEndpointLimitsCacheAnswersTheSameParseForAnUnchangedText(t *testing.T) {
	l := newLimiter(nil, nil, clock.Real())
	text := `{"api": {"limit": 3}, "mcp": {"window": "30s"}}`

	first := l.endpointLimits(text)
	second := l.endpointLimits(text)
	if first != second {
		t.Fatal("the cache parsed an unchanged text again")
	}
	if !first.ok {
		t.Fatal("a text inside the domain was read outside it")
	}
	if got := first.entries["api"].limit; got != 3 {
		t.Errorf("api's limit = %d, want 3", got)
	}
	if got := first.entries["mcp"].window; got != 30*time.Second {
		t.Errorf("mcp's window = %v, want 30s", got)
	}
}

// TestEndpointLimitsCacheKeepsAnOutsideDomainOutcome checks that a text outside
// the domain is cached by its outcome, not parsed again.
func TestEndpointLimitsCacheKeepsAnOutsideDomainOutcome(t *testing.T) {
	l := newLimiter(nil, nil, clock.Real())
	text := `{"api": {"limit": 0}}`

	first := l.endpointLimits(text)
	second := l.endpointLimits(text)
	if first != second {
		t.Fatal("the cache parsed an unchanged outside-domain text again")
	}
	if first.ok {
		t.Fatal("a zero limit was read inside the domain")
	}
}

// TestEndpointLimitsCacheClearsWholeWhenFull checks that a 65th text empties the
// cache rather than evicting one entry.
func TestEndpointLimitsCacheClearsWholeWhenFull(t *testing.T) {
	l := newLimiter(nil, nil, clock.Real())
	text := func(i int) string { return fmt.Sprintf(`{"a%d": {"limit": 1}}`, i) }
	first := l.endpointLimits(text(0))
	for i := 1; i < endpointLimitsCacheSize; i++ {
		l.endpointLimits(text(i))
	}
	if l.endpointLimits(text(0)) != first {
		t.Fatal("the cache dropped an entry before it held 64 texts")
	}

	added := l.endpointLimits(text(endpointLimitsCacheSize))
	cached := cachedTexts(&l.limitsCache)
	if len(cached) != 1 || cached[0] != text(endpointLimitsCacheSize) {
		t.Fatalf("the cache holds %d texts after the 65th, want only the 65th: the whole cache clears", len(cached))
	}
	if l.endpointLimits(text(endpointLimitsCacheSize)) != added {
		t.Fatal("the text added after the cache was cleared was not kept")
	}
}

func cachedTexts(c *endpointLimitsCache) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	texts := make([]string, 0, len(c.entries))
	for text := range c.entries {
		texts = append(texts, text)
	}
	return texts
}

// TestEndpointLimitKeysAreComparedExactly checks that two keys differing only in
// case are two entries rather than one repeated key.
func TestEndpointLimitKeysAreComparedExactly(t *testing.T) {
	parsed := parseEndpointLimits(`{"api": {"limit": 1}, "API": {"limit": 2}}`)
	if !parsed.ok {
		t.Fatal("two keys differing only in case were read outside the domain")
	}
	if len(parsed.entries) != 2 {
		t.Fatalf("the text parsed to %d entries, want 2", len(parsed.entries))
	}
	if got := parsed.entries["api"].limit; got != 1 {
		t.Errorf("api's limit = %d, want 1", got)
	}
	if got := parsed.entries["API"].limit; got != 2 {
		t.Errorf("API's limit = %d, want 2", got)
	}
}

// TestEndpointLimitsCacheServesConcurrentReaders checks the cache under concurrent
// readers; run with -race.
func TestEndpointLimitsCacheServesConcurrentReaders(t *testing.T) {
	l := newLimiter(nil, nil, clock.Real())
	padding := strings.Repeat(" ", 1024)
	texts := []string{
		`{"api": {"limit": 1}}`,
		`{"mcp": {"window": "1m"}}`,
		`{"api": {"limit": 0}}`,
		`{}`,
		`{"api":` + padding + `{"limit": 1}}`,
		`{"api":` + padding + `{"limit": 2}}`,
	}

	var group sync.WaitGroup
	for worker := 0; worker < 16; worker++ {
		group.Add(1)
		go func(worker int) {
			defer group.Done()
			for round := 0; round < 200; round++ {
				text := texts[(worker+round)%len(texts)]
				got, want := l.endpointLimits(text), parseEndpointLimits(text)
				if got.ok != want.ok || !reflect.DeepEqual(got.entries, want.entries) {
					t.Errorf("the cache answered a different text's parse for the %d-byte text ending %q",
						len(text), text[max(len(text)-8, 0):])
					return
				}
			}
		}(worker)
	}
	group.Wait()
}
