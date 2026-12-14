package resolve

import "github.com/vislake/speed/pkg/tenant"

var _ tenant.EndpointTenancy = (*resolver)(nil)

// ResolvesTenant implements tenant.EndpointTenancy. wire records the configured guarded endpoints
// under the same mutex this reads with, so the answer is false before Init and settled after it.
func (r *resolver) ResolvesTenant(endpoint string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.guardedEndpoints[endpoint]
	return ok
}
