-- Outbound calls, state events and architecture: five columns on sandboxes.
--
-- calls records whether the sandbox was created with Declaration.Calls.
-- calls_holder and calls_lease_until are the mark and the expiry of the replica
-- that serves the sandbox's outbound calls, judged against the database clock
-- in epoch milliseconds like lease_until; an empty mark with expiry 0 is free.
-- resume_pending is set while a resume holds the lease and has not handed it
-- back. arch is the compute instance's processor architecture in GOARCH
-- spelling, empty until an Ensure has reported one.
--
-- Rows written before this migration take the defaults: no calls, no holder,
-- nothing pending and an unknown architecture.
ALTER TABLE sandboxes ADD COLUMN IF NOT EXISTS calls BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE sandboxes ADD COLUMN IF NOT EXISTS calls_holder TEXT NOT NULL DEFAULT '';
ALTER TABLE sandboxes ADD COLUMN IF NOT EXISTS calls_lease_until BIGINT NOT NULL DEFAULT 0;
ALTER TABLE sandboxes ADD COLUMN IF NOT EXISTS resume_pending BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE sandboxes ADD COLUMN IF NOT EXISTS arch TEXT NOT NULL DEFAULT '';
