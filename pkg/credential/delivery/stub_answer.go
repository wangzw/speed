package delivery

import "context"

func (*deliverer) Answer(context.Context, Environment, HelperRequest) (HelperReply, error) {
	return HelperReply{}, errNotImplemented
}
