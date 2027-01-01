package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/db"
)

// shapeAuditWriter records what is written to it. It stands in for the audit
// capability.
type shapeAuditWriter struct {
	mu      sync.Mutex
	entries []audit.Entry
	// live holds, for each entry, whether the context it was written under was
	// still live.
	live []bool
	err  error
}

func (w *shapeAuditWriter) Record(ctx context.Context, e audit.Entry) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.entries = append(w.entries, e)
	w.live = append(w.live, ctx.Err() == nil)
	return w.err
}

func (w *shapeAuditWriter) written() []audit.Entry {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.entries)
}

// maskedDetailKeys is the set of detail keys the audit journal masks; it is
// copied from pkg/audit/journal/redact.go.
var maskedDetailKeys = []string{"password", "secret", "token", "credential", "authorization"}

var (
	auditActionName  = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)+$`)
	auditOutcomeName = regexp.MustCompile(`^[a-z0-9-]+$`)
)

// auditedDelivery builds a delivery whose audit writes go to w and whose logger
// writes JSON lines to logs.
func auditedDelivery(t *testing.T, w audit.Audit, logs *bytes.Buffer) *deliverer {
	t.Helper()
	d, err := newDelivery(deps{
		Dialect: db.SQLite,
		Audit:   w,
		Logger:  slog.New(slog.NewJSONHandler(logs, nil)),
	})
	if err != nil {
		t.Fatalf("newDelivery: %v", err)
	}
	return d
}

func logLines(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	var lines []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("log line %q is not JSON: %v", line, err)
		}
		lines = append(lines, m)
	}
	return lines
}

// TestAnswerAuditRecords checks that each of the three results writes one row
// with the action, the object and the outcome of its result, the sorted
// aliases, the host and the helper item, and that the row is written even when
// the caller's context has ended.
func TestAnswerAuditRecords(t *testing.T) {
	tests := []struct {
		result  answerResult
		outcome string
	}{
		{answerGiven, "success"},
		{answerNone, "no-credential"},
		{answerUnavailable, "failed"},
	}
	for _, tc := range tests {
		t.Run(string(tc.result), func(t *testing.T) {
			w := &shapeAuditWriter{}
			var logs bytes.Buffer
			d := auditedDelivery(t, w, &logs)
			aliases := []string{"zeta", "alpha"}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			d.answers.record(ctx, credential.Holder{Kind: "sandbox", ID: "env-1"}, answerRecord{
				Path:     "/usr/local/bin/git-credential-speed",
				Protocol: "git-credential",
				Aliases:  aliases,
				Host:     "github.com",
				Result:   tc.result,
			})

			got := w.written()
			if len(got) != 1 {
				t.Fatalf("%d audit rows written, want 1", len(got))
			}
			e := got[0]
			if e.Action != "credential.delivery.helper.answered" {
				t.Errorf("Action = %q", e.Action)
			}
			if e.Object != "sandbox:env-1" {
				t.Errorf("Object = %q, want %q", e.Object, "sandbox:env-1")
			}
			if e.Outcome != tc.outcome {
				t.Errorf("Outcome = %q, want %q", e.Outcome, tc.outcome)
			}
			if e.Purpose != "" {
				t.Errorf("Purpose = %q, want none", e.Purpose)
			}
			want := map[string]string{
				"path":     "/usr/local/bin/git-credential-speed",
				"protocol": "git-credential",
				"aliases":  "alpha,zeta",
				"host":     "github.com",
			}
			if !maps.Equal(e.Detail, want) {
				t.Errorf("Detail = %v, want %v", e.Detail, want)
			}
			if !slices.Equal(aliases, []string{"zeta", "alpha"}) {
				t.Errorf("the record's aliases were reordered to %v", aliases)
			}
			if live := w.live[0]; !live {
				t.Error("the row was written under the caller's ended context")
			}
			if lines := logLines(t, &logs); len(lines) != 0 {
				t.Errorf("a successful write logged %v", lines)
			}
		})
	}
}

// TestAnswerAuditOmitsEmptyDetail checks that a call with no alias and no host
// writes neither key.
func TestAnswerAuditOmitsEmptyDetail(t *testing.T) {
	w := &shapeAuditWriter{}
	var logs bytes.Buffer
	d := auditedDelivery(t, w, &logs)

	d.answers.record(context.Background(), credential.Holder{Kind: "local", ID: "e"}, answerRecord{
		Path: "/bin/helper", Protocol: "plain", Result: answerNone,
	})

	got := w.written()
	if len(got) != 1 {
		t.Fatalf("%d audit rows written, want 1", len(got))
	}
	want := map[string]string{"path": "/bin/helper", "protocol": "plain"}
	if !maps.Equal(got[0].Detail, want) {
		t.Errorf("Detail = %v, want %v", got[0].Detail, want)
	}
}

// TestAnswerAuditDetailKeysUnmasked checks that no detail key the row can carry
// is one the audit journal masks.
func TestAnswerAuditDetailKeysUnmasked(t *testing.T) {
	w := &shapeAuditWriter{}
	var logs bytes.Buffer
	d := auditedDelivery(t, w, &logs)

	d.answers.record(context.Background(), credential.Holder{Kind: "local", ID: "e"}, answerRecord{
		Path: "/bin/helper", Protocol: "git-credential", Aliases: []string{"a"}, Host: "h", Result: answerGiven,
		Reason: reasonUnavailable,
	})

	got := w.written()
	if len(got) != 1 || len(got[0].Detail) != 5 {
		t.Fatalf("written = %v, want one row with all five detail keys", got)
	}
	for key := range got[0].Detail {
		if slices.Contains(maskedDetailKeys, key) {
			t.Errorf("detail key %q is masked by the audit journal", key)
		}
	}
}

// TestAnswerAuditWithoutAudit checks that a delivery without the audit
// capability writes nothing, logs nothing and does not fail.
func TestAnswerAuditWithoutAudit(t *testing.T) {
	var logs bytes.Buffer
	d := auditedDelivery(t, nil, &logs)

	d.answers.record(context.Background(), credential.Holder{Kind: "local", ID: "e"}, answerRecord{
		Path: "/bin/helper", Protocol: "plain", Result: answerGiven,
	})

	if lines := logLines(t, &logs); len(lines) != 0 {
		t.Errorf("logged %v, want nothing", lines)
	}
}

// TestAnswerAuditWriteFailure checks that a row that cannot be written is
// logged once as an Error with the environment and the cause, without the
// detail, and that the caller sees nothing.
func TestAnswerAuditWriteFailure(t *testing.T) {
	cause := errors.New("journal is full")
	w := &shapeAuditWriter{err: cause}
	var logs bytes.Buffer
	d := auditedDelivery(t, w, &logs)

	d.answers.record(context.Background(), credential.Holder{Kind: "sandbox", ID: "env-9"}, answerRecord{
		Path: "/bin/helper", Protocol: "plain", Host: "private.example", Result: answerGiven,
	})

	lines := logLines(t, &logs)
	if len(lines) != 1 {
		t.Fatalf("%d lines logged, want 1: %v", len(lines), lines)
	}
	line := lines[0]
	if line["level"] != "ERROR" {
		t.Errorf("level = %v, want ERROR", line["level"])
	}
	if line["kind"] != "sandbox" || line["environment_id"] != "env-9" || line["cause"] != cause.Error() {
		t.Errorf("fields = %v, want kind, environment_id and cause", line)
	}
	if strings.Contains(logs.String(), "private.example") {
		t.Error("the log line carries the request's host")
	}
}

// TestAnswerAuditVocabulary checks that the vocabulary declares the action the
// row writes and the outcome the module defines, under the audit module's
// character rules, and that every outcome the row can carry is declared by
// this module or is a general one.
func TestAnswerAuditVocabulary(t *testing.T) {
	v := vocabulary()
	if len(v.Actions) != 1 || len(v.Outcomes) != 1 {
		t.Fatalf("vocabulary = %+v, want one action and one outcome", v)
	}
	action, outcome := v.Actions[0], v.Outcomes[0]
	if action.Name != "credential.delivery.helper.answered" ||
		action.TitleKey != "credential.delivery.helper.answered.title" {
		t.Errorf("action = %+v", action)
	}
	if outcome.Name != "no-credential" || outcome.TitleKey != "credential.delivery.outcome.no-credential" ||
		outcome.Kind != audit.OutcomeKindOther {
		t.Errorf("outcome = %+v", outcome)
	}
	if !auditActionName.MatchString(action.Name) {
		t.Errorf("action name %q breaks the audit module's rule", action.Name)
	}
	if !auditOutcomeName.MatchString(outcome.Name) {
		t.Errorf("outcome name %q breaks the audit module's rule", outcome.Name)
	}

	w := &shapeAuditWriter{}
	var logs bytes.Buffer
	d := auditedDelivery(t, w, &logs)
	for _, r := range []answerResult{answerGiven, answerNone, answerUnavailable} {
		d.answers.record(context.Background(), credential.Holder{Kind: "k", ID: "i"}, answerRecord{Path: "/p", Protocol: "plain", Result: r})
	}
	general := []string{audit.OutcomeSuccess, audit.OutcomeFailed}
	for _, e := range w.written() {
		if e.Action != action.Name {
			t.Errorf("a row was written under %q, which the vocabulary does not declare", e.Action)
		}
		if e.Outcome != outcome.Name && !slices.Contains(general, e.Outcome) {
			t.Errorf("a row carries the outcome %q, which nobody declares", e.Outcome)
		}
	}
}
