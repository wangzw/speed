# pkg/credential/internal/helperwire

The messages exchanged between the credential helper program and the carrier
that serves it, plus the framing and parsing of the SSH agent messages the
signing entry point speaks. The package is an internal contract between the
platform and the helper program; it is not a public API.

## What the package holds

- **The JSON messages.** `Conf` is the content of the helper's `.conf` file,
  `Channel` is the route a carrier gives to reach the platform, and `Request`
  and `Reply` are one call and its answer. `MaxRequest` and `MaxReply` bound
  the size of an object the decoders accept and the encoders write; `ReadConf`
  accepts at most 64 KiB. An object is over its limit when the object itself
  is longer than the limit; a decoder reads one byte beyond the limit only to
  tell such an object from a truncated one.
- **The codecs.** `ReadConf`, `WriteConf`, `EncodeChannel`, `DecodeChannel`,
  `EncodeRequest`, `DecodeRequest`, `EncodeReply` and `DecodeReply`.
- **`ErrMalformed`.** Every decoding, parsing and over-limit error wraps it.
  Callers match it with `errors.Is`.
- **The SSH agent messages.** The type constants (`AgentFailure`,
  `AgentSuccess`, `AgentRequestIdentities`, `AgentIdentitiesAnswer`,
  `AgentSignRequest`, `AgentSignResponse`, `AgentExtension`),
  `MaxAgentMessage`, `ReadAgentMessage`, `WriteAgentMessage`,
  `ParseSessionBind`, `ParseSignRequest` with `AgentSignReq`, and the four
  answer builders `IdentitiesAnswer` (with `AgentIdentity`), `SignResponse`,
  `Failure` and `Success`. The builders return the message without the
  four-byte length prefix.

Only the agent messages the delivery layer uses are parsed. Anything else is
not this package's concern, and `ParseSessionBind` does not verify the
signature it carries.

## Boundaries

- **The package imports only the standard library.** `deps_test.go` holds
  this.
- **The messages travel between programs of the same release.** The helper
  program is deployed with the business program, but an older `serve` that is
  still running may receive an answer from a newer platform, and an older
  helper may read a `.conf` a newer platform wrote. Keep the format
  compatible in both directions: a new field is always optional and a decoder
  ignores a key it does not know. Never make a decoder strict about unknown
  keys.
- **The decoding errors are these, and each wraps `ErrMalformed`.** Text that
  is not a JSON object of the expected shape; a missing required field (the
  conf's `path`, `channel` and `retry_for`, the channel's `kind`, `path` and,
  for `call`, `service`, a request's `path`, a reply's `exit_code`); a channel
  `kind` other than `call` or `unix`; a conf `retry_for` that
  `time.ParseDuration` cannot parse or that is negative; an object over its
  limit. `WriteConf` and `EncodeChannel` refuse a value the decoder would
  reject, `EncodeRequest` refuses an empty `path`, and each encoder refuses an
  object over its limit. A failure of the underlying reader or writer is
  returned wrapped with a prefix naming the object (`errors.Is` still finds
  the underlying error) and does not wrap `ErrMalformed`.
- **A new channel kind is not backward compatible.** An older helper program
  and an older `serve` that read a conf naming it reject the whole conf, so a
  carrier gives a new kind only to helper programs of a release that knows it.
- **A required field is told apart from a zero value.** A `Reply` whose
  `exit_code` is 0 and one that has no `exit_code` are different messages;
  the second is an error.
- **The tests check the agent messages against
  `golang.org/x/crypto/ssh/agent`**, whose client and keyring talk to the
  functions here byte for byte. A change to a layout is checked there first.

## Running it

On this package alone:

```
go -C pkg test ./credential/internal/helperwire/ -run '<TestName>'
env -C pkg golangci-lint run ./credential/...
```

Run `golangci-lint` from inside `pkg`: handed an absolute path from outside the
module it prints zero issues without loading the packages.
