package wire

const (
	// MaxHeaderPayload is the largest payload of a header frame: 1 MiB.
	// A CommandStatus encodes to under 512 bytes: a command ID is at most 255 bytes of
	// [A-Za-z0-9._-], which JSON does not escape. A status response therefore holds
	// MaxStatusCommands of them; a caller asks about at most that many commands in one status
	// call and batches the rest.
	MaxHeaderPayload = 1 << 20

	// MaxDataPayload is the largest payload of a data frame: 64 KiB, including the 8-byte
	// offset an output frame starts with. It keeps one frame well below a record segment
	// and bounds what a reader allocates for an untrusted length.
	MaxDataPayload = 64 << 10
)
