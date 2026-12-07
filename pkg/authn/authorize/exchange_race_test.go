package authorize

import (
	"context"
	"sync"
	"testing"

	"github.com/vislake/speed/pkg/authn/internal/grant"
)

// TestConcurrentRedemptionsYieldAtMostOneToken holds the one-winner rule: two
// redemptions cannot both come back with a usable pair.
func TestConcurrentRedemptionsYieldAtMostOneToken(t *testing.T) {
	r := newGrantRig(t)
	r.writeRecord(t, nil)

	const redeemers = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	successes := make(chan grant.Response, redeemers)
	for range redeemers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			response, err := r.exchange(t, grantForm())
			if err == nil {
				successes <- response
			}
		}()
	}
	close(start)
	wg.Wait()
	close(successes)

	var won []grant.Response
	for response := range successes {
		won = append(won, response)
	}
	if len(won) > 1 {
		t.Fatalf("%d concurrent redemptions issued a token pair, want at most 1", len(won))
	}

	record, _, err := r.p.store.loadCode(context.Background(), grantCode)
	if err != nil {
		t.Fatalf("loadCode: %v", err)
	}
	if len(won) == 1 && record.Phase != phaseRedeemed {
		t.Fatalf("a redemption succeeded but the record is %q, want redeemed", record.Phase)
	}
}
