package delivery

import "context"

type stubAgentAnswerer struct{}

func newAgentAnswerer(*deliverer) agentAnswerer { return stubAgentAnswerer{} }

func (stubAgentAnswerer) answerAgent(context.Context, Environment, HelperTarget, bool, HelperRequest) (HelperReply, error) {
	return HelperReply{}, errNotImplemented
}
