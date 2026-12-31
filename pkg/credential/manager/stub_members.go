package manager

import (
	"context"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/event"
)

func (m *manager) MembershipRemoved(context.Context, authn.AccountID, string) error {
	return errNotImplemented
}

func (m *manager) AccountCreated(context.Context, authn.AccountID) error { return errNotImplemented }

func (m *manager) AccountDisabled(context.Context, authn.AccountID) error { return errNotImplemented }

func (m *manager) AccountEnabled(context.Context, authn.AccountID) error { return errNotImplemented }

func (m *manager) AccountDeleted(context.Context, authn.AccountID) error { return errNotImplemented }

func (m *manager) reconcileMembers(context.Context) error { return errNotImplemented }

// subscribeMembers subscribes to nothing and answers nil.
func (m *manager) subscribeMembers(event.Bus) error { return nil }
