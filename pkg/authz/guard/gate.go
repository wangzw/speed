package guard

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/authz/internal/translation"
)

type routeKey struct{ method, path string }

type gate struct {
	mu       sync.Mutex
	reqs     map[routeKey]authz.Permission
	open     map[routeKey]bool
	declared map[routeKey]map[authz.Permission]struct{}
	catalog  authz.Catalog
}

var _ authz.Gate = (*gate)(nil)

func newGate(catalog authz.Catalog) *gate {
	return &gate{
		reqs:     map[routeKey]authz.Permission{},
		open:     map[routeKey]bool{},
		declared: map[routeKey]map[authz.Permission]struct{}{},
		catalog:  catalog,
	}
}

func (g *gate) Require(method, path string, perm authz.Permission) {
	g.mu.Lock()
	defer g.mu.Unlock()
	k := routeKey{method, path}
	g.reqs[k] = perm
	if g.declared[k] == nil {
		g.declared[k] = map[authz.Permission]struct{}{}
	}
	g.declared[k][perm] = struct{}{}
}

func (g *gate) Open(method, path string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.open[routeKey{method, path}] = true
}

func (g *gate) Covered(method, path string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	k := routeKey{method, path}
	if _, ok := g.reqs[k]; ok {
		return true
	}
	return g.open[k]
}

func (g *gate) requirement(method, path string) (authz.Permission, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	p, ok := g.reqs[routeKey{method, path}]
	return p, ok
}

func (g *gate) isOpen(method, path string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.open[routeKey{method, path}]
}

func (g *gate) verify() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, k := range g.declaredKeys() {
		if err := g.verifyKey(k); err != nil {
			return err
		}
	}
	return nil
}

// declaredKeys returns every (method, path) carrying a declaration, in method
// then path order.
func (g *gate) declaredKeys() []routeKey {
	keys := make([]routeKey, 0, len(g.reqs)+len(g.open))
	seen := make(map[routeKey]bool, len(g.reqs)+len(g.open))
	for k := range g.reqs {
		seen[k] = true
		keys = append(keys, k)
	}
	for k := range g.open {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, func(a, b routeKey) int {
		if c := strings.Compare(a.method, b.method); c != 0 {
			return c
		}
		return strings.Compare(a.path, b.path)
	})
	return keys
}

// verifyKey returns the startup error for k, or nil.
func (g *gate) verifyKey(k routeKey) error {
	perms := make([]authz.Permission, 0, len(g.declared[k]))
	for p := range g.declared[k] {
		perms = append(perms, p)
	}
	slices.Sort(perms)

	outcomes := make([]string, 0, len(perms)+1)
	if g.open[k] {
		outcomes = append(outcomes, "open")
	}
	for _, p := range perms {
		outcomes = append(outcomes, fmt.Sprintf("%q", p))
	}
	if len(outcomes) > 1 {
		return fmt.Errorf("%w: %s %s carries conflicting declarations: %s",
			authz.ErrUnknownPermission, k.method, k.path, strings.Join(outcomes, " and "))
	}

	for _, p := range perms {
		if !g.catalog.Has(p) {
			return fmt.Errorf("%w: %s %s wants %q", authz.ErrUnknownPermission, k.method, k.path, p)
		}
		if _, _, ok := translation.Lookup(p); !ok {
			return fmt.Errorf("%w: %s %s wants %q, which the translation cannot express",
				authz.ErrUnknownPermission, k.method, k.path, p)
		}
	}
	return nil
}
