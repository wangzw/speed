package mcp

import (
	"fmt"
	"maps"
	pathpkg "path"
	"slices"
	"strings"
	"time"

	"github.com/vislake/speed/pkg/config"
)

const (
	configNamespace = "mcp"
	configPath      = configNamespace

	serversItem        = "servers"
	maxResultBytesItem = "max-result-bytes"
	maxEventBytesItem  = "max-event-bytes"
	endpointKey        = "endpoint"
	pathKey            = "path"

	// defaultMaxResultBytes is the cap on one replay's response body when the
	// configuration does not set one.
	defaultMaxResultBytes = int64(1 << 20)
	// defaultMaxEventBytes is the cap on one SSE event of a push tool call and the
	// payload of one event of a subscription when the configuration does not set
	// one.
	defaultMaxEventBytes = int64(1 << 20)
	// defaultGuardEvery is the interval between guard runs while a subscription
	// lasts.
	defaultGuardEvery = 5 * time.Minute
)

type moduleConfig struct {
	// MaxResultBytes is the largest response body a replayed tool call accepts.
	// It is a pointer so an absent key takes the default instead of reading as 0.
	MaxResultBytes *int64 `config:"max-result-bytes"`
	// MaxEventBytes is the cap on one SSE event of a push tool call and the
	// payload of one event of a subscription. It is a pointer so an absent key
	// takes the default instead of reading as 0.
	MaxEventBytes *int64 `config:"max-event-bytes"`

	Servers map[string]serverConfig `config:"servers"`
}

// limits are the two caps the module observes: the buffered response body of a
// replay, and the cap on one SSE event of a push tool call and the payload of
// one event of a subscription.
type limits struct {
	resultBytes int64
	eventBytes  int64
}

type serverConfig struct {
	// Endpoint names the declared endpoint the server's route is mounted on.
	Endpoint string `config:"endpoint"`
	// Path is the route path in the form gin keeps it; it carries no dynamic or
	// wildcard segment.
	Path string `config:"path"`

	// Unknown collects the keys of the entry that name none of the fields above.
	// Configuration checks no key inside a container leaf, so without it a
	// misspelled path would vanish and the server would start with no route.
	Unknown map[string]any `config:",remain"`
}

// server is one configured MCP server: its name, the endpoint and path its
// route is mounted on, the instructions merged for it, the tools and events it
// offers, and the limits a subscription observes.
type server struct {
	name          string
	endpoint      string
	path          string
	instructions  string
	tools         []*tool
	events        []*eventType // in name order
	maxEventBytes int64
	guardEvery    time.Duration // 5 minutes; no configuration sets it, only a test shortens it
}

// configDefaults is the prototype this module declares. The server set is empty
// in it: a default server would need an endpoint and a path nobody wrote, and
// the "no server is configured" stance could never be taken.
var configDefaults = moduleConfig{}

func schema() config.Schema {
	return config.Schema{
		Namespace: configNamespace,
		Mounts:    []config.Mount{{Value: &configDefaults}},
		Items: map[string]config.Item{
			maxResultBytesItem: {
				Origins: config.OriginPrimary,
				Description: "the largest replay response body a tool call accepts, in " +
					"bytes; leaving it out takes one mebibyte",
			},
			maxEventBytesItem: {
				Origins: config.OriginPrimary,
				Description: "the largest SSE event a push tool call forwards, and the " +
					"largest payload of one event of a subscription, in bytes; leaving " +
					"it out takes one mebibyte",
			},
			serversItem: {
				Origins: config.OriginPrimary,
				Description: "the MCP servers, each mounted on an endpoint at one " +
					"path",
			},
		},
	}
}

// resolve validates the configuration and returns the servers by name together
// with the two caps. An empty server set is valid: it is what makes the module
// stand down in Prepare rather than fail.
func (c moduleConfig) resolve() (map[string]*server, limits, error) {
	resolvedLimits := limits{
		resultBytes: defaultMaxResultBytes,
		eventBytes:  defaultMaxEventBytes,
	}
	if c.MaxResultBytes != nil {
		if *c.MaxResultBytes <= 0 {
			return nil, limits{}, fmt.Errorf("%w: %s.%s is %d; it has to be positive, because it "+
				"bounds how much of a replay's response body a tool call accepts, and leaving "+
				"the key out takes the default of %d bytes",
				ErrInvalidConfig, configPath, maxResultBytesItem, *c.MaxResultBytes,
				defaultMaxResultBytes)
		}
		resolvedLimits.resultBytes = *c.MaxResultBytes
	}
	if c.MaxEventBytes != nil {
		if *c.MaxEventBytes <= 0 {
			return nil, limits{}, fmt.Errorf("%w: %s.%s is %d; it has to be positive, because it "+
				"bounds one SSE event of a push tool call and the payload of one event of a "+
				"subscription, and leaving the key out takes the default of %d bytes",
				ErrInvalidConfig, configPath, maxEventBytesItem, *c.MaxEventBytes,
				defaultMaxEventBytes)
		}
		resolvedLimits.eventBytes = *c.MaxEventBytes
	}
	servers := make(map[string]*server, len(c.Servers))
	for _, name := range slices.Sorted(maps.Keys(c.Servers)) {
		resolved, err := c.Servers[name].resolve(name)
		if err != nil {
			return nil, limits{}, err
		}
		resolved.maxEventBytes = resolvedLimits.eventBytes
		resolved.guardEvery = defaultGuardEvery
		servers[name] = resolved
	}
	return servers, resolvedLimits, nil
}

func (c serverConfig) resolve(name string) (*server, error) {
	if !validServerName(name) {
		return nil, fmt.Errorf("%w: %s.%s names the server %q, and a server name is "+
			"lowercase letters, digits and \"-\", starting with a letter. Rename the entry",
			ErrInvalidConfig, configPath, serversItem, name)
	}
	if len(c.Unknown) > 0 {
		unknown := slices.Sorted(maps.Keys(c.Unknown))
		return nil, fmt.Errorf("%w: %s.%s.%s gives %s, which %s not among the keys a "+
			"server takes: %s. Correct the spelling",
			ErrInvalidConfig, configPath, serversItem, name, quotedList(unknown),
			pluralVerb(len(unknown)), quotedList([]string{endpointKey, pathKey}))
	}
	if c.Endpoint == "" {
		return nil, fmt.Errorf("%w: %s.%s.%s.%s is empty; it has to name a declared "+
			"endpoint", ErrInvalidConfig, configPath, serversItem, name, endpointKey)
	}
	if c.Path == "" {
		return nil, fmt.Errorf("%w: %s.%s.%s.%s is empty; it has to be the route path, "+
			"for example %q", ErrInvalidConfig, configPath, serversItem, name, pathKey,
			"/mcp/"+name)
	}
	if defect, ok := serverPathDefect(c.Path); !ok {
		return nil, fmt.Errorf("%w: %s.%s.%s.%s is %q: %s",
			ErrInvalidConfig, configPath, serversItem, name, pathKey, c.Path, defect)
	}
	return &server{name: name, endpoint: c.Endpoint, path: c.Path}, nil
}

// validServerName reports whether name is in the server-name domain: lowercase
// letters, digits and "-", starting with a letter.
func validServerName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
		case i > 0 && (r >= '0' && r <= '9' || r == '-'):
		default:
			return false
		}
	}
	return true
}

// serverPathDefect reports whether path is the form gin keeps it in and is a
// literal path: every segment is made of RFC 3986 pchar, carries no
// percent-encoding, and has no colon or star that gin would read as a parameter
// marker. The second result is true when the path is usable.
func serverPathDefect(path string) (string, bool) {
	if !strings.HasPrefix(path, "/") {
		return "a route path is absolute, so write it with a leading \"/\"", false
	}
	if kept := ginKeptPath(path); kept != path {
		return fmt.Sprintf("gin keeps this path as %q, so write that", kept), false
	}
	for _, segment := range strings.Split(strings.Trim(path, "/"), "/") {
		if i := strings.IndexAny(segment, ":*"); i >= 0 {
			return fmt.Sprintf("the segment %q contains %q, which gin reads as a parameter "+
				"marker, and a server path is literal", segment, segment[i]), false
		}
		if i := strings.IndexByte(segment, '%'); i >= 0 {
			return fmt.Sprintf("the segment %q carries a percent-encoding at byte %d; routes "+
				"match the decoded path, so a percent-encoded path is unreachable as written",
				segment, i), false
		}
		if bad, ok := firstNonPchar(segment); !ok {
			return fmt.Sprintf("the segment %q contains %q, which is outside the characters "+
				"a URL path may carry", segment, bad), false
		}
	}
	return "", true
}

// firstNonPchar returns the first byte of segment that RFC 3986 pchar does not
// admit, and whether the whole segment is pchar.
func firstNonPchar(segment string) (byte, bool) {
	for i := 0; i < len(segment); i++ {
		b := segment[i]
		switch {
		case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9':
		case b == '-' || b == '.' || b == '_' || b == '~' || b == ':':
		case b == '!' || b == '$' || b == '&' || b == '\'' || b == '(' || b == ')' ||
			b == '*' || b == '+' || b == ',' || b == ';' || b == '=' || b == '@':
		case b == '%':
			if i+2 >= len(segment) || !isHexDigit(segment[i+1]) || !isHexDigit(segment[i+2]) {
				return b, false
			}
			i += 2
		default:
			return b, false
		}
	}
	return 0, true
}

func isHexDigit(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F'
}

// ginKeptPath is the form gin rewrites a registered path to: cleaned, with a
// trailing slash the writer gave it kept.
func ginKeptPath(path string) string {
	cleaned := pathpkg.Join("/", path)
	if strings.HasSuffix(path, "/") && !strings.HasSuffix(cleaned, "/") {
		cleaned += "/"
	}
	return cleaned
}

func pluralVerb(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}
