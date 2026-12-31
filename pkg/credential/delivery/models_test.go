package delivery

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	tablesTestTenant  tenant.ID = "acme"
	tablesOtherTenant tenant.ID = "globex"
)

const tablesSecretPlan = "tables-secret-plan"

const tablesNow int64 = 1_700_000_000_123

// tablesRootSentinels are the sentinels of the root package; a column that
// does not decode must wrap none of them.
var tablesRootSentinels = []error{
	credential.ErrNotFound, credential.ErrInvalidUse, credential.ErrInvalidSpec, credential.ErrNameTaken,
	credential.ErrUnknownKind, credential.ErrNotPermitted, credential.ErrUnavailable, credential.ErrInUse,
	credential.ErrQuotaExceeded, credential.ErrAccountChange, credential.ErrUnsupported, credential.ErrPending,
	credential.ErrAuthFailed, credential.ErrUpstream, credential.ErrAddressNotAllowed, credential.ErrUnknownKey,
	credential.ErrRejected, credential.ErrBadParams,
}

func tablesMustEncode(t *testing.T, text string, err error) string {
	t.Helper()
	if err != nil {
		t.Fatalf("encoding a column: %v", err)
	}
	return text
}

func tablesDirs() []dirRecord {
	return []dirRecord{
		{Alias: "gh", Credential: "c1", Target: "/home/agent/.config/gh", Placed: true, Deleted: true, Notified: true},
		{Alias: "aws", Credential: "c2", Target: "/home/agent/.aws", Reason: "unavailable"},
	}
}

// tablesPlanRow builds a plan row that fills every column.
func tablesPlanRow(t *testing.T, tenantID tenant.ID, kind, id string) planRow {
	t.Helper()
	dirs, err := encodeDirs(tablesDirs())
	return planRow{
		TenantID:     tenantID,
		Kind:         kind,
		ID:           id,
		Plan:         `{"items":[{"env":"TOKEN","value":"` + tablesSecretPlan + `"}]}`,
		Dirs:         tablesMustEncode(t, dirs, err),
		Withdrawn:    true,
		RunUID:       new(int64(1000)),
		RunGID:       new(int64(1001)),
		LeaseHolder:  "lease-1",
		LeaseUntil:   new(tablesNow + 1),
		PlanVersion:  7,
		Converged:    new(int64(42)),
		ConvergeAt:   new(tablesNow + 2),
		Rewrite:      true,
		ConfigDigest: "sha256:cfg",
	}
}

// tablesBarePlanRow builds a plan row of only the required columns: every
// nullable column NULL and the encrypted column empty.
func tablesBarePlanRow(tenantID tenant.ID, kind, id string) planRow {
	return planRow{TenantID: tenantID, Kind: kind, ID: id}
}

// tablesDeliveryRow builds a delivery row that fills every column.
func tablesDeliveryRow(t *testing.T, tenantID tenant.ID, kind, id, class, path string) deliveryRow {
	t.Helper()
	versions, err := encodeVersions(map[string]int64{"gh": 3, "aws": 5})
	return deliveryRow{
		TenantID:        tenantID,
		Kind:            kind,
		ID:              id,
		Class:           class,
		Path:            path,
		Socket:          "/run/agent/ssh.sock",
		DesiredDigest:   "sha256:want",
		WrittenDigest:   "sha256:have",
		Writing:         true,
		Uncertain:       true,
		Versions:        tablesMustEncode(t, versions, err),
		ExpiresAt:       new(tablesNow + 3),
		Reason:          "write-failed",
		FailureNotified: true,
	}
}

// tablesBareDeliveryRow builds a delivery row of only the required columns.
func tablesBareDeliveryRow(tenantID tenant.ID, kind, id, class, path string) deliveryRow {
	return deliveryRow{TenantID: tenantID, Kind: kind, ID: id, Class: class, Path: path}
}

func tablesCreate(t *testing.T, database deliveryDatabase, value any) error {
	t.Helper()
	return database.session(t).Create(value).Error
}

// tablesCreateRecorded inserts value and returns the errors of the statements
// that failed on the way together with the insert's own error.
func tablesCreateRecorded(t *testing.T, database deliveryDatabase, value any) ([]error, error) {
	t.Helper()
	rec := &sqlErrorRecorder{}
	err := database.session(t).Session(&gorm.Session{Logger: rec}).Create(value).Error
	return rec.failures(), err
}

func tablesExpectDuplicate(t *testing.T, database deliveryDatabase, what string, value any) {
	t.Helper()
	failed, err := tablesCreateRecorded(t, database, value)
	if !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Errorf("%s: %v, want a duplicate key", what, err)
	}
	if len(failed) != 1 || !errors.Is(failed[0], gorm.ErrDuplicatedKey) {
		t.Errorf("%s: the refused row failed %v, want one statement failing with gorm.ErrDuplicatedKey", what, failed)
	}
}

func tablesExpectCheckViolation(t *testing.T, database deliveryDatabase, what string, value any) {
	t.Helper()
	failed, err := tablesCreateRecorded(t, database, value)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "check") {
		t.Errorf("%s: %v, want a check constraint violation", what, err)
	}
	if len(failed) != 1 {
		t.Errorf("%s: %d statements failed, want exactly the insert", what, len(failed))
	}
}

func tablesMustCreate(t *testing.T, database deliveryDatabase, what string, value any) {
	t.Helper()
	if err := tablesCreate(t, database, value); err != nil {
		t.Fatalf("inserting %s: %v", what, err)
	}
}

// tablesTake reads the one row of type T the handle's table holds.
func tablesTake[T any](tx *gorm.DB) (any, error) {
	var row T
	err := tx.Take(&row).Error
	return row, err
}

// primaryKeyOf lists the columns of the table's primary key in key order, as
// the engine's catalog reports them.
func primaryKeyOf(t *testing.T, database deliveryDatabase, table string) []string {
	t.Helper()
	var query string
	switch database.Dialect() {
	case db.SQLite:
		query = "SELECT name FROM pragma_table_info(?) WHERE pk > 0 ORDER BY pk"
	case db.Postgres:
		query = "SELECT k.column_name FROM information_schema.table_constraints c " +
			"JOIN information_schema.key_column_usage k ON k.constraint_schema = c.constraint_schema " +
			"AND k.constraint_name = c.constraint_name AND k.table_name = c.table_name " +
			"WHERE c.constraint_type = 'PRIMARY KEY' AND c.table_schema = current_schema() AND c.table_name = ? " +
			"ORDER BY k.ordinal_position"
	default:
		t.Fatalf("no primary key query for the dialect %q", database.Dialect())
	}
	var columns []string
	if err := database.session(t).Raw(query, table).Scan(&columns).Error; err != nil {
		t.Fatalf("reading the primary key of %s: %v", table, err)
	}
	return columns
}

// TestMigrationsApply checks that the migrations create the two tables with
// exactly the expected columns, that each accepts NULL only where the design
// allows it, that each row model matches its table, that each primary key is
// on exactly the expected columns in order, and that no index beyond the keys
// is created.
func TestMigrationsApply(t *testing.T) {
	type table struct {
		columns  []string
		nullable []string
		key      []string
		model    any
	}
	tables := map[string]table{
		plansTable: {
			columns: []string{
				"tenant_id", "kind", "id", "plan", "dirs", "withdrawn", "run_uid", "run_gid", "lease_holder",
				"lease_until", "plan_version", "converged", "converge_at", "rewrite", "config_digest",
			},
			nullable: []string{"run_uid", "run_gid", "lease_until", "converged", "converge_at"},
			key:      []string{"tenant_id", "kind", "id"},
			model:    &planRow{},
		},
		deliveriesTable: {
			columns: []string{
				"tenant_id", "kind", "id", "class", "path", "socket", "desired_digest", "written_digest", "writing",
				"uncertain", "versions", "expires_at", "reason", "failure_notified",
			},
			nullable: []string{"expires_at"},
			key:      []string{"tenant_id", "kind", "id", "class", "path"},
			model:    &deliveryRow{},
		},
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openDeliveryDatabase(t, e)
		for name, want := range tables {
			got := columnsOf(t, database, name)
			gotNames := make([]string, 0, len(got))
			for column := range got {
				gotNames = append(gotNames, column)
			}
			slices.Sort(gotNames)
			expected := slices.Sorted(slices.Values(want.columns))
			if !slices.Equal(gotNames, expected) {
				t.Errorf("table %s has the columns %v, want %v", name, gotNames, expected)
			}
			for column, nullable := range got {
				if wantNullable := slices.Contains(want.nullable, column); nullable != wantNullable {
					t.Errorf("column %s.%s accepts NULL: %v, want %v", name, column, nullable, wantNullable)
				}
			}

			stmt := &gorm.Statement{DB: database.DB()}
			if err := stmt.Parse(want.model); err != nil {
				t.Fatalf("parsing the model of %s: %v", name, err)
			}
			modelColumns := slices.Sorted(slices.Values(stmt.Schema.DBNames))
			if !slices.Equal(modelColumns, expected) {
				t.Errorf("the model of %s maps the columns %v, want %v", name, modelColumns, expected)
			}
			if got := stmt.Schema.Table; got != name {
				t.Errorf("the model of %s names the table %q", name, got)
			}
		}
		for name, want := range tables {
			indexes, err := database.DB().Migrator().GetIndexes(want.model)
			if err != nil {
				t.Fatalf("reading the indexes of %s: %v", name, err)
			}
			for _, index := range indexes {
				if primary, _ := index.PrimaryKey(); !primary {
					t.Errorf("table %s has the unexpected index %s", name, index.Name())
				}
			}
			if got := primaryKeyOf(t, database, name); !slices.Equal(got, want.key) {
				t.Errorf("table %s has the primary key %v, want %v", name, got, want.key)
			}
		}
	})
}

// TestPlanColumnEncrypted checks that the plan is stored as ciphertext that
// holds neither the plaintext nor its base64 form, reads back intact, refuses
// NULL, and that an empty plan round-trips, while the control columns stay
// plain.
func TestPlanColumnEncrypted(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openDeliveryDatabase(t, e)
		row := tablesPlanRow(t, tablesTestTenant, "sandbox", "sbx-1")
		tablesMustCreate(t, database, "the plan row", &row)

		raw := func(column string) string {
			t.Helper()
			var text string
			err := database.session(t).Raw("SELECT " + column + " FROM " + plansTable).Row().Scan(&text)
			if err != nil {
				t.Fatalf("reading %s.%s raw: %v", plansTable, column, err)
			}
			return text
		}
		stored := raw("plan")
		if stored == "" {
			t.Errorf("%s.plan holds an empty string, want ciphertext", plansTable)
		}
		for _, plain := range []string{tablesSecretPlan, base64.StdEncoding.EncodeToString([]byte(tablesSecretPlan))} {
			if strings.Contains(stored, plain) {
				t.Errorf("%s.plan holds the plaintext %q: %q", plansTable, plain, stored)
			}
		}
		if got := raw("config_digest"); got != row.ConfigDigest {
			t.Errorf("%s.config_digest holds %q, want the plain value", plansTable, got)
		}
		if got := raw("dirs"); got != row.Dirs {
			t.Errorf("%s.dirs holds %q, want the plain value", plansTable, got)
		}

		var back planRow
		if err := database.session(t).Take(&back).Error; err != nil {
			t.Fatal(err)
		}
		if back.Plan != row.Plan {
			t.Errorf("the sealed plan reads back as %q, want %q", back.Plan, row.Plan)
		}

		rec := &sqlErrorRecorder{}
		err := database.session(t).Session(&gorm.Session{Logger: rec}).
			Exec("UPDATE " + plansTable + " SET plan = NULL").Error
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "null") || len(rec.failures()) != 1 {
			t.Errorf("%s.plan did not refuse NULL as a not-null violation: %v, %d failed statements", plansTable, err, len(rec.failures()))
		}

		bare := tablesBarePlanRow(tablesTestTenant, "sandbox", "sbx-2")
		tablesMustCreate(t, database, "the plan row without a plan", &bare)
		var empty planRow
		if err = database.session(t).Where("id = ?", "sbx-2").Take(&empty).Error; err != nil {
			t.Fatal(err)
		}
		if empty.Plan != "" {
			t.Errorf("a row without a plan reads back %q, want the empty string", empty.Plan)
		}
	})
}

// TestDeliveryKey checks the keys of both tables: a plan is one row per
// environment, a delivery is one row per environment, class and path, the same
// path under another class coexists, and another tenant is never constrained.
func TestDeliveryKey(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openDeliveryDatabase(t, e)

		plan := tablesBarePlanRow(tablesTestTenant, "sandbox", "sbx-1")
		tablesMustCreate(t, database, "a plan", &plan)
		tablesExpectDuplicate(t, database, "a second plan of one environment", new(tablesBarePlanRow(tablesTestTenant, "sandbox", "sbx-1")))
		tablesExpectDuplicate(t, database, "a second plan of one environment that differs outside the key",
			new(tablesPlanRow(t, tablesTestTenant, "sandbox", "sbx-1")))
		for _, row := range []planRow{
			tablesBarePlanRow(tablesTestTenant, "sandbox", "sbx-2"),
			tablesBarePlanRow(tablesTestTenant, "host", "sbx-1"),
			tablesBarePlanRow(tablesOtherTenant, "sandbox", "sbx-1"),
		} {
			if err := tablesCreate(t, database, &row); err != nil {
				t.Errorf("the plan of %s/%s/%s was refused: %v", row.TenantID, row.Kind, row.ID, err)
			}
		}

		const path = "/home/agent/.netrc"
		file := tablesBareDeliveryRow(tablesTestTenant, "sandbox", "sbx-1", classFile, path)
		tablesMustCreate(t, database, "a file row", &file)
		tablesExpectDuplicate(t, database, "a second file row at one path",
			new(tablesBareDeliveryRow(tablesTestTenant, "sandbox", "sbx-1", classFile, path)))

		socket := tablesBareDeliveryRow(tablesTestTenant, "sandbox", "sbx-1", classSocket, path)
		socket.Socket = "/run/agent/ssh.sock"
		tablesMustCreate(t, database, "a socket row at the path of the file row", &socket)
		tablesExpectDuplicate(t, database, "a second socket row at one path", new(socket))
		elsewhere := tablesDeliveryRow(t, tablesTestTenant, "sandbox", "sbx-1", classSocket, path)
		elsewhere.Socket = "/run/agent/other.sock"
		tablesExpectDuplicate(t, database, "a second socket row at one path with another socket and other values", &elsewhere)

		for _, row := range []deliveryRow{
			tablesBareDeliveryRow(tablesTestTenant, "sandbox", "sbx-1", classHelper, path),
			tablesBareDeliveryRow(tablesTestTenant, "sandbox", "sbx-1", classConf, path),
			tablesBareDeliveryRow(tablesTestTenant, "sandbox", "sbx-1", classFile, path+"2"),
			tablesBareDeliveryRow(tablesTestTenant, "sandbox", "sbx-2", classFile, path),
			tablesBareDeliveryRow(tablesTestTenant, "host", "sbx-1", classFile, path),
			tablesBareDeliveryRow(tablesOtherTenant, "sandbox", "sbx-1", classFile, path),
			tablesBareDeliveryRow(tablesOtherTenant, "sandbox", "sbx-1", classSocket, path),
		} {
			if err := tablesCreate(t, database, &row); err != nil {
				t.Errorf("the delivery %s/%s/%s %s %s was refused: %v", row.TenantID, row.Kind, row.ID, row.Class, row.Path, err)
			}
		}

		var count int64
		if err := database.session(t).Model(&deliveryRow{}).Where("tenant_id = ?", tablesTestTenant).Count(&count).Error; err != nil || count != 7 {
			t.Errorf("tenant %s holds %d delivery rows, %v; want 7", tablesTestTenant, count, err)
		}
	})
}

// TestDeliveryClassClosed checks that a delivery's class is one of the four
// known values and that nothing else is stored.
func TestDeliveryClassClosed(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openDeliveryDatabase(t, e)
		for _, class := range []string{"directory", "File", "", "sockets"} {
			row := tablesBareDeliveryRow(tablesTestTenant, "sandbox", "sbx-1", class, "/p")
			tablesExpectCheckViolation(t, database, "a delivery of the class "+class, &row)
		}
		for _, class := range []string{classFile, classHelper, classConf, classSocket} {
			row := tablesBareDeliveryRow(tablesTestTenant, "sandbox", "sbx-1", class, "/p")
			tablesMustCreate(t, database, "a delivery of the class "+class, &row)
		}
		var count int64
		if err := database.session(t).Model(&deliveryRow{}).Count(&count).Error; err != nil || count != 4 {
			t.Errorf("the table holds %d rows, %v; want the four valid ones", count, err)
		}
	})
}

// TestRowCodecs checks that every row type round-trips through its table, that
// an absent value and an empty collection stay distinct after encoding, and
// that undecodable columns are internal errors.
func TestRowCodecs(t *testing.T) {
	t.Run("rows round trip", func(t *testing.T) {
		forEachEngine(t, func(t *testing.T, e engine) {
			database := openDeliveryDatabase(t, e)
			plan := tablesPlanRow(t, tablesTestTenant, "sandbox", "sbx-1")
			delivery := tablesDeliveryRow(t, tablesTestTenant, "sandbox", "sbx-1", classSocket, "/home/agent/ssh")
			roundTrips := []struct {
				name string
				row  any
				read func(tx *gorm.DB) (any, error)
			}{
				{"plan", &plan, tablesTake[planRow]},
				{"delivery", &delivery, tablesTake[deliveryRow]},
			}
			for _, c := range roundTrips {
				tablesMustCreate(t, database, c.name, c.row)
				got, err := c.read(database.session(t))
				if err != nil {
					t.Errorf("reading the %s row: %v", c.name, err)
					continue
				}
				if want := reflect.ValueOf(c.row).Elem().Interface(); !reflect.DeepEqual(got, want) {
					t.Errorf("the %s row reads back as\n%+v\nwant\n%+v", c.name, got, want)
				}
			}

			var storedPlan planRow
			if err := database.session(t).Take(&storedPlan).Error; err != nil {
				t.Fatal(err)
			}
			dirs, err := decodeDirs("sandbox:sbx-1", storedPlan.Dirs)
			if err != nil || !reflect.DeepEqual(dirs, tablesDirs()) {
				t.Errorf("dirs decode to %+v, %v; want %+v", dirs, err, tablesDirs())
			}
			var storedDelivery deliveryRow
			if err = database.session(t).Take(&storedDelivery).Error; err != nil {
				t.Fatal(err)
			}
			versions, err := decodeVersions("sandbox:sbx-1", storedDelivery.Versions)
			if err != nil || !reflect.DeepEqual(versions, map[string]int64{"gh": 3, "aws": 5}) {
				t.Errorf("versions decode to %v, %v", versions, err)
			}

			bound := database.DB().WithContext(database.enter(t, string(tablesTestTenant)))
			var inTenant planRow
			if err = bound.Where("id = ?", "sbx-1").Take(&inTenant).Error; err != nil {
				t.Errorf("reading the plan from inside its tenant: %v", err)
			}
			other := database.DB().WithContext(database.enter(t, string(tablesOtherTenant)))
			var elsewhere planRow
			if err = other.Where("id = ?", "sbx-1").Take(&elsewhere).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Errorf("reading the plan from another tenant: %v, want gorm.ErrRecordNotFound", err)
			}
		})
	})

	t.Run("bare rows round trip", func(t *testing.T) {
		forEachEngine(t, func(t *testing.T, e engine) {
			database := openDeliveryDatabase(t, e)
			plan := tablesBarePlanRow(tablesTestTenant, "sandbox", "sbx-1")
			delivery := tablesBareDeliveryRow(tablesTestTenant, "sandbox", "sbx-1", classFile, "/p")
			tablesMustCreate(t, database, "the bare plan", &plan)
			tablesMustCreate(t, database, "the bare delivery", &delivery)
			gotPlan, err := tablesTake[planRow](database.session(t))
			if err != nil || !reflect.DeepEqual(gotPlan, plan) {
				t.Errorf("the bare plan reads back as %+v, %v; want %+v", gotPlan, err, plan)
			}
			gotDelivery, err := tablesTake[deliveryRow](database.session(t))
			if err != nil || !reflect.DeepEqual(gotDelivery, delivery) {
				t.Errorf("the bare delivery reads back as %+v, %v; want %+v", gotDelivery, err, delivery)
			}
			if got := gotPlan.(planRow); got.RunUID != nil || got.LeaseUntil != nil || got.Converged != nil || got.ConvergeAt != nil {
				t.Errorf("the bare plan has a non-NULL nullable column: %+v", got)
			}
		})
	})

	t.Run("dirs keep what the failure event needs", func(t *testing.T) {
		text, err := encodeDirs([]dirRecord{{Alias: "gh", Notified: true}, {Alias: "aws"}})
		if err != nil {
			t.Fatal(err)
		}
		got, err := decodeDirs("e", text)
		if err != nil || len(got) != 2 || !got[0].Notified || got[1].Notified {
			t.Errorf("dirs decode to %+v, %v; want the notified flag kept per directory", got, err)
		}
		for _, key := range []string{`"alias"`, `"credential"`, `"target"`, `"placed"`, `"reason"`, `"deleted"`, `"notified"`} {
			if !strings.Contains(text, key) {
				t.Errorf("the encoded dirs %s lack the key %s", text, key)
			}
		}
	})

	t.Run("an absent value and an empty collection stay distinct", func(t *testing.T) {
		if text, err := encodeDirs(nil); err != nil || text != "" {
			t.Errorf("nil dirs encode as %q, %v; want the empty string", text, err)
		}
		emptyDirs, err := encodeDirs([]dirRecord{})
		if err != nil || emptyDirs != "[]" {
			t.Errorf("empty dirs encode as %q, %v; want []", emptyDirs, err)
		}
		if got, decodeErr := decodeDirs("e", ""); decodeErr != nil || got != nil {
			t.Errorf("the empty string decodes to %#v, %v; want nil", got, decodeErr)
		}
		if got, decodeErr := decodeDirs("e", emptyDirs); decodeErr != nil || got == nil || len(got) != 0 {
			t.Errorf("[] decodes to %#v, %v; want a non-nil empty list", got, decodeErr)
		}

		if text, versionsErr := encodeVersions(nil); versionsErr != nil || text != "" {
			t.Errorf("nil versions encode as %q, %v; want the empty string", text, versionsErr)
		}
		emptyVersions, err := encodeVersions(map[string]int64{})
		if err != nil || emptyVersions != "{}" {
			t.Errorf("empty versions encode as %q, %v; want {}", emptyVersions, err)
		}
		if got, decodeErr := decodeVersions("e", ""); decodeErr != nil || got != nil {
			t.Errorf("the empty string decodes to %#v, %v; want nil", got, decodeErr)
		}
		if got, decodeErr := decodeVersions("e", emptyVersions); decodeErr != nil || got == nil || len(got) != 0 {
			t.Errorf("{} decodes to %#v, %v; want a non-nil empty map", got, decodeErr)
		}

		forEachEngine(t, func(t *testing.T, e engine) {
			database := openDeliveryDatabase(t, e)
			absent := tablesBarePlanRow(tablesTestTenant, "sandbox", "absent")
			present := tablesBarePlanRow(tablesTestTenant, "sandbox", "present")
			present.Dirs = emptyDirs
			noVersions := tablesBareDeliveryRow(tablesTestTenant, "sandbox", "e", classFile, "/absent")
			withVersions := tablesBareDeliveryRow(tablesTestTenant, "sandbox", "e", classFile, "/present")
			withVersions.Versions = emptyVersions
			for name, row := range map[string]any{
				"the plan without dirs": &absent, "the plan with empty dirs": &present,
				"the delivery without versions": &noVersions, "the delivery with empty versions": &withVersions,
			} {
				tablesMustCreate(t, database, name, row)
			}
			var plans []planRow
			if err := database.session(t).Order("id").Find(&plans).Error; err != nil || len(plans) != 2 {
				t.Fatalf("reading the plans: %v, %d rows", err, len(plans))
			}
			if plans[0].Dirs != "" || plans[1].Dirs != "[]" {
				t.Errorf("the dirs read back as %q and %q, want the empty string and []", plans[0].Dirs, plans[1].Dirs)
			}
			var deliveries []deliveryRow
			if err := database.session(t).Order("path").Find(&deliveries).Error; err != nil || len(deliveries) != 2 {
				t.Fatalf("reading the deliveries: %v, %d rows", err, len(deliveries))
			}
			if deliveries[0].Versions != "" || deliveries[1].Versions != "{}" {
				t.Errorf("the versions read back as %q and %q, want the empty string and {}", deliveries[0].Versions, deliveries[1].Versions)
			}
		})
	})

	t.Run("a column that does not decode is an internal error", func(t *testing.T) {
		damaged := map[string]error{}
		_, damaged["dirs: not json"] = decodeDirs("sandbox:sbx-1", "{not json")
		_, damaged["dirs: an object"] = decodeDirs("sandbox:sbx-1", `{}`)
		_, damaged["dirs: an alias that is a number"] = decodeDirs("sandbox:sbx-1", `[{"alias":1}]`)
		_, damaged["dirs: a flag that is text"] = decodeDirs("sandbox:sbx-1", `[{"placed":"yes"}]`)
		_, damaged["versions: not json"] = decodeVersions("sandbox:sbx-1", "[")
		_, damaged["versions: a list"] = decodeVersions("sandbox:sbx-1", `["a"]`)
		_, damaged["versions: a version that is text"] = decodeVersions("sandbox:sbx-1", `{"a":"x"}`)
		_, damaged["versions: a fractional version"] = decodeVersions("sandbox:sbx-1", `{"a":1.5}`)
		for name, err := range damaged {
			if err == nil {
				t.Errorf("%s: the damaged column decoded", name)
				continue
			}
			for _, sentinel := range tablesRootSentinels {
				if errors.Is(err, sentinel) {
					t.Errorf("%s: the decode failure wraps the sentinel %v", name, sentinel)
				}
			}
			var syntax *json.SyntaxError
			var mismatch *json.UnmarshalTypeError
			if !errors.As(err, &syntax) && !errors.As(err, &mismatch) {
				t.Errorf("%s: the decode failure wraps %v, want only the decoder's own error", name, errors.Unwrap(err))
			}
			if !strings.Contains(err.Error(), "sandbox:sbx-1") {
				t.Errorf("%s: the decode failure does not name the row: %v", name, err)
			}
		}
		if err := damaged["dirs: not json"]; err == nil || !strings.Contains(err.Error(), "dirs") {
			t.Errorf("the dirs decode failure does not name the column: %v", err)
		}
		if err := damaged["versions: not json"]; err == nil || !strings.Contains(err.Error(), "versions") {
			t.Errorf("the versions decode failure does not name the column: %v", err)
		}
	})
}

// TestStatementsFor checks that statements exist only for known dialects, that
// PostgreSQL locks rows and SQLite does not, and that the database's clock
// expression yields epoch milliseconds.
func TestStatementsFor(t *testing.T) {
	t.Run("unknown dialect", func(t *testing.T) {
		if _, err := statementsFor(db.Dialect("mysql")); err == nil {
			t.Error("an unknown dialect got statements")
		}
	})
	t.Run("lock", func(t *testing.T) {
		pg, err := statementsFor(db.Postgres)
		if err != nil || pg.Lock != " FOR UPDATE" {
			t.Errorf("PostgreSQL: lock %q, err %v", pg.Lock, err)
		}
		lite, err := statementsFor(db.SQLite)
		if err != nil || lite.Lock != "" {
			t.Errorf("SQLite: lock %q, err %v", lite.Lock, err)
		}
	})
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openDeliveryDatabase(t, e)
		stmts, err := statementsFor(database.Dialect())
		if err != nil {
			t.Fatal(err)
		}
		var now int64
		before := time.Now().UnixMilli()
		if err = database.session(t).Raw("SELECT " + stmts.Now).Row().Scan(&now); err != nil {
			t.Fatalf("evaluating Now: %v", err)
		}
		slack := coretest.Scale(time.Minute).Milliseconds()
		if now < before-slack || now > time.Now().UnixMilli()+slack {
			t.Errorf("Now = %d, which is not near the process clock %d", now, before)
		}
		if now < 1_600_000_000_000 {
			t.Errorf("Now = %d is not epoch milliseconds", now)
		}
	})
}
