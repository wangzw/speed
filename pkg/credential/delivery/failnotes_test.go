package delivery

import (
	"context"
	"fmt"
	"testing"

	"github.com/vislake/speed/pkg/credential"
)

// failNotesBound is the number of distinct failures the design lets the log
// keep quiet at once.
const failNotesBound = 4096

// TestFailNotesStayBounded checks that at most failNotesBound distinct
// failures are kept quiet: while that many are, a repeat of the first stays
// unlogged, and one distinct failure more forgets them all, so the first is
// logged again within the hour.
func TestFailNotesStayBounded(t *testing.T) {
	r, logged := agentLoggedRig(t)
	r.td.uses.keysFn = func(context.Context, credential.Holder, string) ([]credential.PublicKey, error) {
		return nil, agentCause(credential.ErrUnavailable)
	}
	aliasOf := func(i int) string { return fmt.Sprintf("a%d", i) }
	full := agentTarget()
	for i := range failNotesBound {
		full.Routes = append(full.Routes, agentRoute("", aliasOf(i)))
	}
	first := agentTarget(agentRoute("", aliasOf(0)))

	r.ask(t, full, false, agentListMsg, nil)
	r.ask(t, first, false, agentListMsg, nil)
	if n := len(agentFailureRecords(t, logged)); n != failNotesBound {
		t.Fatalf("%d failures were logged for %d distinct failures and a repeat of the first, want %d",
			n, failNotesBound, failNotesBound)
	}
	r.ask(t, agentTarget(agentRoute("", aliasOf(failNotesBound))), false, agentListMsg, nil)
	r.ask(t, first, false, agentListMsg, nil)
	if n := len(agentFailureRecords(t, logged)); n != failNotesBound+2 {
		t.Errorf("%d failures were logged once one distinct failure more came and the first repeated, want %d",
			n, failNotesBound+2)
	}
}
