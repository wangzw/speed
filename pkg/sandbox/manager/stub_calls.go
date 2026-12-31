package manager

import "context"

// newCallsServer returns the callsServer that does nothing.
func newCallsServer(*manager) callsServer { return noCallsServer{} }

type noCallsServer struct{}

func (noCallsServer) start(string, string) {}

func (noCallsServer) stopAll(context.Context) {}
