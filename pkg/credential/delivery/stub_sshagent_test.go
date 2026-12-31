package delivery

import (
	"testing"

	"github.com/vislake/speed/pkg/credential"
)

// TestAgentAnswererIsPlaceholder checks that the ssh-agent answerer answers
// errNotImplemented and nothing else, with an empty reply, whether or not the
// environment is withdrawn.
func TestAgentAnswererIsPlaceholder(t *testing.T) {
	d := placeholderDelivery(t)
	env := credential.Holder{Kind: "sandbox", ID: "env-1"}
	helper := HelperTarget{Path: "/usr/local/bin/agent", Protocol: "ssh-agent", Socket: "/run/agent.sock"}

	for _, withdrawn := range []bool{false, true} {
		reply, err := d.agent.answerAgent(t.Context(), env, helper, withdrawn, HelperRequest{Path: helper.Path})
		expectNotImplemented(t, "answerAgent", err)
		if reply.ExitCode != 0 || len(reply.Stdout) != 0 {
			t.Errorf("answerAgent(withdrawn=%v) returned the reply %+v together with an error", withdrawn, reply)
		}
	}
}
