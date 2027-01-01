package sandbox

// RecordDir is the path of the record directory inside every compute
// instance. The backend guarantees that the sandbox's run identity can write
// it.
const RecordDir = "/.speed-sandbox-record"

// SupervisorDir is the directory inside every compute instance that holds the
// supervisor programs, outside RecordDir. The backend lets the sandbox's run
// identity execute the files in it but not rewrite them, rename them or
// replace the directory.
const SupervisorDir = "/.speed-sandbox"

// GenerationPath is the file inside a compute instance that records the
// generation of its current start. Its content is Instance.Generation as
// decimal digits only, without a trailing newline. The backend writes it
// before every start of the instance.
const GenerationPath = SupervisorDir + "/generation"

// SupervisorPath returns the path of one supervisor program inside a compute
// instance. digest is the lower-case hexadecimal SHA-256 of that program's
// content. The result is SupervisorDir + "/" + digest + "/supervisor"; digest
// is neither validated nor rewritten.
func SupervisorPath(digest string) string {
	return SupervisorDir + "/" + digest + "/supervisor"
}

// CallPath is the program a process in the sandbox runs to send a request:
// CallPath <service>, the request read from standard input and the answer
// written to standard output.
const CallPath = SupervisorDir + "/call"

// ScratchDir is a directory in every compute instance owned by the sandbox's
// run identity: writable, with executable files, shared with no other sandbox.
// It lies in the instance's writable layer and is empty after the instance is
// recreated.
const ScratchDir = "/.speed-scratch"

// LinkDir is the directory inside a compute instance in which the symbolic
// links of Preparation.Links are made.
const LinkDir = "/usr/local/bin"
