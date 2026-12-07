package resolve

import (
	"errors"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/tenant"
)

// extractOnly is an extractor without a Placer, registered by a test to stand for a
// third-party extraction that cannot write.
type extractOnly struct{}

func (extractOnly) Extract(*nethttp.Request) (string, bool) { return "", false }

var _ tenant.Extractor = extractOnly{}

// TestAddressableIsFalseBeforeStartAndTrueAfterForEachBuiltInExtraction checks the write half's
// answer over the built-in extractions: nothing is selected before Start, and each of the three
// supports writing once it is.
func TestAddressableIsFalseBeforeStartAndTrueAfterForEachBuiltInExtraction(t *testing.T) {
	for _, extraction := range []string{HeaderExtractor, SubdomainExtractor, PathExtractor} {
		t.Run(extraction, func(t *testing.T) {
			r := newResolver(settings{
				extractor: extraction,
				header:    "X-Tenant",
				subdomain: 0,
				path:      0,
			}, nil)
			r.open()
			r.registerBuiltins()

			if r.Addressable() {
				t.Fatalf("Addressable is true before Start with the %s extraction", extraction)
			}
			if err := r.seal(); err != nil {
				t.Fatalf("sealing with the %s extraction: %v", extraction, err)
			}
			if !r.Addressable() {
				t.Fatalf("Addressable is false after Start with the %s extraction", extraction)
			}
		})
	}
}

// TestAddressBeforeStartIsNotAddressable checks that a request cannot be addressed before Start,
// that the failure wraps ErrNotAddressable and names the configured extraction, and that it leaves
// the request unchanged.
func TestAddressBeforeStartIsNotAddressable(t *testing.T) {
	r := quietResolver()
	req := request(t, "/orders", "api.example.com", nil)
	before := surfaceOf(req)

	err := r.Address(req, "acme")
	if !errors.Is(err, tenant.ErrNotAddressable) {
		t.Fatalf("Address before Start gave %v, want ErrNotAddressable", err)
	}
	if !strings.Contains(err.Error(), HeaderExtractor) {
		t.Fatalf("the error text %q does not name the configured extraction %q", err, HeaderExtractor)
	}
	if after := surfaceOf(req); !reflect.DeepEqual(before, after) {
		t.Fatalf("the failed Address changed the request:\nbefore %+v\nafter  %+v", before, after)
	}
}

// TestAddressReportsAnExtractionWithoutAPlacer checks that a selected extractor that reads but
// cannot write is not addressable, and that Address fails the same way.
func TestAddressReportsAnExtractionWithoutAPlacer(t *testing.T) {
	const extraction = "custom"
	r := newResolver(settings{extractor: extraction}, nil)
	r.open()
	r.Register(extraction, extractOnly{})
	if err := r.seal(); err != nil {
		t.Fatalf("sealing: %v", err)
	}

	if r.Addressable() {
		t.Fatal("Addressable is true for an extraction without a Placer")
	}
	req := request(t, "/orders", "api.example.com", nil)
	before := surfaceOf(req)
	err := r.Address(req, "acme")
	if !errors.Is(err, tenant.ErrNotAddressable) {
		t.Fatalf("Address with an extraction without a Placer gave %v, want ErrNotAddressable", err)
	}
	if !strings.Contains(err.Error(), extraction) {
		t.Fatalf("the error text %q does not name the selected extraction %q", err, extraction)
	}
	if after := surfaceOf(req); !reflect.DeepEqual(before, after) {
		t.Fatalf("the failed Address changed the request:\nbefore %+v\nafter  %+v", before, after)
	}
}

// TestAddressPropagatesAPlacerFailure checks that Address hands back the Placer's refusal rather
// than reporting success for a request it did not write.
func TestAddressPropagatesAPlacerFailure(t *testing.T) {
	r := newResolver(settings{extractor: HeaderExtractor, header: "X-Tenant"}, nil)
	r.open()
	r.registerBuiltins()
	if err := r.seal(); err != nil {
		t.Fatalf("sealing: %v", err)
	}

	req := request(t, "/orders", "api.example.com", nil)
	before := surfaceOf(req)
	err := r.Address(req, "a b")
	if !errors.Is(err, tenant.ErrNotAddressable) {
		t.Fatalf("Address with an unplaceable name gave %v, want ErrNotAddressable", err)
	}
	if after := surfaceOf(req); !reflect.DeepEqual(before, after) {
		t.Fatalf("the failed Address changed the request:\nbefore %+v\nafter  %+v", before, after)
	}
}

// TestTheModuleDeliversTheAddresserInAnAssembly checks that core.Resolve hands a real assembly this
// module's own Addresser, and that a request it wrote resolves to the addressed tenant through the
// real resolution layer.
func TestTheModuleDeliversTheAddresserInAnAssembly(t *testing.T) {
	var delivered tenant.Addresser
	handled := make(chan tenant.ID, 1)

	register := func(reg *core.Registry, ep speedhttp.Endpoint) error {
		a, err := core.Resolve[tenant.Addresser](reg)
		if err != nil {
			return err
		}
		delivered = a
		ep.Route(nethttp.MethodGet, "/orders", func(c *gin.Context) {
			id, _ := tenant.FromContext(c.Request.Context())
			handled <- id
			c.Status(nethttp.StatusNoContent)
		})
		return nil
	}

	h := startHost(t, hostOptions{roster: standardRoster(), register: register})
	if delivered == nil {
		t.Fatal("the assembly resolved no Addresser")
	}
	if !delivered.Addressable() {
		t.Fatal("Addressable is false after Start in a real assembly with the header extraction")
	}

	req, err := nethttp.NewRequestWithContext(t.Context(), nethttp.MethodGet,
		"http://"+h.addr+"/orders", nil)
	if err != nil {
		t.Fatalf("building the request: %v", err)
	}
	if addrErr := delivered.Address(req, "acme"); addrErr != nil {
		t.Fatalf("Address: %v", addrErr)
	}

	client := &nethttp.Client{
		Timeout:   waitLimit(),
		Transport: &nethttp.Transport{DisableKeepAlives: true},
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("serving the addressed request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		t.Fatalf("reading the response: %v", err)
	}
	if resp.StatusCode != nethttp.StatusNoContent {
		t.Fatalf("the addressed request was answered %d, want the handler's 204", resp.StatusCode)
	}

	select {
	case id := <-handled:
		if id != "t_acme" {
			t.Fatalf("the resolved tenant is %q, want t_acme", id)
		}
	case <-time.After(waitLimit()):
		t.Fatal("the addressed request never reached the handler")
	}
}

// TestAddressRacesWithStart checks that Address and Addressable may be called while Start settles
// the extractor, which the race detector judges.
func TestAddressRacesWithStart(t *testing.T) {
	r := newResolver(settings{extractor: HeaderExtractor, header: "X-Tenant"}, nil)
	r.open()
	r.registerBuiltins()

	var starting sync.WaitGroup
	starting.Add(1)
	go func() {
		defer starting.Done()
		if err := r.seal(); err != nil {
			t.Errorf("sealing: %v", err)
		}
	}()

	var calling sync.WaitGroup
	for range 8 {
		calling.Add(1)
		go func() {
			defer calling.Done()
			for range 50 {
				req := httptest.NewRequest(nethttp.MethodGet, "/", nil)
				_ = r.Address(req, "acme")
				_ = r.Addressable()
			}
		}()
	}
	calling.Wait()
	starting.Wait()

	if !r.Addressable() {
		t.Fatal("Addressable is false after Start settled the header extraction")
	}
	req := httptest.NewRequest(nethttp.MethodGet, "/", nil)
	if err := r.Address(req, "acme"); err != nil {
		t.Fatalf("Address after Start: %v", err)
	}
}
