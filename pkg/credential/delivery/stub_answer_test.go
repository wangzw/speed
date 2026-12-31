package delivery

import (
	"testing"

	"github.com/vislake/speed/pkg/credential"
)

// TestAnswerIsPlaceholder checks that Answer answers errNotImplemented and
// nothing else, with an empty reply.
func TestAnswerIsPlaceholder(t *testing.T) {
	var api Helpers = placeholderDelivery(t)

	reply, err := api.Answer(t.Context(), credential.Holder{Kind: "sandbox", ID: "env-1"},
		HelperRequest{Path: "/usr/local/bin/helper"})

	expectNotImplemented(t, "Answer", err)
	if reply.ExitCode != 0 || len(reply.Stdout) != 0 {
		t.Errorf("Answer returned the reply %+v together with an error", reply)
	}
}
