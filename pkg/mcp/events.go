package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	nethttp "net/http"
	"slices"
	"strings"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/mcp/events"
	"github.com/vislake/speed/pkg/mcp/manifest"
	"github.com/vislake/speed/pkg/tenant"
)

type eventType struct {
	declared  events.Type
	arguments *jsonschema.Resolved
	guard     *tool
	// check is the guard bound to the assembly; an error decides nothing.
	check  func(ctx context.Context, r *nethttp.Request, arguments json.RawMessage) (verdict, error)
	source events.Source
}

var _ events.Registry = (*product)(nil)

// declaredEvent is one enabled event type with the module that declared it.
type declaredEvent struct {
	module string
	kind   *eventType
}

// eventRegistry holds the declared event types and the sources registered for
// them between this module's Init and Start.
type eventRegistry struct {
	mu       sync.Mutex
	open     bool
	closed   bool
	declared []*declaredEvent
	byName   map[string]*declaredEvent
	sources  map[string]events.Source
}

// Register attaches the source of the declared event type name. It refuses a
// nil source, an undeclared name, a name registered before, a call before Init
// has validated the declarations, and a call from Start on.
func (p *product) Register(name string, source events.Source) error {
	return p.registry.register(name, source)
}

func (r *eventRegistry) register(name string, source events.Source) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.open {
		return fmt.Errorf("%w: a source for the event type %q was registered before mcp's Init "+
			"validated the declarations", ErrInvalidEventType, name)
	}
	if r.closed {
		return fmt.Errorf("%w: a source for the event type %q was registered after mcp's Start "+
			"began", ErrInvalidEventType, name)
	}
	if source == nil {
		return fmt.Errorf("%w: a nil source was registered for the event type %q",
			ErrInvalidEventType, name)
	}
	if _, declared := r.byName[name]; !declared {
		return fmt.Errorf("%w: a source was registered for the event type %q, which no enabled "+
			"module declares", ErrInvalidEventType, name)
	}
	if _, taken := r.sources[name]; taken {
		return fmt.Errorf("%w: the event type %q already has a source", ErrInvalidEventType, name)
	}
	r.sources[name] = source
	return nil
}

func (r *eventRegistry) stopRegistration() {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
}

// collectEventTypes validates the enabled event type declarations and opens the
// registry for the sources registered during the rest of Init.
func (p *product) collectEventTypes(reg *core.Registry, router speedhttp.Router,
	dispatcher speedhttp.Dispatcher, addresser tenant.Addresser, names tenant.NameResolver,
) error {
	endpointTenancy, err := optionalEndpointTenancy(reg)
	if err != nil {
		return err
	}
	catalog, err := optionalCatalog(reg)
	if err != nil {
		return err
	}
	specs, declaredEndpoints, tenantResolving := enabledSpecsAndEndpoints(reg, router,
		endpointTenancy)
	options := manifest.Options{
		DeclaredEndpoints:        declaredEndpoints,
		TenantResolvingEndpoints: tenantResolving,
		CheckEndpoint: func(endpoint string) error {
			_, endpointErr := router.Endpoint(endpoint)
			return endpointErr
		},
	}

	var declared []*declaredEvent
	byName := make(map[string]*declaredEvent)
	for _, resource := range core.Resources[events.Type](reg) {
		if !enabledDeclarer(reg, resource.Module) {
			continue
		}
		name := resource.Value.Name
		if name == "" {
			return fmt.Errorf("%w: module %q declares the event type %q with an empty name",
				ErrInvalidEventType, resource.Module, name)
		}
		if existing, duplicate := byName[name]; duplicate {
			return fmt.Errorf("%w: module %q declares the event type %q, which module %q "+
				"already declares", ErrInvalidEventType, resource.Module, name, existing.module)
		}
		kind, err := validateEventType(resource.Module, resource.Value, specs, options)
		if err != nil {
			return err
		}
		kind.guard.catalog = catalog
		kind.check = kind.guard.makeGuard(kind.declared.Name, dispatcher, addresser, names)
		entry := &declaredEvent{module: resource.Module, kind: kind}
		declared = append(declared, entry)
		byName[name] = entry
	}
	slices.SortFunc(declared, func(a, b *declaredEvent) int {
		return strings.Compare(a.kind.declared.Name, b.kind.declared.Name)
	})
	for _, entry := range declared {
		for _, serverName := range eventServers(entry.kind.declared) {
			if _, configured := p.servers[serverName]; configured {
				continue
			}
			p.logger.Info("mcp: an event type names a server the configuration does not define",
				"module", entry.module, "event", entry.kind.declared.Name, "server", serverName)
		}
	}

	p.registry.mu.Lock()
	p.registry.declared = declared
	p.registry.byName = byName
	p.registry.sources = make(map[string]events.Source, len(declared))
	p.registry.open = true
	p.registry.mu.Unlock()
	return nil
}

func validateEventType(module string, in events.Type, specs []core.Resource[speedhttp.Spec],
	options manifest.Options,
) (*eventType, error) {
	if strings.TrimSpace(in.Description) == "" {
		return nil, fmt.Errorf("%w: module %q declares the event type %q with no description",
			ErrInvalidEventType, module, in.Name)
	}
	argumentsSchema, err := parseObjectSchema(in.Arguments)
	if err != nil {
		return nil, fmt.Errorf("%w: module %q declares the event type %q, and its Arguments is "+
			"not a JSON Schema of type object: %w", ErrInvalidEventType, module, in.Name, err)
	}
	arguments, err := argumentsSchema.Resolve(&jsonschema.ResolveOptions{ValidateDefaults: true})
	if err != nil {
		return nil, fmt.Errorf("%w: module %q declares the event type %q, and its Arguments "+
			"cannot be resolved: %w", ErrInvalidEventType, module, in.Name, err)
	}
	if !objectSchema(argumentsSchema) {
		return nil, fmt.Errorf("%w: module %q declares the event type %q, and the root type of "+
			"its Arguments is not object", ErrInvalidEventType, module, in.Name)
	}
	if hasHeaderAnnotation(argumentsSchema, make(map[*jsonschema.Schema]bool)) {
		return nil, fmt.Errorf("%w: module %q declares the event type %q, and its Arguments "+
			"carries an x-mcp-header annotation, which this module does not check",
			ErrInvalidEventType, module, in.Name)
	}
	payloadSchema, err := parseObjectSchema(in.Payload)
	if err != nil {
		return nil, fmt.Errorf("%w: module %q declares the event type %q, and its Payload is "+
			"not a JSON Schema of type object: %w", ErrInvalidEventType, module, in.Name, err)
	}
	if _, resolveErr := payloadSchema.Resolve(&jsonschema.ResolveOptions{ValidateDefaults: true}); resolveErr != nil {
		return nil, fmt.Errorf("%w: module %q declares the event type %q, and its Payload "+
			"cannot be resolved: %w", ErrInvalidEventType, module, in.Name, resolveErr)
	}
	if !objectSchema(payloadSchema) {
		return nil, fmt.Errorf("%w: module %q declares the event type %q, and the root type of "+
			"its Payload is not object", ErrInvalidEventType, module, in.Name)
	}
	if strings.TrimSpace(in.Guard) == "" {
		return nil, fmt.Errorf("%w: module %q declares the event type %q with no guard",
			ErrInvalidEventType, module, in.Name)
	}
	built, err := manifest.BuildOperation(specs, in.Guard, options)
	if err != nil {
		return nil, fmt.Errorf("%w: module %q declares the event type %q with the guard %q, "+
			"which cannot be replayed: %w", ErrInvalidEventType, module, in.Name, in.Guard, err)
	}
	if built.Method != "GET" {
		return nil, fmt.Errorf("%w: module %q declares the event type %q with the guard %q, "+
			"which is a %s operation and not a GET", ErrInvalidEventType, module, in.Name,
			in.Guard, built.Method)
	}
	if built.SuccessMediaType != jsonMediaType {
		answer := "answers without a body"
		if built.SuccessMediaType != "" {
			answer = fmt.Sprintf("answers %s", built.SuccessMediaType)
		}
		return nil, fmt.Errorf("%w: module %q declares the event type %q with the guard %q, "+
			"which %s and not %s", ErrInvalidEventType, module, in.Name, in.Guard, answer,
			jsonMediaType)
	}
	properties := objectProperties(argumentsSchema)
	for _, required := range requiredParameters(built.Definition) {
		if properties[required] {
			continue
		}
		return nil, fmt.Errorf("%w: module %q declares the event type %q with the guard %q, "+
			"whose required parameter %q is neither the tenant path parameter nor a property "+
			"of Arguments", ErrInvalidEventType, module, in.Name, in.Guard, required)
	}
	return &eventType{
		declared:  in,
		arguments: arguments,
		guard:     runtimeTool(built),
	}, nil
}

func parseObjectSchema(raw json.RawMessage) (*jsonschema.Schema, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("it is empty")
	}
	if trimmed[0] != '{' {
		return nil, errors.New("a schema of type object is a JSON object")
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(trimmed, &schema); err != nil {
		return nil, err
	}
	return &schema, nil
}

func objectSchema(root *jsonschema.Schema) bool {
	return root != nil && root.Ref == "" && root.Type == "object"
}

func objectProperties(root *jsonschema.Schema) map[string]bool {
	properties := make(map[string]bool)
	if root == nil {
		return properties
	}
	for name := range root.Properties {
		properties[name] = true
	}
	return properties
}

func hasHeaderAnnotation(schema *jsonschema.Schema, seen map[*jsonschema.Schema]bool) bool {
	if schema == nil || seen[schema] {
		return false
	}
	seen[schema] = true
	if _, annotated := schema.Extra["x-mcp-header"]; annotated {
		return true
	}
	children := []*jsonschema.Schema{
		schema.Items, schema.AdditionalItems, schema.Contains, schema.UnevaluatedItems,
		schema.AdditionalProperties, schema.PropertyNames, schema.UnevaluatedProperties,
		schema.Not, schema.If, schema.Then, schema.Else, schema.ContentSchema,
	}
	children = append(children, schema.PrefixItems...)
	children = append(children, schema.ItemsArray...)
	children = append(children, schema.AllOf...)
	children = append(children, schema.AnyOf...)
	children = append(children, schema.OneOf...)
	for _, def := range schema.Defs {
		children = append(children, def)
	}
	for _, def := range schema.Definitions {
		children = append(children, def)
	}
	for _, property := range schema.Properties {
		children = append(children, property)
	}
	for _, property := range schema.PatternProperties {
		children = append(children, property)
	}
	for _, child := range schema.DependentSchemas {
		children = append(children, child)
	}
	for _, child := range schema.DependencySchemas {
		children = append(children, child)
	}
	for _, child := range children {
		if hasHeaderAnnotation(child, seen) {
			return true
		}
	}
	return false
}

func requiredParameters(def *mcpsdk.Tool) []string {
	if def == nil {
		return nil
	}
	schema, ok := def.InputSchema.(map[string]any)
	if !ok {
		return nil
	}
	switch required := schema["required"].(type) {
	case []string:
		return required
	case []any:
		names := make([]string, 0, len(required))
		for _, value := range required {
			if name, ok := value.(string); ok {
				names = append(names, name)
			}
		}
		return names
	default:
		return nil
	}
}

// matchEventSources attaches the source each enabled declaration registered in
// Init, and fails with ErrInvalidEventType when a declaration has none.
func matchEventSources(p *product) error {
	p.registry.mu.Lock()
	defer p.registry.mu.Unlock()
	for _, entry := range p.registry.declared {
		name := entry.kind.declared.Name
		source, registered := p.registry.sources[name]
		if !registered {
			return fmt.Errorf("%w: module %q declares the event type %q, and no source was "+
				"registered for it", ErrInvalidEventType, entry.module, name)
		}
		entry.kind.source = source
	}
	return nil
}

// attachServerEvents places each declared event type on the configured servers
// it names, keeping each server's types in name order.
func attachServerEvents(p *product) {
	for _, s := range p.servers {
		s.events = nil
	}
	for _, entry := range p.registry.declared {
		for _, name := range eventServers(entry.kind.declared) {
			if s := p.servers[name]; s != nil {
				s.events = append(s.events, entry.kind)
			}
		}
	}
}

func eventServers(typ events.Type) []string {
	names := make([]string, 0, len(typ.Servers))
	seen := make(map[string]bool, len(typ.Servers))
	for _, name := range typ.Servers {
		if seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	return names
}

// filterServerEvents removes the event types whose tenant-addressed guard the
// offering cannot address, warning about each dropped group as the tools filter
// does.
func filterServerEvents(servers map[string]*server, logger *slog.Logger, offering manifest.Offering) {
	names := slices.Sorted(maps.Keys(servers))
	current := make([]manifest.Server, 0, len(names))
	originals := make(map[string]map[string]*eventType, len(names))
	for _, name := range names {
		s := servers[name]
		byName := make(map[string]*eventType, len(s.events))
		offered := make([]manifest.Tool, 0, len(s.events))
		for _, kind := range s.events {
			byName[kind.declared.Name] = kind
			offered = append(offered, manifest.Tool{
				Definition: &mcpsdk.Tool{Name: kind.declared.Name},
				Method:     kind.guard.target.method,
				Path:       kind.guard.target.path,
				PathParams: kind.guard.target.pathParams,
				Tenanted:   kind.guard.tenanted,
			})
		}
		originals[name] = byName
		current = append(current, manifest.Server{Name: name, Tools: offered})
	}
	kept, dropped := manifest.FilterForOffering(current, offering)
	for _, keptServer := range kept {
		s := servers[keptServer.Name]
		if s == nil {
			continue
		}
		byName := originals[keptServer.Name]
		next := make([]*eventType, 0, len(keptServer.Tools))
		for _, keptTool := range keptServer.Tools {
			if original := byName[keptTool.Definition.Name]; original != nil {
				next = append(next, original)
			}
		}
		s.events = next
	}
	for _, group := range dropped {
		logger.Warn("mcp: tenanted tools are not offered", "tools", group.Tools,
			"reason", group.Reason)
	}
}
