package manager

import "context"

// suspendLostInstance is step 4: a running row whose compute instance is gone
// becomes suspended.
func (r *reconcileRound) suspendLostInstance(context.Context, reconcileRow) error {
	return nil
}

// releaseSuspendedInstance is step 5: a suspended row whose compute instance
// still runs gets the instance released.
func (r *reconcileRound) releaseSuspendedInstance(context.Context, reconcileRow) error {
	return nil
}

// closeForcedSuspendCommands is step 6: a suspended row whose compute instance
// is gone has its running commands finished as lost. cmds are the running
// commands the round read.
func (r *reconcileRound) closeForcedSuspendCommands(context.Context, reconcileRow, []commandRow) error {
	return nil
}
