package token

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/vislake/speed/pkg/authn/internal/bearer"
)

const prefixPattern = `^[a-z][a-z0-9]*(_[a-z0-9]+)*_$`

var prefixRE = regexp.MustCompile(prefixPattern)

var _ bearer.Registrar = (*product)(nil)

// prefixPhase is where the bearer prefix registration table sits in the window
// Migrate opens and Start seals.
type prefixPhase uint8

const (
	prefixesShut prefixPhase = iota
	prefixesOpen
	prefixesSealed
)

// HandlePrefix registers h for prefix. It panics before Migrate opens the
// window, after Start seals it, on a duplicate, when prefix is a prefix of a
// registered one or the other way round, and on a prefix outside prefixPattern.
func (p *product) HandlePrefix(prefix string, h bearer.Handler) {
	p.prefixesMu.Lock()
	defer p.prefixesMu.Unlock()

	switch p.prefixesPhase {
	case prefixesShut:
		panic(fmt.Sprintf("%s: HandlePrefix(%q) was called before the bearer prefix registration window opened; "+
			"a module registers from its Init callback", ModuleName, prefix))
	case prefixesSealed:
		panic(fmt.Sprintf("%s: HandlePrefix(%q) was called after the bearer prefix registration window closed in Start",
			ModuleName, prefix))
	}

	if !prefixRE.MatchString(prefix) {
		panic(fmt.Sprintf("%s: HandlePrefix(%q) does not match the prefix pattern %s", ModuleName, prefix, prefixPattern))
	}
	if _, taken := p.prefixHandlers[prefix]; taken {
		panic(fmt.Sprintf("%s: HandlePrefix(%q) registered a prefix that is already registered", ModuleName, prefix))
	}
	for existing := range p.prefixHandlers {
		if strings.HasPrefix(prefix, existing) || strings.HasPrefix(existing, prefix) {
			panic(fmt.Sprintf("%s: HandlePrefix(%q) registered a prefix nested with %q", ModuleName, prefix, existing))
		}
	}
	if p.prefixHandlers == nil {
		p.prefixHandlers = make(map[string]bearer.Handler)
	}
	p.prefixHandlers[prefix] = h
}

// openPrefixes opens the bearer prefix registration window.
func (p *product) openPrefixes() {
	p.prefixesMu.Lock()
	defer p.prefixesMu.Unlock()
	p.prefixesPhase = prefixesOpen
}

// sealPrefixes freezes the bearer prefix registration table and publishes the
// read-only snapshot prefixHandler reads.
func (p *product) sealPrefixes() {
	p.prefixesMu.Lock()
	defer p.prefixesMu.Unlock()
	p.prefixesPhase = prefixesSealed
	table := make(map[string]bearer.Handler, len(p.prefixHandlers))
	for prefix, h := range p.prefixHandlers {
		table[prefix] = h
	}
	p.prefixes.Store(&table)
}

// prefixHandler returns the handler registered for the prefix credential starts
// with from the sealed snapshot. Registered prefixes never nest, so at most one
// handler matches.
func (p *product) prefixHandler(credential string) (bearer.Handler, bool) {
	table := p.prefixes.Load()
	if table == nil {
		return nil, false
	}
	for prefix, h := range *table {
		if strings.HasPrefix(credential, prefix) {
			return h, true
		}
	}
	return nil, false
}
