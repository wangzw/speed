package manager

// changesBumpSequence adds one to the sequence of one holder row; its
// arguments are the tenant, the holder's kind and the holder's ID.
const changesBumpSequence = "UPDATE " + holdersTable +
	" SET sequence = sequence + 1 WHERE tenant_id = ? AND kind = ? AND id = ?"
