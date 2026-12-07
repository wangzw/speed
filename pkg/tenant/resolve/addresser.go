package resolve

import (
	"fmt"
	nethttp "net/http"

	"github.com/vislake/speed/pkg/tenant"
)

var _ tenant.Addresser = (*resolver)(nil)

// Addressable implements tenant.Addresser. The selection is made in seal, under the same mutex
// this reads with, so the answer is settled once Start has returned and does not change after.
func (r *resolver) Addressable() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.selected.(tenant.Placer)
	return ok
}

// Address implements tenant.Addresser: it writes name into req through the selected extractor's
// Place. A selection that has not been made, or one without a Placer, is ErrNotAddressable and
// leaves req unchanged; a Placer's own failure carries the same sentinel.
func (r *resolver) Address(req *nethttp.Request, name string) error {
	r.mu.Lock()
	selected := r.selected
	r.mu.Unlock()

	if selected == nil {
		return fmt.Errorf("%w: the %q extraction is not selected yet", tenant.ErrNotAddressable,
			r.settings.extractor)
	}
	placer, ok := selected.(tenant.Placer)
	if !ok {
		return fmt.Errorf("%w: the %q extraction cannot write the request", tenant.ErrNotAddressable,
			r.settings.extractor)
	}
	return placer.Place(req, name)
}
