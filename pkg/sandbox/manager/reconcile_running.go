package manager

import "context"

// refreshAndPublish is step 10: a running row whose compute instance runs has
// its running commands refreshed and, when published is NULL, its addresses
// written. cmds are the running commands the round read.
func (r *reconcileRound) refreshAndPublish(context.Context, reconcileRow, []commandRow) error {
	return nil
}
