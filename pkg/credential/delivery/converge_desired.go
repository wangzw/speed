package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strconv"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// defaultFileMode is the mode of a file item whose FileTarget.Mode is zero.
const defaultFileMode fs.FileMode = 0o600

// The reasons a delivery row records beside the ones the credential layer
// gives.
const (
	// reasonWriteFailed marks a thing the environment could not be given.
	reasonWriteFailed = "write-failed"
	// reasonUnsupported marks a helper item the configuration has no program
	// for in the environment's architecture.
	reasonUnsupported = "unsupported"
)

// desiredRow is what one delivery row should hold after a convergence.
type desiredRow struct {
	class string
	path  string
	// socket is where a signing socket listens; empty on every other class.
	socket string
	// digest is the SHA-256 of content and mode; empty means the thing should
	// not exist.
	digest  string
	content []byte
	mode    fs.FileMode
	// deferred means the row cannot be worked out now: a row in the table stays
	// as it is, except that a non-empty reason is recorded, and the convergence
	// is not complete.
	deferred bool
	// keep means the current row stays as it is when its content is certain,
	// and no row is inserted when there is none.
	keep bool
	// versions and expiresAt are the credential versions the content derives
	// from and the earliest expiry among its values, in epoch milliseconds.
	versions  map[string]int64
	expiresAt *int64
	// reason is why the thing should not exist; empty otherwise.
	reason string
}

// rowKey identifies a delivery row within one environment.
type rowKey struct{ class, path string }

// renderScope is what a template renders ${root} and ${socket(…)} from.
type renderScope struct {
	root   string
	socket func(helperPath string) (string, error)
}

// aliasValues is what a set of aliases yields in a snapshot.
type aliasValues struct {
	// fields maps each alias that has a value, or keeps one, to its fields.
	fields    map[string]map[string][]byte
	versions  map[string]int64
	expiresAt *int64
	// missing is true when an alias has no value; reason is the first such
	// alias's reason.
	missing bool
	reason  string
	// keep is true when an alias keeps its current value.
	keep bool
}

// gatherValues classifies aliases against s. An alias s does not carry, or
// carries with an outcome other than a value or keep, has no value.
func gatherValues(s credential.Snapshot, aliases []string) aliasValues {
	v := aliasValues{fields: map[string]map[string][]byte{}, versions: map[string]int64{}}
	for _, alias := range aliases {
		state, ok := s.Uses[alias]
		if ok && (state.Outcome == credential.OutcomeValue || state.Outcome == credential.OutcomeKeep) {
			v.fields[alias] = state.Value.Fields
			v.versions[alias] = state.Value.Version
			if at := state.Value.ExpiresAt; at != nil && (v.expiresAt == nil || at.UnixMilli() < *v.expiresAt) {
				v.expiresAt = new(at.UnixMilli())
			}
			v.keep = v.keep || state.Outcome == credential.OutcomeKeep
			continue
		}
		if !v.missing {
			v.missing, v.reason = true, string(state.Reason)
		}
	}
	return v
}

// templateAliases returns the aliases t references, in order of first
// appearance.
func templateAliases(t *template) []string {
	var out []string
	for _, ref := range t.refs() {
		if !slices.Contains(out, ref.Alias) {
			out = append(out, ref.Alias)
		}
	}
	return out
}

// desiredRows returns the desired rows of c's plan: those of the file items,
// then those of the helper items.
func (e *convergeEngine) desiredRows(ctx context.Context, c *convergence, scope renderScope) ([]desiredRow, error) {
	files, err := desiredFiles(c.plan, c.snapshot, scope)
	if err != nil {
		return nil, err
	}
	helpers, err := e.desiredHelpers(ctx, c)
	if err != nil {
		return nil, err
	}
	return append(files, helpers...), nil
}

// desiredFiles returns the desired row of every file item of p, in plan order.
// A file one of whose aliases has no value should not exist, with that
// alias's reason; one that references a missing field likewise, with reason
// missing-field. An error rendering ${socket(…)} or a template that does not
// parse is returned.
func desiredFiles(p Plan, s credential.Snapshot, scope renderScope) ([]desiredRow, error) {
	var out []desiredRow
	for _, it := range p.Items {
		if it.File == nil {
			continue
		}
		row := desiredRow{class: classFile, path: it.File.Path, mode: it.File.Mode}
		if row.mode == 0 {
			row.mode = defaultFileMode
		}
		tmpl, err := parseTemplate(it.Value)
		if err != nil {
			return nil, fmt.Errorf("credential.delivery: the template of file %s: %w", row.path, err)
		}
		v := gatherValues(s, templateAliases(tmpl))
		if v.missing {
			row.reason = v.reason
			out = append(out, row)
			continue
		}
		content, err := tmpl.render(v.fields, scope.root, scope.socket)
		switch {
		case errors.Is(err, errMissingField):
			row.reason = string(credential.ReasonMissingField)
			out = append(out, row)
			continue
		case err != nil:
			return nil, fmt.Errorf("credential.delivery: rendering file %s: %w", row.path, err)
		}
		row.content = []byte(content)
		row.digest = contentDigest(row.mode, row.content)
		row.keep, row.versions, row.expiresAt = v.keep, v.versions, v.expiresAt
		out = append(out, row)
	}
	return out, nil
}

// contentDigest is the desired digest of content written with mode: the
// SHA-256 of both, in hexadecimal.
func contentDigest(mode fs.FileMode, content []byte) string {
	h := sha256.New()
	h.Write([]byte(strconv.FormatUint(uint64(mode), 8)))
	h.Write([]byte{0})
	h.Write(content)
	return hex.EncodeToString(h.Sum(nil))
}

// record is step 4: inside the lease it writes the directories step 2 marked
// lost and makes the delivery table match c.desired. A desired row without a
// table row is inserted unless it should not exist or keeps the current
// state; a table row whose content is certain stays when its item keeps the
// current state; a table row whose desired row is deferred takes at most its
// reason; every other row takes the desired digest, and a row no desired row
// names takes the empty digest. A signing socket row keeps the socket it
// records, which is where the carrier last placed it, until a write records
// another.
func (e *convergeEngine) record(ctx context.Context, c *convergence) error {
	return e.inLease(ctx, c, func(tx *gorm.DB) error {
		if c.dirsChanged {
			encoded, err := encodeDirs(c.dirs)
			if err != nil {
				return err
			}
			if err = e.planRows(tx, c).Update("dirs", encoded).Error; err != nil {
				return fmt.Errorf("credential.delivery: recording the lost directories of %s:%s: %w", c.env.Kind, c.env.ID, err)
			}
		}
		var rows []deliveryRow
		if err := tx.Where("tenant_id = ? AND kind = ? AND id = ?", c.tenantID, c.env.Kind, c.env.ID).
			Find(&rows).Error; err != nil {
			return fmt.Errorf("credential.delivery: reading the deliveries of %s:%s: %w", c.env.Kind, c.env.ID, err)
		}
		existing := make(map[rowKey]deliveryRow, len(rows))
		for _, r := range rows {
			existing[rowKey{r.Class, r.Path}] = r
		}
		named := make(map[rowKey]bool, len(c.desired))
		for _, want := range c.desired {
			key := rowKey{want.class, want.path}
			named[key] = true
			have, ok := existing[key]
			switch {
			case want.deferred:
				if ok && want.reason != "" {
					if err := e.updateRow(tx, c, have, map[string]any{"reason": want.reason}); err != nil {
						return err
					}
				}
			case !ok && (want.digest == "" || want.keep):
			case !ok:
				if err := tx.Create(&deliveryRow{
					TenantID: tenant.ID(c.tenantID), Kind: c.env.Kind, ID: c.env.ID,
					Class: want.class, Path: want.path, Socket: want.socket, DesiredDigest: want.digest,
				}).Error; err != nil {
					return fmt.Errorf("credential.delivery: recording %s %s of %s:%s: %w", want.class, want.path, c.env.Kind, c.env.ID, err)
				}
			case want.keep && !have.Uncertain:
			default:
				socket := want.socket
				if want.class == classSocket && have.Socket != "" {
					socket = have.Socket
				}
				if err := e.setDesired(tx, c, have, want.digest, want.reason, socket); err != nil {
					return err
				}
			}
		}
		for key, have := range existing {
			if !named[key] {
				if err := e.setDesired(tx, c, have, "", have.Reason, have.Socket); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// setDesired writes digest into have's desired digest, socket into its socket
// and reason into its reason. A thing that should exist has no reason, except
// write-failed, which stays until the thing is delivered. It writes nothing
// when all of it already holds.
func (e *convergeEngine) setDesired(tx *gorm.DB, c *convergence, have deliveryRow, digest, reason, socket string) error {
	if digest != "" {
		reason = ""
		if have.Reason == reasonWriteFailed {
			reason = have.Reason
		}
	}
	if have.DesiredDigest == digest && have.Reason == reason && have.Socket == socket {
		return nil
	}
	return e.updateRow(tx, c, have, map[string]any{"desired_digest": digest, "reason": reason, "socket": socket})
}

// updateRow applies values to the delivery row have.
func (*convergeEngine) updateRow(tx *gorm.DB, c *convergence, have deliveryRow, values map[string]any) error {
	if err := tx.Model(&deliveryRow{}).
		Where("tenant_id = ? AND kind = ? AND id = ? AND class = ? AND path = ?",
			c.tenantID, c.env.Kind, c.env.ID, have.Class, have.Path).
		Updates(values).Error; err != nil {
		return fmt.Errorf("credential.delivery: recording %s %s of %s:%s: %w", have.Class, have.Path, c.env.Kind, c.env.ID, err)
	}
	return nil
}
