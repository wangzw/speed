package manager

import (
	"context"

	"github.com/vislake/speed/pkg/event"
)

func (m *manager) reconcileMembers(context.Context) error { return errNotImplemented }

// subscribeMembers subscribes to nothing and answers nil.
func (m *manager) subscribeMembers(event.Bus) error { return nil }
