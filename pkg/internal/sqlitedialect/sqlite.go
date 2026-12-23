// Copied from glebarez/sqlite v1.11.0, a fork of gorm.io/driver/sqlite.
// MIT license; see LICENSE.
//
// Changes from upstream: package renamed to sqlitedialect; Translate matches
// modernc.org/sqlite's *sqlite.Error; Initialize opens the DSN through
// withDefaults and wraps connections so a statement that executes no SQL
// yields a non-nil driver.Result; gofumpt reflowed `var lmt = -1` to
// `lmt := -1`; import blocks are reorganized.
//
// Linters triggered by unchanged upstream bodies are waived file-wide only for
// errcheck, which fires in several functions; each other waiver marks one site.

// Package sqlitedialect is the SQLite GORM dialect for modernc.org/sqlite,
// copied from glebarez/sqlite v1.11.0, a fork of gorm.io/driver/sqlite.
// MIT license; see LICENSE.
//
//nolint:errcheck // upstream bodies are kept as copied.
package sqlitedialect

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"net/url"
	"strconv"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/callbacks"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/migrator"
	"gorm.io/gorm/schema"
	moderncsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// DriverName is the default driver name for SQLite.
const DriverName = "sqlite"

type Dialector struct {
	DriverName string
	DSN        string
	Conn       gorm.ConnPool
}

func Open(dsn string) gorm.Dialector {
	return &Dialector{DSN: dsn}
}

func (dialector Dialector) Name() string {
	return "sqlite"
}

func (dialector Dialector) Initialize(db *gorm.DB) (err error) {
	if dialector.DriverName == "" {
		dialector.DriverName = DriverName
	}

	if dialector.Conn != nil {
		db.ConnPool = dialector.Conn
	} else {
		conn, err := openConfigured(dialector.DriverName, withDefaults(dialector.DSN))
		if err != nil {
			return err
		}
		db.ConnPool = conn
	}

	var version string
	if err := db.ConnPool.QueryRowContext(context.Background(), "select sqlite_version()").Scan(&version); err != nil {
		return err
	}
	// https://www.sqlite.org/releaselog/3_35_0.html
	if compareVersion(version, "3.35.0") >= 0 {
		callbacks.RegisterDefaultCallbacks(db, &callbacks.Config{
			CreateClauses:        []string{"INSERT", "VALUES", "ON CONFLICT", "RETURNING"},
			UpdateClauses:        []string{"UPDATE", "SET", "FROM", "WHERE", "RETURNING"},
			DeleteClauses:        []string{"DELETE", "FROM", "WHERE", "RETURNING"},
			LastInsertIDReversed: true,
		})
	} else {
		callbacks.RegisterDefaultCallbacks(db, &callbacks.Config{
			LastInsertIDReversed: true,
		})
	}

	for k, v := range dialector.ClauseBuilders() {
		db.ClauseBuilders[k] = v
	}
	return
}

func (dialector Dialector) ClauseBuilders() map[string]clause.ClauseBuilder {
	return map[string]clause.ClauseBuilder{
		"INSERT": func(c clause.Clause, builder clause.Builder) {
			if insert, ok := c.Expression.(clause.Insert); ok {
				if stmt, ok := builder.(*gorm.Statement); ok {
					stmt.WriteString("INSERT ")
					if insert.Modifier != "" {
						stmt.WriteString(insert.Modifier)
						stmt.WriteByte(' ')
					}

					stmt.WriteString("INTO ")
					if insert.Table.Name == "" {
						stmt.WriteQuoted(stmt.Table)
					} else {
						stmt.WriteQuoted(insert.Table)
					}
					return
				}
			}

			c.Build(builder)
		},
		"LIMIT": func(c clause.Clause, builder clause.Builder) {
			if limit, ok := c.Expression.(clause.Limit); ok {
				lmt := -1
				if limit.Limit != nil && *limit.Limit >= 0 {
					lmt = *limit.Limit
				}
				if lmt >= 0 || limit.Offset > 0 {
					builder.WriteString("LIMIT ")
					builder.WriteString(strconv.Itoa(lmt))
				}
				if limit.Offset > 0 {
					builder.WriteString(" OFFSET ")
					builder.WriteString(strconv.Itoa(limit.Offset))
				}
			}
		},
		"FOR": func(c clause.Clause, builder clause.Builder) {
			if _, ok := c.Expression.(clause.Locking); ok {
				// SQLite3 does not support row-level locking.
				return
			}
			c.Build(builder)
		},
	}
}

func (dialector Dialector) DefaultValueOf(field *schema.Field) clause.Expression {
	if field.AutoIncrement {
		return clause.Expr{SQL: "NULL"}
	}

	// doesn't work, will raise error
	return clause.Expr{SQL: "DEFAULT"}
}

func (dialector Dialector) Migrator(db *gorm.DB) gorm.Migrator {
	return Migrator{migrator.Migrator{Config: migrator.Config{
		DB:                          db,
		Dialector:                   dialector,
		CreateIndexAfterCreateTable: true,
	}}}
}

func (dialector Dialector) BindVarTo(writer clause.Writer, stmt *gorm.Statement, v interface{}) { //nolint:staticcheck // ST1016: upstream receiver names kept as copied.
	writer.WriteByte('?')
}

func (dialector Dialector) QuoteTo(writer clause.Writer, str string) {
	var (
		underQuoted, selfQuoted bool
		continuousBacktick      int8
		shiftDelimiter          int8
	)

	for _, v := range []byte(str) {
		switch v {
		case '`':
			continuousBacktick++
			if continuousBacktick == 2 {
				writer.WriteString("``")
				continuousBacktick = 0
			}
		case '.':
			if continuousBacktick > 0 || !selfQuoted {
				shiftDelimiter = 0
				underQuoted = false
				continuousBacktick = 0
				writer.WriteString("`")
			}
			writer.WriteByte(v)
			continue
		default:
			if shiftDelimiter-continuousBacktick <= 0 && !underQuoted {
				writer.WriteString("`")
				underQuoted = true
				if selfQuoted = continuousBacktick > 0; selfQuoted {
					continuousBacktick -= 1
				}
			}

			for ; continuousBacktick > 0; continuousBacktick -= 1 {
				writer.WriteString("``")
			}

			writer.WriteByte(v)
		}
		shiftDelimiter++
	}

	if continuousBacktick > 0 && !selfQuoted {
		writer.WriteString("``")
	}
	writer.WriteString("`")
}

func (dialector Dialector) Explain(sql string, vars ...interface{}) string {
	return logger.ExplainSQL(sql, nil, `"`, vars...)
}

func (dialector Dialector) DataTypeOf(field *schema.Field) string {
	switch field.DataType {
	case schema.Bool:
		return "numeric"
	case schema.Int, schema.Uint:
		if field.AutoIncrement {
			// doesn't check `PrimaryKey`, to keep backward compatibility
			// https://www.sqlite.org/autoinc.html
			return "integer PRIMARY KEY AUTOINCREMENT"
		} else {
			return "integer"
		}
	case schema.Float:
		return "real"
	case schema.String:
		return "text"
	case schema.Time:
		// Distinguish between schema.Time and tag time
		if val, ok := field.TagSettings["TYPE"]; ok {
			return val
		} else {
			return "datetime"
		}
	case schema.Bytes:
		return "blob"
	}

	return string(field.DataType)
}

func (dialectopr Dialector) SavePoint(tx *gorm.DB, name string) error {
	tx.Exec("SAVEPOINT " + name)
	return nil
}

func (dialectopr Dialector) RollbackTo(tx *gorm.DB, name string) error {
	tx.Exec("ROLLBACK TO SAVEPOINT " + name)
	return nil
}

func (dialector Dialector) Translate(err error) error {
	switch terr := err.(type) { //nolint:errorlint // upstream type switch kept as copied.
	case *moderncsqlite.Error:
		switch terr.Code() {
		case sqlite3.SQLITE_CONSTRAINT_UNIQUE:
			return gorm.ErrDuplicatedKey
		case sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY:
			return gorm.ErrDuplicatedKey
		case sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY:
			return gorm.ErrForeignKeyViolated
		}
	}
	return err
}

// openConfigured opens the pool through a connector that wraps each driver
// connection so a statement executing no SQL returns a non-nil result. It
// resolves the driver registered under driverName, so host registrations and
// driver wrappers still receive the connections.
func openConfigured(driverName, dsn string) (*sql.DB, error) {
	pool, err := sql.Open(driverName, dsn)
	if err != nil {
		return nil, err
	}
	base := pool.Driver()
	if base == nil {
		// A DriverContext connector may hide its driver; leave its pool as is.
		return pool, nil
	}
	_ = pool.Close()

	var connector driver.Connector
	if opener, ok := base.(driver.DriverContext); ok {
		connector, err = opener.OpenConnector(dsn)
		if err != nil {
			return nil, err
		}
	} else {
		connector = fixedConnector{inner: base, dsn: dsn}
	}
	return sql.OpenDB(normalizingConnector{inner: connector}), nil
}

type fixedConnector struct {
	inner driver.Driver
	dsn   string
}

func (c fixedConnector) Connect(context.Context) (driver.Conn, error) { return c.inner.Open(c.dsn) }
func (c fixedConnector) Driver() driver.Driver                        { return c.inner }

type normalizingConnector struct{ inner driver.Connector }

func (c normalizingConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return normalizingConn{Conn: conn}, nil
}

func (c normalizingConnector) Driver() driver.Driver { return c.inner.Driver() }

type normalizingConn struct{ driver.Conn }

var (
	_ driver.Conn               = normalizingConn{}
	_ driver.ConnBeginTx        = normalizingConn{}
	_ driver.ConnPrepareContext = normalizingConn{}
	_ driver.ExecerContext      = normalizingConn{}
	_ driver.QueryerContext     = normalizingConn{}
	_ driver.Pinger             = normalizingConn{}
	_ driver.SessionResetter    = normalizingConn{}
	_ driver.Validator          = normalizingConn{}
	_ driver.NamedValueChecker  = normalizingConn{}
)

func (c normalizingConn) Prepare(query string) (driver.Stmt, error) {
	stmt, err := c.Conn.Prepare(query)
	if err != nil {
		return nil, err
	}
	return wrapStmt(stmt, c), nil
}

func (c normalizingConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	var (
		stmt driver.Stmt
		err  error
	)
	if preparer, ok := c.Conn.(driver.ConnPrepareContext); ok {
		stmt, err = preparer.PrepareContext(ctx, query)
	} else {
		stmt, err = c.Conn.Prepare(query)
		if err == nil && ctx != nil && ctx.Done() != nil {
			select {
			case <-ctx.Done():
				_ = stmt.Close()
				return nil, ctx.Err()
			default:
			}
		}
	}
	if err != nil {
		return nil, err
	}
	return wrapStmt(stmt, c), nil
}

func (c normalizingConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if beginner, ok := c.Conn.(driver.ConnBeginTx); ok {
		return beginner.BeginTx(ctx, opts)
	}
	if ctx != nil && ctx.Done() != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
	}
	return c.Conn.Begin() //nolint:staticcheck // SA1019: fallback for a driver without ConnBeginTx.
}

func (c normalizingConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	execer, ok := c.Conn.(driver.ExecerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	result, err := execer.ExecContext(ctx, query, args)
	return normalizeResult(result, err)
}

func (c normalizingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	queryer, ok := c.Conn.(driver.QueryerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	return queryer.QueryContext(ctx, query, args)
}

func (c normalizingConn) Ping(ctx context.Context) error {
	if pinger, ok := c.Conn.(driver.Pinger); ok {
		return pinger.Ping(ctx)
	}
	return nil
}

func (c normalizingConn) ResetSession(ctx context.Context) error {
	if resetter, ok := c.Conn.(driver.SessionResetter); ok {
		return resetter.ResetSession(ctx)
	}
	return nil
}

func (c normalizingConn) IsValid() bool {
	if validator, ok := c.Conn.(driver.Validator); ok {
		return validator.IsValid()
	}
	return true
}

func (c normalizingConn) CheckNamedValue(value *driver.NamedValue) error {
	if checker, ok := c.Conn.(driver.NamedValueChecker); ok {
		return checker.CheckNamedValue(value)
	}
	return driver.ErrSkip
}

type wrappedStmt struct {
	stmt driver.Stmt
	conn normalizingConn
}

var _ driver.NamedValueChecker = wrappedStmt{}

func (s wrappedStmt) Close() error  { return s.stmt.Close() }
func (s wrappedStmt) NumInput() int { return s.stmt.NumInput() }

func (s wrappedStmt) Exec(args []driver.Value) (driver.Result, error) {
	result, err := s.stmt.Exec(args) //nolint:staticcheck // SA1019: driver.Stmt requires Exec for drivers without StmtExecContext.
	return normalizeResult(result, err)
}

func (s wrappedStmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.stmt.Query(args) //nolint:staticcheck // SA1019: driver.Stmt requires Query for drivers without StmtQueryContext.
}

func (s wrappedStmt) CheckNamedValue(value *driver.NamedValue) error {
	if checker, ok := s.stmt.(driver.NamedValueChecker); ok {
		return checker.CheckNamedValue(value)
	}
	return s.conn.CheckNamedValue(value)
}

type wrappedStmtExec struct{ wrappedStmt }

var _ driver.StmtExecContext = wrappedStmtExec{}

func (s wrappedStmtExec) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	result, err := s.stmt.(driver.StmtExecContext).ExecContext(ctx, args)
	return normalizeResult(result, err)
}

type wrappedStmtQuery struct{ wrappedStmt }

var _ driver.StmtQueryContext = wrappedStmtQuery{}

func (s wrappedStmtQuery) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	return s.stmt.(driver.StmtQueryContext).QueryContext(ctx, args)
}

type wrappedStmtExecQuery struct{ wrappedStmt }

var (
	_ driver.StmtExecContext  = wrappedStmtExecQuery{}
	_ driver.StmtQueryContext = wrappedStmtExecQuery{}
)

func (s wrappedStmtExecQuery) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	result, err := s.stmt.(driver.StmtExecContext).ExecContext(ctx, args)
	return normalizeResult(result, err)
}

func (s wrappedStmtExecQuery) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	return s.stmt.(driver.StmtQueryContext).QueryContext(ctx, args)
}

func wrapStmt(stmt driver.Stmt, conn normalizingConn) driver.Stmt {
	if stmt == nil {
		return nil
	}
	base := wrappedStmt{stmt: stmt, conn: conn}
	_, execs := stmt.(driver.StmtExecContext)
	_, queries := stmt.(driver.StmtQueryContext)
	switch {
	case execs && queries:
		return wrappedStmtExecQuery{base}
	case execs:
		return wrappedStmtExec{base}
	case queries:
		return wrappedStmtQuery{base}
	default:
		return base
	}
}

// normalizeResult replaces the nil driver.Result modernc returns with a nil
// error when the SQL text executes no statement (empty, whitespace, comments
// or semicolons alone). database/sql wraps that nil in driverResult and GORM
// panics reading RowsAffected; modernc returns a non-nil result for every text
// that executes a statement. The removed driver exposed the connection's
// current changes() and last_insert_rowid(); a fixed 0, 0 is accepted instead.
func normalizeResult(result driver.Result, err error) (driver.Result, error) {
	if err != nil || result != nil {
		return result, err
	}
	return zeroResult{}, nil
}

// zeroResult replaces the nil result of a statement that executed no SQL.
type zeroResult struct{}

func (zeroResult) LastInsertId() (int64, error) { return 0, nil }
func (zeroResult) RowsAffected() (int64, error) { return 0, nil }

// withDefaults adds the SQLite time format, 5-second busy timeout and UTC
// time zone to a DSN that names none of them, leaving explicit values alone.
func withDefaults(dsn string) string {
	if dsn == "" || strings.HasPrefix(dsn, "?") {
		return dsn
	}
	base, query := dsn, ""
	if at := strings.IndexRune(dsn, '?'); at >= 1 {
		base, query = dsn[:at], dsn[at+1:]
	}
	values, err := url.ParseQuery(query)
	if err != nil {
		return dsn
	}

	var added []string
	if values.Get("_time_format") == "" {
		added = append(added, "_time_format=sqlite")
	}
	// modernc's dsnPick selects the busy-timeout shorthand by key presence:
	// _timeout wins over _busy_timeout even when empty, and an empty effective
	// value is skipped, leaving SQLite's zero timeout. Treat that as unnamed so
	// the default pragma is added.
	busyTimeout := ""
	if _, ok := values["_busy_timeout"]; ok {
		busyTimeout = values.Get("_busy_timeout")
	}
	if _, ok := values["_timeout"]; ok {
		busyTimeout = values.Get("_timeout")
	}
	hasBusyTimeout := busyTimeout != ""
	if !hasBusyTimeout {
		for _, pragma := range values["_pragma"] {
			if strings.Contains(strings.ToLower(pragma), "busy_timeout") {
				hasBusyTimeout = true
				break
			}
		}
	}
	if !hasBusyTimeout {
		added = append(added, "_pragma=busy_timeout(5000)")
	}
	if values.Get("_timezone") == "" {
		added = append(added, "_timezone=UTC")
	}
	if len(added) == 0 {
		return dsn
	}
	if query != "" {
		return base + "?" + strings.Join(added, "&") + "&" + query
	}
	return base + "?" + strings.Join(added, "&")
}

func compareVersion(version1, version2 string) int {
	n, m := len(version1), len(version2)
	i, j := 0, 0
	for i < n || j < m {
		x := 0
		for ; i < n && version1[i] != '.'; i++ {
			x = x*10 + int(version1[i]-'0')
		}
		i++
		y := 0
		for ; j < m && version2[j] != '.'; j++ {
			y = y*10 + int(version2[j]-'0')
		}
		j++
		if x > y {
			return 1
		}
		if x < y {
			return -1
		}
	}
	return 0
}
