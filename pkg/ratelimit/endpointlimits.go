package ratelimit

import (
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// endpointLimit is one endpoint's entry in the endpoint-limits setting. A zero
// field is one the text leaves out.
type endpointLimit struct {
	limit  int
	window time.Duration
}

// endpointLimitsParse is one text's parse; ok is false when the text is outside
// the domain, and entries is nil then.
type endpointLimitsParse struct {
	entries map[string]endpointLimit
	ok      bool
}

const endpointLimitsCacheSize = 64

type endpointLimitsCache struct {
	mu      sync.Mutex
	entries map[string]*endpointLimitsParse
}

func (c *endpointLimitsCache) parse(text string) *endpointLimitsParse {
	c.mu.Lock()
	defer c.mu.Unlock()
	if parsed, ok := c.entries[text]; ok {
		return parsed
	}
	if len(c.entries) >= endpointLimitsCacheSize {
		clear(c.entries)
	}
	if c.entries == nil {
		c.entries = make(map[string]*endpointLimitsParse, endpointLimitsCacheSize)
	}
	parsed := parseEndpointLimits(text)
	c.entries[text] = parsed
	return parsed
}

func (l *limiter) endpointLimits(text string) *endpointLimitsParse {
	return l.limitsCache.parse(text)
}

func endpointLimitsInDomain(text string) bool {
	return parseEndpointLimits(text).ok
}

// parseEndpointLimits walks the text's tokens rather than decoding it into a
// map, because a map keeps the last of two duplicate keys without a trace.
func parseEndpointLimits(text string) *endpointLimitsParse {
	outside := &endpointLimitsParse{}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return outside
	}

	entries := make(map[string]endpointLimit)
	seen := make(map[string]struct{})
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return outside
		}
		name, ok := token.(string)
		if !ok || !endpointNameInDomain(name) {
			return outside
		}
		if _, twice := seen[name]; twice {
			return outside
		}
		seen[name] = struct{}{}

		entry, ok := parseEndpointLimit(decoder)
		if !ok {
			return outside
		}
		entries[name] = entry
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return outside
	}
	if _, err := decoder.Token(); err != io.EOF {
		return outside
	}
	return &endpointLimitsParse{entries: entries, ok: true}
}

func parseEndpointLimit(decoder *json.Decoder) (endpointLimit, bool) {
	var entry endpointLimit
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return entry, false
	}
	seen := make(map[string]struct{})
	for decoder.More() {
		member, err := decoder.Token()
		if err != nil {
			return entry, false
		}
		name, ok := member.(string)
		if !ok {
			return entry, false
		}
		if _, twice := seen[name]; twice {
			return entry, false
		}
		seen[name] = struct{}{}
		value, err := decoder.Token()
		if err != nil || value == nil {
			return entry, false
		}
		switch name {
		case "limit":
			number, ok := value.(json.Number)
			if !ok {
				return entry, false
			}
			limit, err := strconv.Atoi(string(number))
			if err != nil || !limitInDomain(limit) {
				return entry, false
			}
			entry.limit = limit
		case "window":
			text, ok := value.(string)
			if !ok {
				return entry, false
			}
			window, err := time.ParseDuration(text)
			if err != nil || !windowInDomain(window) {
				return entry, false
			}
			entry.window = window
		default:
			return entry, false
		}
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return entry, false
	}
	return entry, true
}

func endpointNameInDomain(name string) bool {
	if name == "" || name == "*" {
		return false
	}
	return strings.IndexFunc(name, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) < 0
}
