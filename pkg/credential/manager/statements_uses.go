package manager

// changesBumpSequence adds one to the sequence of one holder row; its
// arguments are the tenant, the holder's kind and the holder's ID.
const changesBumpSequence = "UPDATE " + holdersTable +
	" SET sequence = sequence + 1 WHERE tenant_id = ? AND kind = ? AND id = ?"

// holdSelectCredentials reads the credential rows of a tenant whose IDs are in
// a list, ordered by ID so that the rows are locked in that order once the
// dialect's lock clause is appended; its arguments are the tenant and the IDs.
const holdSelectCredentials = "SELECT * FROM " + credentialsTable +
	" WHERE tenant_id = ? AND id IN ? ORDER BY id"

// holdSelectHolder reads one holder row, to which the dialect's lock clause is
// appended; its arguments are the tenant, the holder's kind and the holder's
// ID.
const holdSelectHolder = "SELECT * FROM " + holdersTable +
	" WHERE tenant_id = ? AND kind = ? AND id = ?"

// holdSelectUses reads the use rows of one holder, to which the dialect's lock
// clause is appended; its arguments are the tenant, the holder's kind and the
// holder's ID.
const holdSelectUses = "SELECT * FROM " + usesTable +
	" WHERE tenant_id = ? AND holder_kind = ? AND holder_id = ? ORDER BY alias"

// holdFillOnBehalfOf records the user a holder acts on behalf of while it
// records none; its arguments are the user, the tenant, the holder's kind and
// the holder's ID.
const holdFillOnBehalfOf = "UPDATE " + holdersTable +
	" SET on_behalf_of = ? WHERE tenant_id = ? AND kind = ? AND id = ? AND on_behalf_of = ''"

// releaseClearLeases clears the lease of every use row of one holder; its
// arguments are the tenant, the holder's kind and the holder's ID.
const releaseClearLeases = "UPDATE " + usesTable +
	" SET lease_holder = '', lease_until = NULL WHERE tenant_id = ? AND holder_kind = ? AND holder_id = ?"

// releaseMarkRevocations marks to revoke every revocation row of one holder not
// yet marked; its arguments are true, the tenant, the holder's kind, the
// holder's ID and false.
const releaseMarkRevocations = "UPDATE " + revocationsTable +
	" SET must_revoke = ? WHERE tenant_id = ? AND holder_kind = ? AND holder_id = ? AND must_revoke = ?"

// releaseDeleteUses deletes every use row of one holder; its arguments are the
// tenant, the holder's kind and the holder's ID.
const releaseDeleteUses = "DELETE FROM " + usesTable +
	" WHERE tenant_id = ? AND holder_kind = ? AND holder_id = ?"

// releaseDeleteHolder deletes one holder row; its arguments are the tenant, the
// holder's kind and the holder's ID.
const releaseDeleteHolder = "DELETE FROM " + holdersTable +
	" WHERE tenant_id = ? AND kind = ? AND id = ?"

// sequenceAfter is the condition that keeps the holder rows after a cursor in
// the order of sequenceOrder; its arguments are the cursor's tenant and ID.
const sequenceAfter = "(tenant_id, id) > (?, ?)"

// sequenceOrder is the order in which Sequences pages through holder rows.
const sequenceOrder = "tenant_id, id"

// holdSetRunUser records the run identity of a directory credential while it
// records none; its arguments are the uid, the gid, the tenant and the
// credential's ID.
const holdSetRunUser = "UPDATE " + credentialsTable +
	" SET run_uid = ?, run_gid = ? WHERE tenant_id = ? AND id = ? AND run_uid IS NULL"
