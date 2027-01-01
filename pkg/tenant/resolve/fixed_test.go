package resolve

import (
	nethttp "net/http"
	"testing"

	"github.com/vislake/speed/pkg/tenant"
)

type fixedExtractor struct{ name string }

func (e fixedExtractor) Extract(*nethttp.Request) (string, bool) { return e.name, true }

const fixedExtractorName = "fixed"

// TestAnExtractorThatReadsNoCarrierResolvesEveryRequestToItsTenant checks that a registered
// extractor that reads nothing off the request resolves every request to its tenant, a request
// that names another tenant on the roster included.
func TestAnExtractorThatReadsNoCarrierResolvesEveryRequestToItsTenant(t *testing.T) {
	p := &probe{extractors: map[string]tenant.Extractor{fixedExtractorName: fixedExtractor{name: "acme"}}}
	h := startHost(t, hostOptions{roster: standardRoster(), extractor: fixedExtractorName, register: p.register})

	named := []string{"", "platform"}
	for _, name := range named {
		if got := h.get(t, "/orders", name); got.status != nethttp.StatusNoContent {
			t.Fatalf("a request naming %q was answered %d, want the handler's 204 (body %q)",
				name, got.status, got.body)
		}
	}
	ids := p.handledIDs()
	if len(ids) != len(named) {
		t.Fatalf("the handler read tenants %v, want t_acme once per request", ids)
	}
	for _, id := range ids {
		if id != "t_acme" {
			t.Fatalf("the handler read tenants %v, want t_acme once per request", ids)
		}
	}
	seen := p.sightings()
	if len(seen) != len(named) {
		t.Fatalf("the layer inside the resolution layer saw %+v, want t_acme once per request", seen)
	}
	for _, s := range seen {
		if s.id != "t_acme" || !s.tenanted {
			t.Fatalf("the layer inside the resolution layer saw %+v, want t_acme once per request", seen)
		}
	}
}

// TestAnExtractorThatReadsNoCarrierRefusesWhenItsTenantIsNotServed checks that a request resolved
// by an extractor that reads nothing off it is a 404 when that extractor's tenant is disabled or
// deleted.
func TestAnExtractorThatReadsNoCarrierRefusesWhenItsTenantIsNotServed(t *testing.T) {
	for _, name := range []string{"paused", "deleted"} {
		t.Run(name, func(t *testing.T) {
			p := &probe{extractors: map[string]tenant.Extractor{fixedExtractorName: fixedExtractor{name: name}}}
			h := startHost(t, hostOptions{roster: standardRoster(), extractor: fixedExtractorName, register: p.register})

			requireProblem(t, h.get(t, "/orders", ""), nethttp.StatusNotFound)
			p.requireNothingInside(t)
		})
	}
}
