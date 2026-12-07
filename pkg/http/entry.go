package http

import "context"

// Entry is a request's entry record: the endpoint it entered this process through, and
// whether another request derived it by in-process dispatch.
type Entry struct {
	Endpoint string // the name of the endpoint the request entered through
	Derived  bool   // the request was derived by in-process dispatch, so Endpoint is the entry endpoint of the request it came from
}

// EntryOf returns the entry record of the request ctx belongs to. ok is false when ctx
// does not descend from a request this module handed to an endpoint, and e is then the
// zero Entry.
func EntryOf(ctx context.Context) (e Entry, ok bool) {
	e, ok = ctx.Value(entryKey{}).(Entry)
	return e, ok
}

type entryKey struct{}

func withEntry(ctx context.Context, e Entry) context.Context {
	return context.WithValue(ctx, entryKey{}, e)
}
