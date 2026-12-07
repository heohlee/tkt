package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"

	msqlite "modernc.org/sqlite"
)

// Tests for Open, the migration runner, and the test-database helper
// (task 4.1). They run against the real modernc driver on shared-cache
// in-memory databases (design "SQLite Schema": file::memory + cache=shared
// + SetMaxOpenConns(1), unique per test so pools never share rows).

var testDBCounter int64

// testDSN builds an isolated named shared-cache in-memory DSN. The unique
// name per test keeps pools from different tests from sharing the same
// process-wide memory database (the classic "no such table" flake source).
func testDSN(t *testing.T) string {
	t.Helper()
	name := fmt.Sprintf("tkt-mvp-test-%d", atomic.AddInt64(&testDBCounter, 1))
	return "file:" + name + "?mode=memory&cache=shared&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate"
}

// migratedTemplateURI names a shared-cache memory database that every
// embedded migration has been applied to once per test process. Running the
// whole migration chain (plus the Go steps and the backfill) for each of the
// package's hundreds of tests dominated its run time under -race; newTestDB
// copies this database instead. A shared-cache memory database lives only
// while a connection to it is open, so one dedicated connection is held for
// the life of the process.
var templateConn *sql.Conn

var migratedTemplateURI = sync.OnceValues(func() (string, error) {
	const uri = "file:tkt-mvp-template?mode=memory&cache=shared"
	s, err := openDSN(uri + "&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		return "", fmt.Errorf("open template db: %w", err)
	}
	s.db.SetMaxOpenConns(1)
	if err := s.Migrate(context.Background()); err != nil {
		return "", fmt.Errorf("migrate template db: %w", err)
	}
	if templateConn, err = s.db.Conn(context.Background()); err != nil {
		return "", fmt.Errorf("pin template db: %w", err)
	}
	return uri, nil
})

// newTestDB opens the shared-cache memory database with a single connection
// pool (design: single-pool semantics → no "no such table" flakes) and fills
// it with a copy of the fully migrated template, so it is identical to a
// database Migrate just built (TestNewTestDBMatchesFreshMigration).
func newTestDB(t *testing.T) *Store {
	t.Helper()
	uri, err := migratedTemplateURI()
	if err != nil {
		t.Fatal(err)
	}
	s, err := openDSN(testDSN(t))
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	s.db.SetMaxOpenConns(1)
	t.Cleanup(func() { s.db.Close() })
	conn, err := s.db.Conn(context.Background())
	if err != nil {
		t.Fatalf("test db conn: %v", err)
	}
	defer conn.Close()
	err = conn.Raw(func(driverConn any) error {
		restorer, ok := driverConn.(interface {
			NewRestore(string) (*msqlite.Backup, error)
		})
		if !ok {
			return fmt.Errorf("driver connection %T cannot restore a backup", driverConn)
		}
		backup, err := restorer.NewRestore(uri)
		if err != nil {
			return err
		}
		if _, err := backup.Step(-1); err != nil {
			backup.Finish()
			return err
		}
		return backup.Finish()
	})
	if err != nil {
		t.Fatalf("copy migrated template into test db: %v", err)
	}
	return s
}

// newTestDBThrough opens a test database migrated exactly through the named
// migration, so a numbered migration test can assert the schema ITS OWN version
// produced — including objects a LATER migration removes.
func newTestDBThrough(t *testing.T, name string) *Store {
	t.Helper()
	s, err := openDSN(testDSN(t))
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	s.db.SetMaxOpenConns(1)
	t.Cleanup(func() { s.db.Close() })
	if err := migrate(context.Background(), s.db, migrationsBefore(t, name, true)); err != nil {
		t.Fatalf("migrate test db through %s: %v", name, err)
	}
	return s
}

// seedCategory inserts a category directly (test arrange) and returns its id.
func seedCategory(t *testing.T, s *Store, name string) int64 {
	t.Helper()
	var hasDesk int
	if err := s.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM pragma_table_info('categories') WHERE name='desk_id'`).Scan(&hasDesk); err != nil {
		t.Fatalf("inspect category schema: %v", err)
	}
	var res sql.Result
	var err error
	if hasDesk == 0 {
		res, err = s.db.ExecContext(context.Background(), `INSERT INTO categories (name, created_at) VALUES (?, ?)`, name, "2026-08-06T10:00:00Z")
	} else {
		res, err = s.db.ExecContext(context.Background(), `INSERT INTO categories (name, desk_id, created_at) VALUES (?, (SELECT id FROM desks WHERE name='General' ORDER BY id LIMIT 1), ?)`, name, "2026-08-06T10:00:00Z")
	}
	if err != nil {
		t.Fatalf("seed category %q: %v", name, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("seed category %q: last insert id: %v", name, err)
	}
	return id
}

func TestOpenAppliesSingleDSN(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.db.Close() })

	var fk int
	if err := s.db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil {
		t.Fatalf("read foreign_keys: %v", err)
	}
	if fk != 1 {
		t.Errorf("foreign_keys = %d, want 1 (D1 pragma via DSN)", fk)
	}

	var jm string
	if err := s.db.QueryRow(`PRAGMA journal_mode`).Scan(&jm); err != nil {
		t.Fatalf("read journal_mode: %v", err)
	}
	if jm != "wal" {
		t.Errorf("journal_mode = %q, want %q", jm, "wal")
	}

	var bt int
	if err := s.db.QueryRow(`PRAGMA busy_timeout`).Scan(&bt); err != nil {
		t.Fatalf("read busy_timeout: %v", err)
	}
	if bt != 5000 {
		t.Errorf("busy_timeout = %d, want 5000", bt)
	}

	// synchronous=FULL is 2 (OFF=0, NORMAL=1, FULL=2, EXTRA=3). Assert the
	// value the connection actually reports, not the DSN string: the pragma
	// moved from NORMAL to FULL so that a committed ticket survives a power
	// failure, and this assertion is what stops it drifting back silently.
	var syncMode int
	if err := s.db.QueryRow(`PRAGMA synchronous`).Scan(&syncMode); err != nil {
		t.Fatalf("read synchronous: %v", err)
	}
	if syncMode != 2 {
		t.Errorf("synchronous = %d, want 2 (FULL, durable)", syncMode)
	}
}

// TestOpenForTestsDivergesOnlyInSynchronous pins the deliberate divergence
// between the production open path and the test-only fast path. Production
// must stay FULL (2) and durable; the test variant must be NORMAL (1). Every
// other pragma must be identical, proving the two DSNs are composed from one
// shared fragment and cannot drift apart on anything but the synchronous
// token.
func TestOpenForTestsDivergesOnlyInSynchronous(t *testing.T) {
	prod, err := Open(filepath.Join(t.TempDir(), "prod.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { prod.db.Close() })

	fast, err := OpenForTests(filepath.Join(t.TempDir(), "fast.db"))
	if err != nil {
		t.Fatalf("OpenForTests: %v", err)
	}
	t.Cleanup(func() { fast.db.Close() })

	readInt := func(s *Store, pragma string) int {
		t.Helper()
		var v int
		if err := s.db.QueryRow("PRAGMA " + pragma).Scan(&v); err != nil {
			t.Fatalf("read %s: %v", pragma, err)
		}
		return v
	}

	// Shared pragmas must match across the two paths: the whole point of the
	// shared DSN fragment is that only synchronous can differ.
	for _, p := range []string{"foreign_keys", "busy_timeout"} {
		if got, want := readInt(fast, p), readInt(prod, p); got != want {
			t.Errorf("%s differs: test=%d production=%d; the shared fragment must not drift", p, got, want)
		}
	}

	var prodJM, fastJM string
	if err := prod.db.QueryRow(`PRAGMA journal_mode`).Scan(&prodJM); err != nil {
		t.Fatalf("read production journal_mode: %v", err)
	}
	if err := fast.db.QueryRow(`PRAGMA journal_mode`).Scan(&fastJM); err != nil {
		t.Fatalf("read test journal_mode: %v", err)
	}
	if prodJM != fastJM {
		t.Errorf("journal_mode differs: test=%q production=%q", fastJM, prodJM)
	}

	if got := readInt(prod, "synchronous"); got != 2 {
		t.Errorf("production synchronous = %d, want 2 (FULL, durable)", got)
	}
	if got := readInt(fast, "synchronous"); got != 1 {
		t.Errorf("test synchronous = %d, want 1 (NORMAL, fast)", got)
	}
}

// TestOpenBoundsConnectionPool asserts the production open path sets a
// bounded pool, so a future edit cannot silently fall back to the unlimited
// database/sql default. The bound must exceed one: WAL allows concurrent
// readers and a pool of 1 would serialize them behind the writer.
func TestOpenBoundsConnectionPool(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.db.Close() })

	if got := s.db.Stats().MaxOpenConnections; got != defaultMaxOpenConns {
		t.Errorf("MaxOpenConnections = %d, want %d (bounded production pool)", got, defaultMaxOpenConns)
	}
}

func TestOpenFailsOnUnopenablePath(t *testing.T) {
	// A path under a missing directory cannot be created: open must error,
	// not leave a half-initialized store behind.
	if _, err := Open(filepath.Join(t.TempDir(), "missing", "app.db")); err == nil {
		t.Fatal("Open succeeded, want error for unopenable path")
	}
}

func TestMigrateCreatesSchema(t *testing.T) {
	s := newTestDB(t)

	want := []string{
		"users", "sessions", "categories", "tickets",
		"comments", "audit_events", "desks", "desk_members",
		"role_changes", "settings", "notifications", "ticket_visits", "folders", "schema_migrations",
	}
	for _, name := range want {
		var n int
		if err := s.db.QueryRow(
			`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name,
		).Scan(&n); err != nil {
			t.Fatalf("check table %s: %v", name, err)
		}
		if n != 1 {
			t.Errorf("table %s missing after migrate", name)
		}
	}

	var applied int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&applied); err != nil {
		t.Fatalf("schema_migrations: %v", err)
	}
	if applied != len(wantMigrationVersions) {
		t.Errorf("schema_migrations rows = %d, want %d (every embedded migration, through 0048_drop_category_desk)", applied, len(wantMigrationVersions))
	}

	rows, err := s.db.Query(`SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		t.Fatalf("read versions: %v", err)
	}
	defer rows.Close()
	var versions []int
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		versions = append(versions, v)
	}
	if fmt.Sprint(versions) != fmt.Sprint(wantMigrationVersions) {
		t.Errorf("versions = %v, want %v", versions, wantMigrationVersions)
	}
}

// wantMigrationVersions is every embedded migration version, in order.
//
// The series has gaps on purpose: 0032 is reserved by a branch that is not on
// this one, 0035 was never assigned, and 0031 (category suggestions, issue #416)
// was assigned its number before 0029 and 0030 landed. 0033 (replies, followers
// and mentions, issue #418), 0034 (company sign-in, issue #419), 0036 (root
// password rotation, issue #414), 0037 (service users and API keys, issue
// #488), 0038 (audit API key attribution, issue #489), 0039 (instance
// address) and 0042 (OAuth grants for MCP, issue #493) are all here: a merge of
// branches, not a renumbering. 0043 to 0049 (catalog folders, departments, the
// category desk leaving, and workflows getting one person step plus an on-finish
// setting, issues #484, #487, #491, and feat/simplify-workflows) follow main's 0042: they were
// renumbered when both branches reached main. The runner sorts and applies
// whatever files are embedded, so the recorded set is exactly this list (0050:
// the ticket action notes of issue #541; 0051: the run's recorded version of
// issue #542) — an absent number is not a hole a later migration can collide
// with.
var wantMigrationVersions = []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 33, 34, 36, 37, 38, 39, 42, 43, 44, 45, 46, 47, 48, 49, 50, 51}

func TestMigrateRerunIsNoOp(t *testing.T) {
	s := newTestDB(t)
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatalf("rerun Migrate: %v", err)
	}
	var applied int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&applied); err != nil {
		t.Fatalf("schema_migrations: %v", err)
	}
	if applied != len(wantMigrationVersions) {
		t.Errorf("rerun recorded %d versions, want %d (no-op)", applied, len(wantMigrationVersions))
	}
}

func TestMigrateTransactionalRollback(t *testing.T) {
	s, err := openDSN(testDSN(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { s.db.Close() })

	// A broken migration: the first statement creates a table, the second
	// is invalid SQL. A non-transactional runner would leave tkt_broken
	// behind; the runner must roll the whole migration back.
	broken := fstest.MapFS{
		"migrations/0001_broken.sql": &fstest.MapFile{Data: []byte(
			"CREATE TABLE tkt_broken (id INTEGER);\nTHIS IS NOT SQL;")},
	}
	if err := migrate(context.Background(), s.db, broken); err == nil {
		t.Fatal("migrate succeeded, want error from broken migration")
	}

	var n int
	if err := s.db.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='tkt_broken'`,
	).Scan(&n); err != nil {
		t.Fatalf("check partial schema: %v", err)
	}
	if n != 0 {
		t.Error("broken migration left tkt_broken behind — apply is not transactional")
	}

	var recorded int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&recorded); err != nil {
		t.Fatalf("schema_migrations: %v", err)
	}
	if recorded != 0 {
		t.Errorf("broken migration recorded %d versions, want 0", recorded)
	}
}

func TestMigrationVersion(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		want    int
		wantErr bool
	}{
		{name: "zero padded", path: "migrations/0007_add_index.sql", want: 7},
		{name: "single digit", path: "migrations/2_next.sql", want: 2},
		{name: "missing version", path: "migrations/init.sql", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := migrationVersion(tt.path)
			if (err != nil) != tt.wantErr {
				t.Fatalf("migrationVersion(%q) error = %v, wantErr %v", tt.path, err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("migrationVersion(%q) = %d, want %d", tt.path, got, tt.want)
			}
		})
	}
}

func TestMigrateRejectsInvalidFilenameBeforeApplying(t *testing.T) {
	s, err := openDSN(testDSN(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { s.db.Close() })

	migrations := fstest.MapFS{
		"migrations/init.sql": &fstest.MapFile{Data: []byte("CREATE TABLE should_not_exist (id INTEGER)")},
	}
	if err := migrate(context.Background(), s.db, migrations); err == nil {
		t.Fatal("migrate accepted a filename without a leading version")
	}
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'should_not_exist'`).Scan(&count); err != nil {
		t.Fatalf("check unapplied migration: %v", err)
	}
	if count != 0 {
		t.Fatal("invalidly named migration was applied")
	}
}

func TestMigratePropagatesDatabaseFailure(t *testing.T) {
	s, err := openDSN(testDSN(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := s.db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := migrate(context.Background(), s.db, fstest.MapFS{}); err == nil || !strings.Contains(err.Error(), "bootstrap schema_migrations") {
		t.Fatalf("migrate closed database error = %v, want bootstrap context", err)
	}
}

func TestMigrationAppliedPropagatesDatabaseFailure(t *testing.T) {
	s, err := openDSN(testDSN(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := s.db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := migrationApplied(context.Background(), s.db, 1); err == nil || !strings.Contains(err.Error(), "check version 1") {
		t.Fatalf("migrationApplied closed database error = %v, want version context", err)
	}
}

func TestMigrateReportsUnreadableMigration(t *testing.T) {
	s, err := openDSN(testDSN(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { s.db.Close() })

	migrations := fstest.MapFS{
		"migrations/0001_unreadable.sql": &fstest.MapFile{Mode: fs.ModeDir},
	}
	if err := migrate(context.Background(), s.db, migrations); err == nil || !strings.Contains(err.Error(), "read migrations/0001_unreadable.sql") {
		t.Fatalf("unreadable migration error = %v", err)
	}
}

func TestForeignKeyEnforced(t *testing.T) {
	s := newTestDB(t)

	// Bad category_id must be rejected by the FK pragma, not silently stored.
	_, err := s.db.ExecContext(context.Background(),
		`INSERT INTO tickets (number, title, description, requester_name, requester_email, category_id, priority, state, created_at, updated_at)
		 VALUES (1, 'bad category', '', 'r', 'e', 999, 'medium', 'new', '2026-08-06T10:00:00Z', '2026-08-06T10:00:00Z')`)
	if err == nil {
		t.Fatal("insert with bad category_id succeeded, want FK error")
	}
	if !strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
		t.Errorf("error = %v, want FOREIGN KEY constraint failed", err)
	}

	// The same insert against a real category must succeed.
	catID := seedCategory(t, s, "Bugs")
	res, err := s.db.ExecContext(context.Background(),
		`INSERT INTO tickets (number, title, description, requester_name, requester_email, category_id, priority, state, created_at, updated_at)
		 VALUES (2, 'valid', '', 'r', 'e', ?, 'medium', 'new', '2026-08-06T10:00:00Z', '2026-08-06T10:00:00Z')`,
		catID)
	if err != nil {
		t.Fatalf("insert with valid category_id: %v", err)
	}
	if id, err := res.LastInsertId(); err != nil || id == 0 {
		t.Errorf("valid insert id = %d, err = %v; want non-zero", id, err)
	}
}

func TestSharedCacheNoSchemaFlakes(t *testing.T) {
	// Two pools on the SAME named shared-cache memory database: the schema
	// migrated through one pool must be visible through the other. This is
	// the single-pool semantics the design requires — a private per-conn
	// memory database would answer "no such table" here.
	dsn := testDSN(t)
	a, err := openDSN(dsn)
	if err != nil {
		t.Fatalf("open pool A: %v", err)
	}
	t.Cleanup(func() { a.db.Close() })
	b, err := openDSN(dsn)
	if err != nil {
		t.Fatalf("open pool B: %v", err)
	}
	t.Cleanup(func() { b.db.Close() })

	if err := a.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate via pool A: %v", err)
	}
	var n int
	if err := b.db.QueryRow(`SELECT COUNT(*) FROM tickets`).Scan(&n); err != nil {
		t.Fatalf("read via pool B: %v", err)
	}
	if n != 0 {
		t.Errorf("tickets via pool B = %d, want 0 (fresh shared db)", n)
	}
}

// TestStorePingClose covers the phase 6 composition-root surface: Ping
// reports a live connection and Close releases it (RDD follow-up surfaced
// by Phase 6).
func TestStorePingClose(t *testing.T) {
	s := newTestDB(t)

	if err := s.Ping(context.Background()); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// A second Close is a no-op error in modernc sqlite; Ping after close
	// must fail — the composition root defer must not mask a released db.
	if err := s.Ping(context.Background()); err == nil {
		t.Fatal("Ping after Close must fail")
	}
}

// snapshotDB renders what a migration leaves behind: every schema object's
// SQL, the row count of every table, the applied migration versions and the
// user_version, so two databases built differently can be compared.
func snapshotDB(t *testing.T, s *Store) string {
	t.Helper()
	ctx := context.Background()
	var b strings.Builder
	rows, err := s.db.QueryContext(ctx, `SELECT type, name, tbl_name, COALESCE(sql, '') FROM sqlite_master ORDER BY type, name`)
	if err != nil {
		t.Fatalf("read sqlite_master: %v", err)
	}
	var tables []string
	for rows.Next() {
		var typ, name, tbl, sqlText string
		if err := rows.Scan(&typ, &name, &tbl, &sqlText); err != nil {
			t.Fatalf("scan sqlite_master: %v", err)
		}
		fmt.Fprintf(&b, "%s %s %s %s\n", typ, name, tbl, sqlText)
		if typ == "table" {
			tables = append(tables, name)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate sqlite_master: %v", err)
	}
	if err := rows.Close(); err != nil {
		t.Fatalf("close sqlite_master rows: %v", err)
	}
	for _, table := range tables {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM "`+table+`"`).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		fmt.Fprintf(&b, "rows %s %d\n", table, n)
	}
	var versions string
	if err := s.db.QueryRowContext(ctx, `SELECT group_concat(version, ',') FROM (SELECT version FROM schema_migrations ORDER BY version)`).Scan(&versions); err != nil {
		t.Fatalf("read schema_migrations: %v", err)
	}
	var userVersion int
	if err := s.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&userVersion); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	fmt.Fprintf(&b, "versions %s\nuser_version %d\n", versions, userVersion)
	return b.String()
}

// newTestDB copies a template instead of migrating; the copy must be exactly
// what running every migration on an empty database produces.
func TestNewTestDBMatchesFreshMigration(t *testing.T) {
	fresh, err := openDSN(testDSN(t))
	if err != nil {
		t.Fatalf("open fresh db: %v", err)
	}
	fresh.db.SetMaxOpenConns(1)
	t.Cleanup(func() { fresh.db.Close() })
	if err := fresh.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate fresh db: %v", err)
	}

	want := snapshotDB(t, fresh)
	if got := snapshotDB(t, newTestDB(t)); got != want {
		t.Errorf("newTestDB differs from a freshly migrated database\n--- newTestDB\n%s\n--- fresh\n%s", got, want)
	}
}

// Copies of the template must stay independent of each other and of the
// template: a write in one test database is invisible to the next one.
func TestNewTestDBCopiesAreIsolated(t *testing.T) {
	first := newTestDB(t)
	seedCategory(t, first, "only in first")

	second := newTestDB(t)
	var n int
	if err := second.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM categories WHERE name = 'only in first'`).Scan(&n); err != nil {
		t.Fatalf("count categories: %v", err)
	}
	if n != 0 {
		t.Errorf("second test db sees %d rows written to the first", n)
	}
}
