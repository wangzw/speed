# pkg/credential/internal/nofollow

A handle on an open directory whose methods reach a file one level at a time
without following any symbolic link on the way, and accept only regular files at
the last level. `credential.manager` uses it to read and write the content of a
directory-kind credential, and `credential.local` uses it to write files on the
local host. Both treat what is inside such a directory as untrusted input.

## Boundaries

- **Every level is opened from the descriptor of the level above, with
  `O_NOFOLLOW`, and every middle level also with `O_DIRECTORY`.** A symbolic
  link on any level fails with an error wrapping `ErrSymlink`, whether it
  points inside the root or outside. `Open` resolves the directory it is given
  in the usual way, because that path comes from configuration; after that
  nothing is reached by path.
- **`os.Root` is not used.** It keeps a path from leaving the root but still
  follows a symbolic link that stays inside it, and this package must refuse
  that link.
- **Only regular files are read or written.** `ReadFile`, `WriteFile`, `Touch`
  and `Flock` answer `ErrSymlink` for a link at the last level and
  `ErrNotRegular` for a directory, pipe, device or socket. The type is judged
  before the open and again on the opened descriptor, and the open is
  non-blocking, so a pipe never blocks a call.
- **A `name` is relative, slash-separated and satisfies `io/fs.ValidPath`.** An
  absolute path, `..`, an empty element or a trailing slash fails with an error
  wrapping `fs.ErrInvalid`. `"."` is accepted by `Lstat` only; `Walk` always
  starts at the root. Errors carry the relative name, never the root's path, and
  a missing path satisfies `errors.Is(err, fs.ErrNotExist)`.
- **Only the standard library and `golang.org/x/sys/unix` are imported.** The
  `unix` files build for `unix`, the same code serves Linux and darwin, and on
  Windows `Open` and every method answer an error wrapping `ErrUnsupported`.
  The Windows files are type-checked by a `GOOS=windows` vet; no Windows runner
  runs them. The darwin build is vetted with `GOOS=darwin`, and no darwin
  runner runs it.
- **A `Root` is safe for concurrent use.** `Close` waits for the methods that
  are still using the root's descriptor, and every method, `Close` included,
  answers `fs.ErrClosed` afterwards. `Walk` and `Flock` use that descriptor only
  to open their own, so a `Walk` under way and a `Flock` waiting for its lock
  carry on after `Close`. A `Walk` callback may call the `Root`'s methods, which
  answer `fs.ErrClosed` once `Close` has run.

## What each method does where the contract leaves room

- **`WriteFile`** writes a temporary file in the same directory, sets the
  permissions to exactly `mode.Perm()` whatever the umask, syncs it and renames
  it into place; a failure removes the temporary file. The directory must exist.
- **`Mkdir` and `MkdirAll`** set exactly `mode.Perm()` on every directory they
  create, whatever the umask, and leave an existing directory as it is.
- **`Remove`** deletes a file or a symbolic link and succeeds when the path does
  not exist. A directory fails with `ErrNotRegular`.
- **`Rmdir`** deletes an empty directory. A symbolic link at the last level is
  deleted itself and its target is left alone.
- **`Touch` and `Flock`** create a missing file with exactly mode `0600`,
  whatever the umask, and leave the permissions of an existing file. `Touch` sets
  the modification time to now; `Flock` retries a non-blocking exclusive lock
  until its context ends and returns that error wrapped.
- **`Readlink`** returns the stored target of the symbolic link at the last
  level without resolving it. A link on a middle level fails with `ErrSymlink`,
  and a last level that is not a symbolic link with an error wrapping
  `fs.ErrInvalid`.
- **`ReadFile`** compares the size with the limit before reading and never
  reads more than the limit plus one byte in total, so a file that grows while
  being read is refused. The error it answers is not exported.
- **`Walk`** hands over regular files in lexical order, and counts links, pipes,
  devices and sockets, and a directory that is replaced during the walk, in
  `skipped`.

## Running it

On this package alone:

```
go -C pkg test ./credential/internal/nofollow/ -run '<TestName>'
env -C pkg golangci-lint run ./credential/internal/nofollow/...
env -C pkg golangci-lint fmt --diff ./credential/internal/nofollow/...
GOOS=windows GOARCH=amd64 go -C pkg vet ./credential/internal/nofollow/...
GOOS=darwin GOARCH=arm64 go -C pkg vet ./credential/internal/nofollow/...
```

Run `golangci-lint` from inside `pkg`: handed an absolute path from outside the
module it prints zero issues without loading the packages.

The cases build symbolic links, pipes and a unix socket inside `t.TempDir()`, so
they need nothing beyond the Go toolchain. The socket is bound through a
relative name after a `t.Chdir`, which keeps the address under the length limit
whatever `TMPDIR` is.
