package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/audit/journal"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/tenant"
)

const exportRoute = "/api/v1/system/audit/export"

// A request with no identity is the 401 the admission and authorization layers
// write, answered before the guard is asked and before the table is read.
func TestNoIdentityOnTheExportIs401(t *testing.T) {
	r := newRig(t)
	w := r.doAnonymous(exportRoute)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
	if p := problemOf(t, w); p.Type != blankType {
		t.Errorf("the 401 carries the problem type %q, want the neutral default", p.Type)
	}
	if challenge := w.Header().Get("WWW-Authenticate"); !strings.Contains(challenge, `realm="public"`) {
		t.Errorf("the challenge is %q, want the realm the route was mounted on", challenge)
	}
	if asked := r.guard.askedFor(); len(asked) != 0 {
		t.Errorf("the guard was asked %v, want no question before the caller is read", asked)
	}
	if called := r.reader.recorded(); len(called) != 0 {
		t.Errorf("the table was read %v, want no read before the decision", called)
	}
}

// The export asks the guard the same question the list route asks, in the
// same platform domain.
func TestTheExportAsksForAuditReadInThePlatformDomain(t *testing.T) {
	r := newRig(t)
	if w := r.do(exportRoute); w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	if asked := r.guard.askedFor(); len(asked) != 1 || asked[0] != authz.PermissionAuditRead {
		t.Fatalf("the guard was asked %v, want just audit.read", asked)
	}
	if domains := r.guard.domainsAsked(); len(domains) != 1 || domains[0] != authz.PlatformDomain {
		t.Fatalf("the guard decided in %v, want the platform domain", domains)
	}
}

// A shape the route cannot read is a 400 carrying the capability's
// problem type, and it reaches the table for nothing.
func TestAnExportShapeRefusalComesBeforeTheRead(t *testing.T) {
	cases := map[string]string{
		"a time bound that is not RFC 3339":           exportRoute + "?since=yesterday",
		"an action that names nothing":                exportRoute + "?action=",
		"an outcome that names nothing":               exportRoute + "?outcome=",
		"an actor that names nothing":                 exportRoute + "?actor=",
		"a cursor on the export":                      exportRoute + "?cursor=10",
		"a limit on the export":                       exportRoute + "?limit=5",
		"a query parameter the route does not accept": exportRoute + "?nope=1",
	}
	for name, target := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			w := r.do(target)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", w.Code)
			}
			if p := problemOf(t, w); p.Type != typePrefix+badRequestCode {
				t.Errorf("problem type = %q, want %q", p.Type, typePrefix+badRequestCode)
			}
			if called := r.reader.recorded(); len(called) != 0 {
				t.Errorf("the table was read %v on a shape refusal, want no read", called)
			}
		})
	}
}

// The export writes one record view per line, page by page.
func TestTheExportStreamsEveryPageAsNDJSON(t *testing.T) {
	r := newRig(t)
	at := time.Date(2026, 3, 1, 9, 30, 0, 0, time.UTC)
	r.reader.script(
		stubPage{
			rows: []journal.Row{
				{ID: 9, Tenant: "alpha", OccurredAt: at, Actor: "alice", Source: "seam", Action: "a.update", Object: "orders/1", Outcome: "ok", Detail: map[string]string{"k": "v"}},
			},
			next: "7",
		},
		stubPage{
			rows: []journal.Row{
				{ID: 7, OccurredAt: at.Add(-time.Hour), Action: "a.create", Outcome: "ok"},
			},
		},
	)

	w := r.do(exportRoute + "?since=2026-03-01T00:00:00Z&until=2026-03-02T00:00:00Z&action=a.create&action=a.update&outcome=ok&actor=alice")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Content-Type"); got != exportMediaType {
		t.Errorf("Content-Type = %q, want %q", got, exportMediaType)
	}

	body := w.Body.String()
	if !strings.HasSuffix(body, "\n") {
		t.Errorf("the body does not end each line with a newline: %q", body)
	}
	lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("the export holds %d lines, want 2: %q", len(lines), body)
	}
	var first, second AuditAdminRecord
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("decoding the first line %q: %v", lines[0], err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatalf("decoding the second line %q: %v", lines[1], err)
	}
	if first.ID != "9" || first.Tenant != "alpha" || first.Detail["k"] != "v" {
		t.Errorf("the first line is %+v, want the first page's row as a record view", first)
	}
	if second.ID != "7" || second.Tenant != "" {
		t.Errorf("the second line is %+v, want the second page's row and an empty tenant", second)
	}
	if !strings.Contains(lines[0], `"actor_kind":""`) {
		t.Errorf("the exported line carries no empty actor_kind: %s", lines[0])
	}

	called := r.reader.recorded()
	if len(called) != 2 {
		t.Fatalf("the table was read %d time(s), want one read per page", len(called))
	}
	firstQuery, secondQuery := called[0].q, called[1].q
	if firstQuery.After != "" || secondQuery.After != "7" {
		t.Errorf("the reads started after %q and %q, want the start and then the cursor the first page returned",
			firstQuery.After, secondQuery.After)
	}
	if firstQuery.Limit != journal.MaxPageSize || secondQuery.Limit != journal.MaxPageSize {
		t.Errorf("the reads asked for %d and %d rows, want the read surface's maximum %d",
			firstQuery.Limit, secondQuery.Limit, journal.MaxPageSize)
	}
	for _, q := range []journal.Query{firstQuery, secondQuery} {
		if !q.Since.Equal(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)) {
			t.Errorf("since = %v, want the parsed lower bound on every page", q.Since)
		}
		if !q.Until.Equal(time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)) {
			t.Errorf("until = %v, want the parsed upper bound on every page", q.Until)
		}
		if strings.Join(q.Actions, ",") != "a.create,a.update" {
			t.Errorf("actions = %v, want the two given on every page", q.Actions)
		}
		if strings.Join(q.Outcomes, ",") != "ok" || strings.Join(q.Actors, ",") != "alice" {
			t.Errorf("outcomes/actors = %v/%v, want the values given on every page", q.Outcomes, q.Actors)
		}
	}

	if _, ok := tenant.FromContext(called[0].ctx); ok {
		t.Error("the read context carries a tenant, want a context marked to cross tenants")
	}
	if called[0].ctx == r.reqCtx {
		t.Error("the read was handed the request's own context, want one derived from it")
	}
}

// TestTheExportCarriesTheRecordedActorKind checks that every exported record
// view copies the row's recorded actor kind and keeps actor_kind present even
// when empty.
func TestTheExportCarriesTheRecordedActorKind(t *testing.T) {
	for _, c := range []struct {
		name string
		kind string
	}{
		{"service", "service"},
		{"user", "user"},
		{"empty", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			r.reader.rows = []journal.Row{{
				ID: 1, Actor: "alice", ActorKind: c.kind, Action: "a.update", Outcome: "ok",
			}}
			w := r.do(exportRoute)
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
			}
			lines := strings.Split(strings.TrimSuffix(w.Body.String(), "\n"), "\n")
			if len(lines) != 1 {
				t.Fatalf("the export holds %d line(s), want 1: %q", len(lines), w.Body.String())
			}
			var view AuditAdminRecord
			if err := json.Unmarshal([]byte(lines[0]), &view); err != nil {
				t.Fatalf("decoding the exported line %q: %v", lines[0], err)
			}
			if view.ActorKind != c.kind {
				t.Errorf("actor_kind = %q, want %q", view.ActorKind, c.kind)
			}
			var raw map[string]json.RawMessage
			if err := json.Unmarshal([]byte(lines[0]), &raw); err != nil {
				t.Fatalf("decoding the exported line %q: %v", lines[0], err)
			}
			value, ok := raw["actor_kind"]
			if !ok {
				t.Fatalf("the exported line carries no actor_kind member: %s", lines[0])
			}
			if want := `"` + c.kind + `"`; string(value) != want {
				t.Errorf("actor_kind is %s, want %s", value, want)
			}
		})
	}
}

type namedTenant struct {
	id   string
	name string
}

func (a namedTenant) NameOf(_ context.Context, id tenant.ID) (string, error) {
	if string(id) == a.id {
		return a.name, nil
	}
	return "", nil
}

// TestTheExportNamesTheTenantByNameNeverTheIdentifier holds the tenant
// column of an export file to the rule the list route follows.
func TestTheExportNamesTheTenantByNameNeverTheIdentifier(t *testing.T) {
	const (
		internalID = "ACME-INTERNAL"
		name       = "acme-public"
	)
	r := newRig(t)
	r.p.names = namedTenant{id: internalID, name: name}
	r.reader.script(stubPage{rows: []journal.Row{
		{ID: 1, Tenant: internalID, Action: "a.update", Outcome: "ok"},
	}})

	w := r.do(exportRoute)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if strings.Contains(body, internalID) {
		t.Errorf("the export carries the internal identifier: %s", body)
	}
	if !strings.Contains(body, name) {
		t.Errorf("the export does not carry the tenant name: %s", body)
	}
}

// The export names the download and forbids caching it.
func TestTheExportNamesTheFileAndForbidsCaching(t *testing.T) {
	r := newRig(t)
	before := time.Now().UTC().Add(-time.Minute)
	w := r.do(exportRoute)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}

	disposition, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
	if err != nil {
		t.Fatalf("parsing Content-Disposition %q: %v", w.Header().Get("Content-Disposition"), err)
	}
	if disposition != "attachment" {
		t.Errorf("disposition = %q, want an attachment", disposition)
	}
	name := params["filename"]
	if !strings.HasPrefix(name, "audit-records-") || !strings.HasSuffix(name, ".ndjson") {
		t.Fatalf("filename = %q, want audit-records-<instant>.ndjson", name)
	}
	stamp := strings.TrimSuffix(strings.TrimPrefix(name, "audit-records-"), ".ndjson")
	at, err := time.Parse(exportTimeLayout, stamp)
	if err != nil {
		t.Fatalf("the filename's instant %q is not %q: %v", stamp, exportTimeLayout, err)
	}
	if at.Before(before) {
		t.Errorf("the filename's instant is %v, want the export's own instant, not before %v", at, before)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
}

// A filter that matches nothing is a successful export with an empty body, not
// an error: a zero-row file is still a file.
func TestAnEmptyExportIsAnEmptySuccessfulBody(t *testing.T) {
	r := newRig(t)
	w := r.do(exportRoute)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	if w.Body.Len() != 0 {
		t.Errorf("the body is %q, want none", w.Body.String())
	}
	if got := w.Header().Get("Content-Type"); got != exportMediaType {
		t.Errorf("Content-Type = %q, want %q", got, exportMediaType)
	}
	if w.Header().Get("Content-Disposition") == "" {
		t.Error("the empty export carries no Content-Disposition, want the download name")
	}
}

// A first-page read failure happens before any byte is written, so it is still
// a status: a 503 with no problem type, and the cause only in the log.
func TestAFirstPageFailureIs503(t *testing.T) {
	r := newRig(t)
	r.reader.fail(errors.New("the table is gone"))
	w := r.do(exportRoute)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", w.Code)
	}
	if p := problemOf(t, w); p.Type != blankType {
		t.Errorf("the 503 carries the problem type %q, want the neutral default", p.Type)
	}
	if !strings.Contains(r.logs.String(), "the table is gone") {
		t.Errorf("the cause is not in the log: %q", r.logs.String())
	}
}

// A request the caller abandoned before the first page came back is not a
// dependency failure.
func TestAFirstPageReadCancelledByTheCallerIsNotAFailure(t *testing.T) {
	r := newRig(t)
	r.reader.fail(fmt.Errorf("reading: %w", context.Canceled))
	ctx, cancel := context.WithCancel(authntest.Context(t, context.Background()))
	cancel()
	w := r.send(exportRoute, ctx)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want the mapped 503", w.Code)
	}
	if logged := r.logs.String(); strings.Contains(logged, "level=ERROR") {
		t.Errorf("the log carries an error line for a cancelled request: %q", logged)
	}
}

// A failure after the first byte cannot change the status: the connection
// is abandoned, and the caller sees an incomplete file.
func TestAnExportFailureAfterTheFirstByteAbandonsTheConnection(t *testing.T) {
	r := newRig(t)
	r.reader.script(
		stubPage{
			rows: []journal.Row{{ID: 2, Action: "a.create", Outcome: "ok"}},
			next: "1",
		},
		stubPage{err: errors.New("the table went away mid-export")},
	)
	server := r.server(t)

	response, err := http.Get(server.URL + exportRoute + "?action=a.create")
	if err != nil {
		t.Fatalf("requesting the export: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: the failure came after the body started", response.StatusCode)
	}
	body, readErr := io.ReadAll(response.Body)
	if readErr == nil {
		t.Fatalf("the body ended without an error, want an incomplete download: %q", body)
	}
	if !strings.Contains(string(body), `"id":"2"`) {
		t.Errorf("the partial body %q does not hold the first page's row", body)
	}

	logged := r.logs.String()
	if !strings.Contains(logged, "the table went away mid-export") {
		t.Errorf("the cause is not in the log: %q", logged)
	}
	if !strings.Contains(logged, "rows=1") {
		t.Errorf("the log does not carry the rows that reached the caller: %q", logged)
	}
}

// The download name is written in UTC whatever zone the instant carries, so an
// export started on a non-UTC clock still names the file with its UTC instant.
func TestTheExportFileNameIsUTC(t *testing.T) {
	zone := time.FixedZone("UTC+8", 8*60*60)
	at := time.Date(2026, 10, 24, 18, 15, 0, 0, zone)
	if got, want := exportFileName(at), "audit-records-20261024T101500Z.ndjson"; got != want {
		t.Errorf("exportFileName(%v) = %q, want %q", at, got, want)
	}
}
