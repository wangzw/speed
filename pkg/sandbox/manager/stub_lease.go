package manager

import (
	"context"

	"gorm.io/gorm"
)

type stubLeaser struct{}

func newLeaser(*manager) leaser { return stubLeaser{} }

func (stubLeaser) acquire(context.Context, sandboxRef, leaseMode, string,
	func(*gorm.DB, *sandboxRow) error,
) (heldLease, error) {
	return nil, errNotImplemented
}

func (stubLeaser) insertHeld(context.Context, *sandboxRow, []labelRow, string,
	func(*gorm.DB) error,
) (heldLease, error) {
	return nil, errNotImplemented
}

type stubSlots struct{}

func newSlotKeeper(*manager) slotKeeper { return stubSlots{} }

func (stubSlots) occupy(context.Context, *gorm.DB, string) error { return errNotImplemented }

func (stubSlots) vacate(*gorm.DB, string) error { return errNotImplemented }

type stubDestroyer struct{}

func newDestroyer(*manager) destroyer { return stubDestroyer{} }

func (stubDestroyer) destroy(context.Context, sandboxRef) error { return errNotImplemented }

func (m *manager) Destroy(context.Context, string) error { return errNotImplemented }
