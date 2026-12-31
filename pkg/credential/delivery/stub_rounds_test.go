package delivery

import "testing"

// TestRoundPlaceholders checks that the two loop bodies answer
// errNotImplemented and that registerGauges registers nothing.
func TestRoundPlaceholders(t *testing.T) {
	d := placeholderDelivery(t)
	ctx := t.Context()

	expectNotImplemented(t, "convergeRound", d.convergeRound(ctx))
	expectNotImplemented(t, "livenessRound", d.livenessRound(ctx))

	_, meter := readerFor(t)
	registration, err := d.registerGauges(meter)
	if err != nil || registration != nil {
		t.Errorf("registerGauges = %v, %v, want nil, nil", registration, err)
	}
}
