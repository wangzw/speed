package http

import (
	"fmt"
	"maps"
	"net"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/vislake/speed/pkg/config"
)

const configNamespace = "http"

const configPath = configNamespace

const listenersItem = "listeners"

const endpointsItem = "endpoints"

const listenerDefaultsItem = "listener-defaults"

const endpointDefaultsItem = "endpoint-defaults"

const trustedProxiesItem = "trusted-proxies"

const remoteIPHeadersItem = "remote-ip-headers"

// reservedEndpointName is the endpoint name configuration cannot declare. A
// list of endpoint names elsewhere writes it to mean every declared endpoint,
// and an endpoint of that name would be indistinguishable from the wildcard.
const reservedEndpointName = "*"

const inheritedAddressPrefix = "fd:"

type moduleConfig struct {
	Listeners map[string]listenerConfig `config:"listeners"`
	Endpoints map[string]endpointConfig `config:"endpoints"`

	ListenerDefaults listenerDefaults `config:"listener-defaults"`
	EndpointDefaults endpointDefaults `config:"endpoint-defaults"`

	// TrustedProxies are the networks in front of this deployment, each an IP
	// address or a CIDR block; an endpoint that writes none inherits this list,
	// and an explicit empty list trusts nobody.
	TrustedProxies []string `config:"trusted-proxies"`
	// RemoteIPHeaders name the headers a trusted proxy writes the client
	// address into, in the order they are read; an endpoint that writes none
	// inherits this list, and an explicit empty list leaves gin's default.
	RemoteIPHeaders []string `config:"remote-ip-headers"`
}

// listenerDefaults holds the module-level listener defaults. A nil member means the
// reader supplied no value for the item, and resolve uses the built-in constant.
type listenerDefaults struct {
	ReadHeaderTimeout *time.Duration `config:"read-header-timeout"`
	ReadTimeout       *time.Duration `config:"read-timeout"`
	WriteTimeout      *time.Duration `config:"write-timeout"`
	IdleTimeout       *time.Duration `config:"idle-timeout"`
	DrainTimeout      *time.Duration `config:"drain-timeout"`
}

// endpointDefaults holds the module-level endpoint defaults. A nil member means the
// reader supplied no value for the item, and resolve uses the built-in constant.
type endpointDefaults struct {
	MaxBodyBytes *int64 `config:"max-body-bytes"`
}

type listenerConfig struct {
	Address string `config:"address"`

	// ReadHeaderTimeout bounds how long the request headers may take to arrive. It is one of the two durations that cannot be switched off: a server with no header timeout is held open indefinitely by a client sending its headers one byte at a time.
	ReadHeaderTimeout *time.Duration `config:"read-header-timeout"`
	// ReadTimeout bounds the whole request read, 0 for no bound.
	ReadTimeout *time.Duration `config:"read-timeout"`
	// WriteTimeout bounds the response write, 0 for no bound.
	WriteTimeout *time.Duration `config:"write-timeout"`
	// IdleTimeout bounds how long a kept-alive connection may sit idle, 0 for no bound.
	IdleTimeout *time.Duration `config:"idle-timeout"`
	// DrainTimeout is how long the shutdown waits for this listener's in-flight requests. It is the other duration that cannot be switched off: it is the only bound the drain has, because the context Stop and Close receive has its cancellation stripped.
	DrainTimeout *time.Duration `config:"drain-timeout"`

	TLSCertFile string `config:"tls-cert-file"`
	TLSKeyFile  string `config:"tls-key-file"`

	// Unknown collects the keys of the entry that name none of the fields above. Configuration checks no key inside a container leaf, so without it a misspelled drain-timeout would vanish and the default would govern a listener its operator believed configured otherwise; resolve refuses the entry instead.
	Unknown map[string]any `config:",remain"`
}

type endpointConfig struct {
	// Listener names the listener this endpoint's socket is. The name has to
	// match an entry under the listener set; resolve refuses one that does
	// not.
	Listener string `config:"listener"`

	Prefixes []string `config:"prefixes"`

	// MaxBodyBytes is the request body limit the body limit layer of the chain imposes, 0
	// for no limit.
	MaxBodyBytes *int64 `config:"max-body-bytes"`

	// RequestEncodings lists the content codings the request decoding layer accepts; only "gzip" and "deflate" are decoded.
	RequestEncodings []string `config:"request-encodings"`
	// MaxDecodedBodyBytes bounds the decoded request body; it is required and positive when RequestEncodings lists a coding, and must be absent otherwise.
	MaxDecodedBodyBytes *int64 `config:"max-decoded-body-bytes"`

	// TrustedProxies are the networks in front of this endpoint whose forwarded-address headers are believed when the client address is worked out. An omitted key inherits the module-level list; an explicit empty list trusts nobody, the safe default, so a client cannot choose the address Context.ClientIP reports by writing a header.
	TrustedProxies  []string `config:"trusted-proxies"`
	RemoteIPHeaders []string `config:"remote-ip-headers"`

	// Unknown collects the keys of the entry that name none of the fields above. Configuration checks no key inside a container leaf, so without it a misspelled body limit would vanish and the default would govern an endpoint its operator believed configured otherwise; resolve refuses the entry instead.
	Unknown map[string]any `config:",remain"`
}

// The built-in values of the listener-defaults and endpoint-defaults items: a listener or endpoint entry that leaves a member out takes that item, and an entry that writes the member overrides it.
const (
	defaultReadHeaderTimeout = 10 * time.Second
	defaultReadTimeout       = 30 * time.Second
	defaultWriteTimeout      = 30 * time.Second
	defaultIdleTimeout       = 120 * time.Second
	defaultDrainTimeout      = 30 * time.Second
	defaultMaxBodyBytes      = int64(1 << 20)
)

// configDefaults is the prototype this module declares. The listener and endpoint sets are empty in it: a default listener would open a port on every host that never asked for one, and the "no listener is configured" startup failure could never be taken.
var configDefaults = moduleConfig{
	ListenerDefaults: listenerDefaults{
		ReadHeaderTimeout: pointerTo(defaultReadHeaderTimeout),
		ReadTimeout:       pointerTo(defaultReadTimeout),
		WriteTimeout:      pointerTo(defaultWriteTimeout),
		IdleTimeout:       pointerTo(defaultIdleTimeout),
		DrainTimeout:      pointerTo(defaultDrainTimeout),
	},
	EndpointDefaults: endpointDefaults{MaxBodyBytes: pointerTo(defaultMaxBodyBytes)},
}

func schema() config.Schema {
	return config.Schema{
		Namespace: configNamespace,
		Mounts:    []config.Mount{{Value: &configDefaults}},
		Items: map[string]config.Item{
			listenersItem: {
				Origins:     config.OriginPrimary | config.OriginEnv,
				Description: "the listening sockets, each with its own address, timeouts and TLS",
			},
			endpointsItem: {
				Origins:     config.OriginPrimary,
				Description: "the routing endpoints, each hanging on a listener and carrying its chain settings",
			},
			listenerDefaultsItem + ".read-header-timeout": {
				Origins:     config.OriginPrimary | config.OriginEnv,
				Description: "the read-header timeout a listener takes when its entry leaves read-header-timeout out",
			},
			listenerDefaultsItem + ".read-timeout": {
				Origins:     config.OriginPrimary | config.OriginEnv,
				Description: "the read timeout a listener takes when its entry leaves read-timeout out",
			},
			listenerDefaultsItem + ".write-timeout": {
				Origins:     config.OriginPrimary | config.OriginEnv,
				Description: "the write timeout a listener takes when its entry leaves write-timeout out",
			},
			listenerDefaultsItem + ".idle-timeout": {
				Origins:     config.OriginPrimary | config.OriginEnv,
				Description: "the idle timeout a listener takes when its entry leaves idle-timeout out",
			},
			listenerDefaultsItem + ".drain-timeout": {
				Origins:     config.OriginPrimary | config.OriginEnv,
				Description: "the drain timeout a listener takes when its entry leaves drain-timeout out",
			},
			endpointDefaultsItem + ".max-body-bytes": {
				Origins:     config.OriginPrimary | config.OriginEnv,
				Description: "the max-body-bytes limit an endpoint takes when its entry leaves max-body-bytes out",
			},
			trustedProxiesItem: {
				Origins:     config.OriginPrimary,
				Description: "the networks in front of this deployment, whose forwarded-address headers every endpoint inherits unless it writes its own",
			},
			remoteIPHeadersItem: {
				Origins:     config.OriginPrimary,
				Description: "the forwarded-address headers a trusted proxy writes, inherited by every endpoint unless it writes its own",
			},
		},
	}
}

// listenerSettings is one listener's configuration, validated and completed: every optional item carries a number, 0 meaning switched off. The header timeout and the drain timeout never arrive as 0: an explicit 0 for either is refused before any of this is built.
type listenerSettings struct {
	name       string
	address    string
	inherited  bool
	descriptor int

	readHeaderTimeout time.Duration
	readTimeout       time.Duration
	writeTimeout      time.Duration
	idleTimeout       time.Duration
	drainTimeout      time.Duration

	tlsCertFile string
	tlsKeyFile  string
}

func (s listenerSettings) tls() bool { return s.tlsCertFile != "" || s.tlsKeyFile != "" }

type endpointSettings struct {
	name         string
	listenerName string

	prefixes []string

	maxBodyBytes int64

	requestEncodings    []string
	maxDecodedBodyBytes int64

	trustedProxies  []string
	remoteIPHeaders []string
}

// resolve validates the configuration and fills in the optional items, returning the listeners and endpoints in name order, fixed so a startup failure, a diagnostic line and the bind order do not depend on map iteration. Every endpoint's listener reference is checked here against the listeners the same configuration declared.
func (c moduleConfig) resolve() ([]listenerSettings, []endpointSettings, error) {
	if err := c.ListenerDefaults.validate(); err != nil {
		return nil, nil, err
	}
	if err := c.EndpointDefaults.validate(); err != nil {
		return nil, nil, err
	}
	if err := validateTrustedProxies(configNamespace+"."+trustedProxiesItem, c.TrustedProxies); err != nil {
		return nil, nil, err
	}

	listeners := make([]listenerSettings, 0, len(c.Listeners))
	listenerNames := make(map[string]struct{}, len(c.Listeners))
	for _, name := range slices.Sorted(maps.Keys(c.Listeners)) {
		resolved, err := c.Listeners[name].resolve(name, c.ListenerDefaults)
		if err != nil {
			return nil, nil, err
		}
		listeners = append(listeners, resolved)
		listenerNames[name] = struct{}{}
	}
	if err := checkInheritedSockets(listeners); err != nil {
		return nil, nil, err
	}

	endpoints := make([]endpointSettings, 0, len(c.Endpoints))
	for _, name := range slices.Sorted(maps.Keys(c.Endpoints)) {
		resolved, err := c.Endpoints[name].resolve(name, listenerNames,
			slices.Sorted(maps.Keys(c.Listeners)), c.TrustedProxies, c.RemoteIPHeaders,
			c.EndpointDefaults)
		if err != nil {
			return nil, nil, err
		}
		endpoints = append(endpoints, resolved)
	}
	// One prefix belongs to one endpoint on a listener. The check is across entries, so it cannot live in either single-entry resolve, and it sees the defaulted claims: two endpoints that both omitted prefixes both claim "/" and are refused here.
	if err := checkClaims(endpoints); err != nil {
		return nil, nil, err
	}
	return listeners, endpoints, nil
}

func checkInheritedSockets(listeners []listenerSettings) error {
	owners := make(map[int]string, len(listeners))
	for _, s := range listeners {
		if !s.inherited {
			continue
		}
		if first, taken := owners[s.descriptor]; taken {
			return fmt.Errorf(
				"%w: the listeners %q and %q both name the descriptor %d. One listener carries "+
					"one socket, so two listeners cannot inherit the same descriptor: write a "+
					"different %s<n> under %s.%s.<name>.address",
				ErrInvalidConfig, first, s.name, s.descriptor, inheritedAddressPrefix,
				configNamespace, listenersItem)
		}
		owners[s.descriptor] = s.name
	}
	return nil
}

func parseInheritedAddress(address string) (int, bool, error) {
	if !strings.HasPrefix(address, inheritedAddressPrefix) {
		return 0, false, nil
	}
	digits := address[len(inheritedAddressPrefix):]
	if digits == "" {
		return 0, true, fmt.Errorf("nothing follows %s", inheritedAddressPrefix)
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, true, fmt.Errorf("%q is not an unsigned decimal number", digits)
		}
	}
	// Parse as a 32-bit C int: a wider value truncates to another descriptor and slips past the duplicate check.
	fd, err := strconv.ParseInt(digits, 10, 32)
	if err != nil || fd < 0 {
		return 0, true, fmt.Errorf("%q is out of range for a descriptor number", digits)
	}
	return int(fd), true, nil
}

func checkClaims(endpoints []endpointSettings) error {
	claimed := make(map[string]map[string]string, len(endpoints))
	for _, e := range endpoints {
		byPrefix := claimed[e.listenerName]
		if byPrefix == nil {
			byPrefix = make(map[string]string)
			claimed[e.listenerName] = byPrefix
		}
		for _, prefix := range e.prefixes {
			if previous, taken := byPrefix[prefix]; taken {
				// The example has to be a fix, so it depends on the prefix: "/" is what an endpoint that omits prefixes claims, so claiming "/api" moves it off the root; any other prefix is already written down, so the example moves one endpoint deeper.
				if prefix == "/" {
					return fmt.Errorf(
						"%w: listener %q: the endpoints %q and %q both claim the path prefix %q. "+
							"A listener selects the endpoint by the longest prefix a request falls "+
							"under, so one prefix belongs to one endpoint. Give every endpoint its own "+
							"prefixes, for example write %s.%s.%s.prefixes: [\"/api\"]; an endpoint that "+
							"omits prefixes claims \"/\", so at most one endpoint on a listener may omit it",
						ErrClaimConflict, e.listenerName, previous, e.name, prefix,
						configNamespace, endpointsItem, e.name)
				}
				return fmt.Errorf(
					"%w: listener %q: the endpoints %q and %q both claim the path prefix %q. "+
						"A listener selects the endpoint by the longest prefix a request falls "+
						"under, so one prefix belongs to one endpoint. Give every endpoint its own "+
						"prefixes: write a different prefix on one of them, for example "+
						"%s.%s.%s.prefixes: [%q]",
					ErrClaimConflict, e.listenerName, previous, e.name, prefix,
					configNamespace, endpointsItem, e.name, prefix+"/b")
			}
			byPrefix[prefix] = e.name
		}
	}
	return nil
}

func (d listenerDefaults) validate() error {
	durations := [...]struct {
		key   string
		given *time.Duration
	}{
		{"read-header-timeout", d.ReadHeaderTimeout},
		{"read-timeout", d.ReadTimeout},
		{"write-timeout", d.WriteTimeout},
		{"idle-timeout", d.IdleTimeout},
		{"drain-timeout", d.DrainTimeout},
	}
	for _, item := range durations {
		if item.given == nil {
			continue
		}
		if *item.given < 0 {
			return fmt.Errorf(
				"%w: %s gives the value %s; 0 switches the bound off and a positive duration sets it",
				ErrInvalidConfig, defaultKeyPath(listenerDefaultsItem, item.key), *item.given)
		}
	}
	for _, item := range durations {
		if item.given == nil || *item.given != 0 {
			continue
		}
		reason := unswitchableBoundReason(item.key)
		if reason == "" {
			continue
		}
		key := defaultKeyPath(listenerDefaultsItem, item.key)
		return fmt.Errorf(
			"%w: %s gives the value %s, and it is one of the two bounds that have to stay on: %s. "+
				"Give %s a positive duration",
			ErrInvalidConfig, key, *item.given, reason, key)
	}
	return nil
}

func (d endpointDefaults) validate() error {
	if d.MaxBodyBytes == nil || *d.MaxBodyBytes >= 0 {
		return nil
	}
	return fmt.Errorf(
		"%w: %s gives the value %d; 0 removes the limit and a positive number sets it",
		ErrInvalidConfig, defaultKeyPath(endpointDefaultsItem, "max-body-bytes"), *d.MaxBodyBytes)
}

func defaultKeyPath(group, member string) string {
	return configNamespace + "." + group + "." + member
}

func unswitchableBoundReason(key string) string {
	switch key {
	case "read-header-timeout":
		return "without it a client that sends its headers one byte at a time holds a " +
			"connection open indefinitely, and the listener goes on reporting that " +
			"it accepts requests while the connections pile up"
	case "drain-timeout":
		return "without it the shutdown waits for ever on an in-flight request that cannot " +
			"finish: the context Stop and Close receive has its cancellation " +
			"stripped and the registry imposes no shutdown timeout of its own, so a " +
			"host blocked in Run is left with nothing to interrupt it with"
	}
	return ""
}

func (l listenerConfig) resolve(name string, defaults listenerDefaults) (listenerSettings, error) {
	readHeaderDefault := valueOrDefault(defaults.ReadHeaderTimeout, defaultReadHeaderTimeout)
	readDefault := valueOrDefault(defaults.ReadTimeout, defaultReadTimeout)
	writeDefault := valueOrDefault(defaults.WriteTimeout, defaultWriteTimeout)
	idleDefault := valueOrDefault(defaults.IdleTimeout, defaultIdleTimeout)
	drainDefault := valueOrDefault(defaults.DrainTimeout, defaultDrainTimeout)
	if len(l.Unknown) > 0 {
		unknown := slices.Sorted(maps.Keys(l.Unknown))
		return listenerSettings{}, fmt.Errorf(
			"%w: listener %q gives %s, which %s not among the keys a listener takes: %s. "+
				"Correct the spelling under %s.%s.%s",
			ErrInvalidConfig, name, quotedList(unknown), pluralVerb(len(unknown)),
			quotedList(listenerKeys()), configNamespace, listenersItem, name)
	}
	if l.Address == "" {
		return listenerSettings{}, fmt.Errorf(
			"%w: listener %q gives no address to listen on. Write %s.%s.%s.address, "+
				"for example \":8080\"", ErrInvalidConfig, name, configNamespace, listenersItem, name)
	}
	descriptor, inherited, err := parseInheritedAddress(l.Address)
	if err != nil {
		return listenerSettings{}, fmt.Errorf(
			"%w: listener %q gives %s.%s.%s.address the value %q, which is not a usable "+
				"inherited-socket address (%v). Write %q followed by a descriptor number, for "+
				"example %q, or write a host:port address",
			ErrInvalidConfig, name, configNamespace, listenersItem, name, l.Address, err,
			inheritedAddressPrefix, inheritedAddressPrefix+"3")
	}
	if inherited && !inheritSupported {
		return listenerSettings{}, fmt.Errorf(
			"%w: listener %q gives %s.%s.%s.address the value %q, which names an inherited "+
				"listening socket, and inheriting a listening socket is offered on Unix only; "+
				"this process runs on %s. Write a host:port address on this platform",
			ErrInvalidConfig, name, configNamespace, listenersItem, name, l.Address, runtime.GOOS)
	}

	// A negative duration is not the same mistake as 0: 0 switches the item
	// off on purpose, while a negative one is a typo that net/http would
	// treat as an already-expired deadline and fail every request with.
	durations := [...]struct {
		key   string
		given *time.Duration
	}{
		{"read-header-timeout", l.ReadHeaderTimeout},
		{"read-timeout", l.ReadTimeout},
		{"write-timeout", l.WriteTimeout},
		{"idle-timeout", l.IdleTimeout},
		{"drain-timeout", l.DrainTimeout},
	}
	for _, d := range durations {
		if d.given != nil && *d.given < 0 {
			return listenerSettings{}, fmt.Errorf(
				"%w: listener %q gives %s the value %s; 0 switches the bound off and a "+
					"positive duration sets it", ErrInvalidConfig, name, d.key, *d.given)
		}
	}
	// Two of the durations refuse an explicit 0 rather than reading it as "switch this
	// bound off".
	cannotBeSwitchedOff := [...]struct {
		key       string
		given     *time.Duration
		effective time.Duration
	}{
		{"read-header-timeout", l.ReadHeaderTimeout, readHeaderDefault},
		{"drain-timeout", l.DrainTimeout, drainDefault},
	}
	for _, d := range cannotBeSwitchedOff {
		if d.given != nil && *d.given == 0 {
			return listenerSettings{}, fmt.Errorf(
				"%w: listener %q switches %s off with 0, and it is one of the two bounds "+
					"that have to stay on: %s. Give %s.%s.%s.%s a positive duration, or drop "+
					"the key to take %s, which is %s",
				ErrInvalidConfig, name, d.key, unswitchableBoundReason(d.key),
				configNamespace, listenersItem, name, d.key,
				defaultKeyPath(listenerDefaultsItem, d.key), d.effective)
		}
	}
	if (l.TLSCertFile == "") != (l.TLSKeyFile == "") {
		return listenerSettings{}, fmt.Errorf(
			"%w: listener %q gives only one of tls-cert-file and tls-key-file. Give both to "+
				"serve over TLS, or neither to serve plain HTTP", ErrInvalidConfig, name)
	}

	return listenerSettings{
		name:              name,
		address:           l.Address,
		inherited:         inherited,
		descriptor:        descriptor,
		readHeaderTimeout: valueOrDefault(l.ReadHeaderTimeout, readHeaderDefault),
		readTimeout:       valueOrDefault(l.ReadTimeout, readDefault),
		writeTimeout:      valueOrDefault(l.WriteTimeout, writeDefault),
		idleTimeout:       valueOrDefault(l.IdleTimeout, idleDefault),
		drainTimeout:      valueOrDefault(l.DrainTimeout, drainDefault),
		tlsCertFile:       l.TLSCertFile,
		tlsKeyFile:        l.TLSKeyFile,
	}, nil
}

func (e endpointConfig) resolve(name string, listeners map[string]struct{}, listenerNames []string,
	moduleTrustedProxies, moduleRemoteIPHeaders []string, defaults endpointDefaults,
) (endpointSettings, error) {
	defaultMax := valueOrDefault(defaults.MaxBodyBytes, defaultMaxBodyBytes)
	maxBodyBytes := valueOrDefault(e.MaxBodyBytes, defaultMax)
	if name == reservedEndpointName {
		return endpointSettings{}, fmt.Errorf(
			"%w: endpoint %q carries a name this module reserves: a list of endpoint names "+
				"elsewhere writes it to mean every declared endpoint, so no endpoint can be "+
				"called that. Rename the entry %q under %s.%s",
			ErrInvalidConfig, name, name, configNamespace, endpointsItem)
	}
	if len(e.Unknown) > 0 {
		unknown := slices.Sorted(maps.Keys(e.Unknown))
		return endpointSettings{}, fmt.Errorf(
			"%w: endpoint %q gives %s, which %s not among the keys an endpoint takes: %s. "+
				"Correct the spelling under %s.%s.%s",
			ErrInvalidConfig, name, quotedList(unknown), pluralVerb(len(unknown)),
			quotedList(endpointKeys()), configNamespace, endpointsItem, name)
	}
	if e.Listener == "" {
		return endpointSettings{}, fmt.Errorf(
			"%w: endpoint %q names no listener to hang on. Write %s.%s.%s.listener, one of "+
				"the names under %s.%s", ErrInvalidConfig, name, configNamespace, endpointsItem,
			name, configNamespace, listenersItem)
	}
	if _, ok := listeners[e.Listener]; !ok {
		return endpointSettings{}, fmt.Errorf(
			"%w: endpoint %q hangs on the listener %q, which %s.%s does not declare. The "+
				"listeners this configuration declares are %s. Either point the endpoint at one "+
				"of them or add %q under %s.%s",
			ErrUnknownListener, name, e.Listener, configNamespace, listenersItem,
			declaredListeners(listenerNames), e.Listener, configNamespace, listenersItem)
	}
	if e.MaxBodyBytes != nil && *e.MaxBodyBytes < 0 {
		return endpointSettings{}, fmt.Errorf(
			"%w: endpoint %q gives max-body-bytes the value %d; 0 removes the limit and a "+
				"positive number sets it", ErrInvalidConfig, name, *e.MaxBodyBytes)
	}
	requestEncodings, maxDecodedBodyBytes, err := e.requestDecoding(name)
	if err != nil {
		return endpointSettings{}, err
	}
	if len(requestEncodings) > 0 && maxBodyBytes <= 0 {
		rawKey := fmt.Sprintf("%s.%s.%s.max-body-bytes", configNamespace, endpointsItem, name)
		encodingsKey := fmt.Sprintf("%s.%s.%s.request-encodings", configNamespace, endpointsItem, name)
		if e.MaxBodyBytes == nil {
			return endpointSettings{}, fmt.Errorf(
				"%w: endpoint %q leaves %s out and %s gives the value 0 while %s lists %s; a "+
					"request decoding endpoint needs a positive raw byte limit. Give %s a positive "+
					"number, or drop %s",
				ErrInvalidConfig, name, rawKey, defaultKeyPath(endpointDefaultsItem, "max-body-bytes"),
				encodingsKey, quotedList(e.RequestEncodings), rawKey, encodingsKey)
		}
		return endpointSettings{}, fmt.Errorf(
			"%w: endpoint %q gives %s the value 0 while %s lists %s; a request decoding endpoint "+
				"needs a positive raw byte limit. Give %s a positive number, or drop %s",
			ErrInvalidConfig, name, rawKey, encodingsKey, quotedList(e.RequestEncodings),
			rawKey, encodingsKey)
	}
	// The trusted proxy networks are validated here rather than only being handed to gin, so a mistyped one names the endpoint and the key it was written under instead of surfacing as gin's parse error from inside the engine.
	for i, network := range e.TrustedProxies {
		if validTrustedProxy(network) {
			continue
		}
		return endpointSettings{}, fmt.Errorf(
			"%w: endpoint %q gives trusted-proxies[%d] the value %q, which is neither an IP "+
				"address nor a CIDR block. Write each entry as an address or a block, for example "+
				"\"10.0.0.0/8\"; an explicit [] trusts no proxy, and dropping the key inherits "+
				"%s.%s",
			ErrInvalidConfig, name, i, network, configNamespace, trustedProxiesItem)
	}

	prefixes, err := e.claimPrefixes(name)
	if err != nil {
		return endpointSettings{}, err
	}

	trustedProxies := e.TrustedProxies
	if trustedProxies == nil {
		trustedProxies = moduleTrustedProxies
	}
	remoteIPHeaders := e.RemoteIPHeaders
	if remoteIPHeaders == nil {
		remoteIPHeaders = moduleRemoteIPHeaders
	}

	return endpointSettings{
		name:                name,
		listenerName:        e.Listener,
		prefixes:            prefixes,
		maxBodyBytes:        maxBodyBytes,
		requestEncodings:    requestEncodings,
		maxDecodedBodyBytes: maxDecodedBodyBytes,
		trustedProxies:      trustedProxies,
		remoteIPHeaders:     remoteIPHeaders,
	}, nil
}

func (e endpointConfig) requestDecoding(name string) ([]string, int64, error) {
	base := fmt.Sprintf("%s.%s.%s", configNamespace, endpointsItem, name)
	encodingsKey := base + ".request-encodings"
	boundKey := base + ".max-decoded-body-bytes"

	if len(e.RequestEncodings) == 0 {
		if e.MaxDecodedBodyBytes != nil {
			return nil, 0, fmt.Errorf(
				"%w: endpoint %q gives %s the value %d while request-encodings names no coding; "+
					"a decoded-size bound with nothing to decode governs nothing. Drop the key or "+
					"list the codings under %s",
				ErrInvalidConfig, name, boundKey, *e.MaxDecodedBodyBytes, encodingsKey)
		}
		return nil, 0, nil
	}

	seen := make(map[string]int, len(e.RequestEncodings))
	for i, coding := range e.RequestEncodings {
		if coding != "gzip" && coding != "deflate" {
			return nil, 0, fmt.Errorf(
				"%w: endpoint %q gives %s[%d] the value %q, which is not one of the two content "+
					"codings this module decodes: \"gzip\" and \"deflate\", written exactly in lower "+
					"case. Write one of those, or drop the key to accept no compressed request body",
				ErrInvalidConfig, name, encodingsKey, i, coding)
		}
		if previous, duplicate := seen[coding]; duplicate {
			return nil, 0, fmt.Errorf(
				"%w: endpoint %q gives %s[%d] the value %q, which repeats the coding at index %d: "+
					"indices %d and %d carry the same coding, and request-encodings lists each "+
					"coding once",
				ErrInvalidConfig, name, encodingsKey, i, coding, previous, previous, i)
		}
		seen[coding] = i
	}

	if e.MaxDecodedBodyBytes == nil {
		return nil, 0, fmt.Errorf(
			"%w: endpoint %q lists request-encodings %s without giving %s; a listed coding needs "+
				"a positive bound on the decoded bytes",
			ErrInvalidConfig, name, quotedList(e.RequestEncodings), boundKey)
	}
	if *e.MaxDecodedBodyBytes <= 0 {
		return nil, 0, fmt.Errorf(
			"%w: endpoint %q gives %s the value %d; a listed coding needs a positive bound on the "+
				"decoded bytes",
			ErrInvalidConfig, name, boundKey, *e.MaxDecodedBodyBytes)
	}
	return e.RequestEncodings, *e.MaxDecodedBodyBytes, nil
}

func validateTrustedProxies(key string, networks []string) error {
	for i, network := range networks {
		if validTrustedProxy(network) {
			continue
		}
		return fmt.Errorf(
			"%w: %s[%d] gives the value %q, which is neither an IP address nor a CIDR block. "+
				"Write each entry as an address or a block, for example \"10.0.0.0/8\", or drop "+
				"the key to trust no proxy",
			ErrInvalidConfig, key, i, network)
	}
	return nil
}

func (e endpointConfig) claimPrefixes(name string) ([]string, error) {
	prefixes := e.Prefixes
	if prefixes == nil {
		return []string{"/"}, nil
	}
	if len(prefixes) == 0 {
		return nil, fmt.Errorf(
			"%w: endpoint %q gives %s.%s.%s.prefixes the value [], which claims no path at all, "+
				"so the endpoint would receive no request. Give it at least one prefix, or drop "+
				"the key to claim \"/\"",
			ErrInvalidConfig, name, configNamespace, endpointsItem, name)
	}
	seen := make(map[string]int, len(prefixes))
	for i, prefix := range prefixes {
		key := fmt.Sprintf("%s.%s.%s.prefixes[%d]", configNamespace, endpointsItem, name, i)
		if reason := prefixSummary(prefix); reason != "" {
			return nil, fmt.Errorf(
				"%w: endpoint %q gives %s the value %q, which is not a usable path prefix: %s. "+
					"A prefix begins with \"/\" and holds literal segments only: no trailing \"/\" "+
					"unless it is \"/\" itself, no empty, \".\" or \"..\" segment, no segment "+
					"beginning with \":\" or \"*\", and no %%, ?, #, whitespace or control character. "+
					"Requests are matched after decoding, so a prefix carrying \"%%\" would never match",
				ErrInvalidConfig, name, key, prefix, reason)
		}
		if previous, duplicate := seen[prefix]; duplicate {
			return nil, fmt.Errorf(
				"%w: endpoint %q gives %s the value %q, which the list already claims at index %d. "+
					"Drop one of the two", ErrInvalidConfig, name, key, prefix, previous)
		}
		seen[prefix] = i
	}
	for i, prefix := range prefixes {
		if prefix == "/" {
			continue
		}
		for j, other := range prefixes {
			if i == j || other == "/" || other == prefix {
				continue
			}
			if fallsUnder(other, prefix) {
				return nil, fmt.Errorf(
					"%w: endpoint %q gives %s the value %q, which already lies under the claimed "+
						"prefix %q, so the longer claim changes nothing. Claim the shorter prefix "+
						"alone, or replace it with the longer one",
					ErrInvalidConfig, name,
					fmt.Sprintf("%s.%s.%s.prefixes[%d]", configNamespace, endpointsItem, name, j),
					other, prefix)
			}
		}
	}
	return prefixes, nil
}

// prefixSummary describes the first rule a claim prefix breaks, or returns "" when it is usable. The rules keep the claim literal: dispatch compares it with the decoded request path at segment boundaries and treats ":" and "*" as literals, so a non-literal segment would silently never match.
func prefixSummary(prefix string) string {
	switch {
	case prefix == "":
		return "it is empty"
	case prefix[0] != '/':
		return "it does not begin with \"/\""
	}
	if prefix == "/" {
		return ""
	}
	if strings.HasSuffix(prefix, "/") {
		return "it ends with \"/\", so it would never match a request for the path without it"
	}
	for _, segment := range strings.Split(prefix[1:], "/") {
		switch {
		case segment == "":
			return "it has an empty segment"
		case segment == "." || segment == "..":
			return fmt.Sprintf("it has the reserved segment %q", segment)
		case strings.HasPrefix(segment, ":") || strings.HasPrefix(segment, "*"):
			return fmt.Sprintf("it has the dynamic segment %q, and a claim holds literal "+
				"segments only", segment)
		}
	}
	if found := strings.ContainsAny(prefix, "%?#"); found {
		return "it contains \"%\", \"?\" or \"#\""
	}
	for _, r := range prefix {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "it contains whitespace or a control character"
		}
	}
	return ""
}

func declaredListeners(names []string) string {
	if len(names) == 0 {
		return "none: the configuration declares no listener at all"
	}
	return quotedList(names)
}

func validTrustedProxy(network string) bool {
	if _, _, err := net.ParseCIDR(network); err == nil {
		return true
	}
	return net.ParseIP(network) != nil
}

func listenerKeys() []string {
	return keysOf[listenerConfig]()
}

func endpointKeys() []string {
	return keysOf[endpointConfig]()
}

func keysOf[T any]() []string {
	t := reflect.TypeFor[T]()
	keys := make([]string, 0, t.NumField())
	for i := range t.NumField() {
		key, _, _ := strings.Cut(t.Field(i).Tag.Get("config"), ",")
		if key != "" {
			keys = append(keys, key)
		}
	}
	return keys
}

func quotedList(names []string) string {
	quoted := make([]string, 0, len(names))
	for _, name := range names {
		quoted = append(quoted, strconv.Quote(name))
	}
	return strings.Join(quoted, ", ")
}

func pluralVerb(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// valueOrDefault reads an optional item in its three states: absent takes the default, an explicit 0 switches the item off, and any other value is taken as given. The two items that cannot be switched off never reach it with a 0.
func valueOrDefault[T any](given *T, def T) T {
	if given == nil {
		return def
	}
	return *given
}

func pointerTo[T any](value T) *T { return &value }
