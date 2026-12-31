package delivery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"slices"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/internal/helperwire"
)

const (
	helperProgramMode fs.FileMode = 0o755
	helperConfMode    fs.FileMode = 0o644
)

// confSuffix follows a helper item's Path to give the path of its conf file.
const confSuffix = ".conf"

// helperPresence says whether the rows of a helper item should exist.
type helperPresence int

const (
	helperAbsent helperPresence = iota
	// helperKept means no route has a value and some keep the current one.
	helperKept
	helperPresent
)

// helperState is what a snapshot makes of one helper item.
type helperState struct {
	presence helperPresence
	// reason is why an absent item should not exist.
	reason string
	// versions and expiresAt describe the values the item's routes hold.
	versions  map[string]int64
	expiresAt *int64
}

// routeAliases returns the aliases the slot templates of h's routes reference,
// in order of first appearance.
func routeAliases(h HelperTarget) ([]string, error) {
	var out []string
	for _, route := range h.Routes {
		for _, slot := range slices.Sorted(maps.Keys(route.Slots)) {
			tmpl, err := parseTemplate(route.Slots[slot])
			if err != nil {
				return nil, fmt.Errorf("credential.delivery: the template of slot %s of helper %s: %w", slot, h.Path, err)
			}
			for _, alias := range templateAliases(tmpl) {
				if !slices.Contains(out, alias) {
					out = append(out, alias)
				}
			}
		}
	}
	return out, nil
}

// helperStateOf classifies h against s. An ssh-agent helper is always present.
// Any other helper is present when one alias its routes use has a value, kept
// when none has one and one keeps its current value, and absent otherwise.
func helperStateOf(h HelperTarget, s credential.Snapshot) (helperState, error) {
	if h.Protocol == protocolSSHAgent {
		return helperState{presence: helperPresent}, nil
	}
	aliases, err := routeAliases(h)
	if err != nil {
		return helperState{}, err
	}
	var st helperState
	var held []string
	valued, kept := false, false
	for _, alias := range aliases {
		switch one := gatherValues(s, []string{alias}); {
		case one.missing:
			if st.reason == "" {
				st.reason = one.reason
			}
		case one.keep:
			kept = true
			held = append(held, alias)
		default:
			valued = true
			held = append(held, alias)
		}
	}
	switch {
	case valued:
		st.presence = helperPresent
	case kept:
		st.presence = helperKept
	}
	if st.presence != helperAbsent {
		values := gatherValues(s, held)
		st.reason, st.versions, st.expiresAt = "", values.versions, values.expiresAt
	}
	return st, nil
}

// programDigest is the desired digest of a helper program of the architecture
// whose content digest is binaryDigest, written with mode.
func programDigest(mode fs.FileMode, binaryDigest string) string {
	return contentDigest(mode, []byte(binaryDigest))
}

// socketDigest is the desired digest of the signing socket of the helper item
// at path, listening at socket.
func socketDigest(path, socket string) string {
	sum := sha256.Sum256([]byte(path + "\x00" + socket))
	return hex.EncodeToString(sum[:])
}

// channelLookup reads the helper channel of one environment at most once.
type channelLookup struct {
	done    bool
	channel helperwire.Channel
	err     error
}

func (l *channelLookup) get(ctx context.Context, c *convergence) (helperwire.Channel, error) {
	if l.done {
		return l.channel, l.err
	}
	l.done = true
	raw, err := c.carrier.HelperChannel(ctx, c.env.ID)
	if err != nil {
		l.err = fmt.Errorf("credential.delivery: the helper channel of %s:%s: %w", c.env.Kind, c.env.ID, err)
		return l.channel, l.err
	}
	if l.channel, err = helperwire.DecodeChannel(raw); err != nil {
		l.err = fmt.Errorf("credential.delivery: the helper channel of %s:%s is malformed: %w", c.env.Kind, c.env.ID, err)
	}
	return l.channel, l.err
}

// desiredHelpers returns the desired rows of every helper item of c's plan: the
// helper program, its conf file and, for an ssh-agent helper, its signing
// socket. A row that cannot be worked out now is deferred. The carrier is asked
// for the helper channel, so ctx is the lease context. An error that wraps
// ErrGone means the carrier reports the environment gone.
func (e *convergeEngine) desiredHelpers(ctx context.Context, c *convergence) ([]desiredRow, error) {
	var out []desiredRow
	var channel channelLookup
	for _, it := range c.plan.Items {
		if it.Helper == nil {
			continue
		}
		rows, err := e.desiredHelper(ctx, c, *it.Helper, &channel)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	return out, nil
}

func (e *convergeEngine) desiredHelper(ctx context.Context, c *convergence, h HelperTarget, channel *channelLookup) ([]desiredRow, error) {
	st, err := helperStateOf(h, c.snapshot)
	if err != nil {
		return nil, err
	}
	confPath := h.Path + confSuffix
	sshAgent := h.Protocol == protocolSSHAgent
	if st.presence == helperAbsent {
		return []desiredRow{
			{class: classHelper, path: h.Path, mode: helperProgramMode, reason: st.reason},
			{class: classConf, path: confPath, mode: helperConfMode, reason: st.reason},
		}, nil
	}

	deferAll := func(reason string) []desiredRow {
		rows := []desiredRow{
			{class: classHelper, path: h.Path, mode: helperProgramMode, deferred: true, reason: reason},
			{class: classConf, path: confPath, mode: helperConfMode, deferred: true, reason: reason},
		}
		if sshAgent {
			rows = append(rows, desiredRow{class: classSocket, path: h.Path, socket: h.Socket, deferred: true, reason: reason})
		}
		return rows
	}
	arch := c.info.Arch
	if arch == "" {
		return deferAll(""), nil
	}
	binary, digest := e.d.cfg.helpers[arch], e.d.cfg.helperDigests[arch]
	if len(binary) == 0 || digest == "" {
		return deferAll(reasonUnsupported), nil
	}

	keep := st.presence == helperKept
	rows := []desiredRow{{
		class: classHelper, path: h.Path, mode: helperProgramMode, content: binary,
		digest: programDigest(helperProgramMode, digest),
		keep:   keep, versions: st.versions, expiresAt: st.expiresAt,
	}}
	conf, err := e.desiredConf(ctx, c, h, channel)
	if err != nil {
		return nil, err
	}
	conf.keep, conf.versions, conf.expiresAt = keep, st.versions, st.expiresAt
	rows = append(rows, conf)
	if sshAgent {
		rows = append(rows, desiredRow{
			class: classSocket, path: h.Path, socket: h.Socket, digest: socketDigest(h.Path, h.Socket),
		})
	}
	return rows, nil
}

// desiredConf returns the desired row of h's conf file. The row is deferred
// while the carrier cannot give the channel (ErrNotRunning, ErrBusy) and
// carries reason write-failed when the carrier fails otherwise or gives a
// channel that does not decode.
func (e *convergeEngine) desiredConf(ctx context.Context, c *convergence, h HelperTarget, channel *channelLookup) (desiredRow, error) {
	row := desiredRow{class: classConf, path: h.Path + confSuffix, mode: helperConfMode}
	ch, err := channel.get(ctx, c)
	switch {
	case errors.Is(err, ErrGone):
		return desiredRow{}, err
	case errors.Is(err, ErrNotRunning), errors.Is(err, ErrBusy):
		row.deferred = true
		return row, nil
	case err != nil:
		e.d.logger.DebugContext(ctx, "credential.delivery: reading the helper channel failed",
			slog.String("kind", c.env.Kind),
			slog.String("environment_id", c.env.ID),
			slog.String("cause", err.Error()))
		row.deferred, row.reason = true, reasonWriteFailed
		return row, nil
	}

	conf := helperwire.Conf{
		Path:     h.Path,
		Channel:  ch,
		RetryFor: e.d.tunables.helperRetry(ctx).String(),
		NoStdin:  h.Protocol == protocolAWS || h.Protocol == protocolPlain,
	}
	if h.Protocol == protocolSSHAgent {
		conf.Socket = h.Socket
	}
	var buf bytes.Buffer
	if err := helperwire.WriteConf(&buf, conf); err != nil {
		return desiredRow{}, fmt.Errorf("credential.delivery: encoding the conf file of helper %s: %w", h.Path, err)
	}
	row.content = buf.Bytes()
	row.digest = contentDigest(row.mode, row.content)
	return row, nil
}
