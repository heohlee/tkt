package sqlite

import (
	"context"
	"reflect"
	"testing"
	"testing/fstest"

	"github.com/heohlee/tkt/internal/domain"
)

const migration0049 = "0049_simplify_workflows.sql"

// openThrough0048 opens a database migrated up to, but not including, 0049: the
// last schema that still had drafts, revisions, attribution, manual-task
// solutions and terminal steps.
func openThrough0048(t *testing.T) *Store {
	t.Helper()
	s, err := openDSN(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	s.db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = s.db.Close() })
	if err := migrate(context.Background(), s.db, migrationsBefore(t, migration0049, false)); err != nil {
		t.Fatalf("upgrade through 0048: %v", err)
	}
	return s
}

func TestMigration0049DropsWorkflowDataAndReshapesVersions(t *testing.T) {
	ctx := context.Background()
	s := openThrough0048(t)
	cat := seedCategory(t, s, "Pre-0049")
	agent := seedUser(t, s, "Agent", "pre0049@example.test", true)
	versionID := seedPublished(t, s, cat, domain.WorkflowDefinition{personStep("Rack it")})
	ticket := seedPinnedTicket(t, s, domain.Ticket{Number: 1, Title: "Pinned", CategoryID: cat,
		Priority: domain.PriorityMedium, State: domain.StateNew, CreatedAt: testClock, UpdatedAt: testClock,
		WorkflowVersionID: &versionID})
	seedRun(t, s, ticket.ID, 0, "active", testClock)
	mustExec(t, s, `INSERT INTO ticket_form_answers (ticket_id, step_index, answers_json, submitted_by_user_id, submitted_at) VALUES (?, 0, '[]', ?, ?)`, ticket.ID, agent, formatTime(testClock))
	mustExec(t, s, `INSERT INTO ticket_manual_solutions (ticket_id, step_index, solution, created_by_user_id, created_at) VALUES (?, 0, 'done', ?, ?)`, ticket.ID, agent, formatTime(testClock))

	// The pre-0049 shape: drafts and their bookkeeping still exist.
	for _, column := range []string{"draft_json", "draft_revision", "draft_updated_by_user_id", "draft_updated_at"} {
		if !columnExists(t, s, "category_workflows", column) {
			t.Fatalf("pre-0049 category_workflows.%s missing", column)
		}
	}
	if columnExists(t, s, "workflow_versions", "on_finish") {
		t.Fatal("on_finish existed before 0049")
	}

	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("migrate through 0049: %v", err)
	}

	// --- The wiped objects: nothing survives. ---
	assertSchemaObjectAbsent(t, s, "ticket_manual_solutions")
	for _, table := range []string{"ticket_form_answers", "ticket_workflow_runs", "workflow_versions", "category_workflows"} {
		if n := countRows(t, s, `SELECT COUNT(*) FROM `+table); n != 0 {
			t.Fatalf("%s rows = %d after the wipe, want 0", table, n)
		}
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM tickets WHERE workflow_version_id IS NOT NULL`); n != 0 {
		t.Fatalf("pinned tickets = %d, want 0 (pins detached)", n)
	}
	// The ticket itself is untouched apart from its detached pin.
	if n := countRows(t, s, `SELECT COUNT(*) FROM tickets WHERE id=? AND title='Pinned'`, ticket.ID); n != 1 {
		t.Fatalf("ticket rows = %d, want the ticket to survive", n)
	}

	// --- category_workflows keeps ONLY the current pointer, NOT NULL. ---
	type columnShape struct {
		column  string
		notNull int
		pk      int
	}
	var cols []columnShape
	rows, err := s.db.Query(`SELECT name, "notnull", pk FROM pragma_table_info('category_workflows') ORDER BY cid`)
	if err != nil {
		t.Fatalf("pragma_table_info: %v", err)
	}
	for rows.Next() {
		var c columnShape
		if err := rows.Scan(&c.column, &c.notNull, &c.pk); err != nil {
			t.Fatalf("scan column: %v", err)
		}
		cols = append(cols, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate columns: %v", err)
	}
	rows.Close()
	want := []columnShape{{column: "category_id", notNull: 0, pk: 1}, {column: "current_version_id", notNull: 1, pk: 0}}
	if !reflect.DeepEqual(cols, want) {
		t.Fatalf("category_workflows columns = %+v, want %+v", cols, want)
	}
	// Its foreign keys: the category cascade and the composite version pointer.
	type fk struct {
		table, from, to, onDelete string
	}
	fks := map[string]fk{}
	fkRows, err := s.db.Query(`SELECT "table", "from", "to", on_delete FROM pragma_foreign_key_list('category_workflows')`)
	if err != nil {
		t.Fatalf("foreign_key_list: %v", err)
	}
	for fkRows.Next() {
		var f fk
		if err := fkRows.Scan(&f.table, &f.from, &f.to, &f.onDelete); err != nil {
			t.Fatalf("scan fk: %v", err)
		}
		fks[f.from] = f
	}
	fkRows.Close()
	if err := fkRows.Err(); err != nil {
		t.Fatalf("iterate fks: %v", err)
	}
	if got := fks["category_id"]; got.table != "categories" || got.onDelete != "CASCADE" {
		t.Fatalf("category_id FK = %+v, want categories(id) ON DELETE CASCADE", got)
	}
	if got := fks["current_version_id"]; got.table != "workflow_versions" || got.to != "id" {
		t.Fatalf("current_version_id FK = %+v, want workflow_versions(category_id, id)", got)
	}

	// --- workflow_versions gains on_finish with its CHECK bound and default. ---
	var (
		typ     string
		notNull int
		dflt    *string
	)
	if err := s.db.QueryRow(`SELECT type, "notnull", dflt_value FROM pragma_table_info('workflow_versions') WHERE name='on_finish'`).
		Scan(&typ, &notNull, &dflt); err != nil {
		t.Fatalf("on_finish column: %v", err)
	}
	if typ != "TEXT" || notNull != 1 || dflt == nil || *dflt != "'leave_open'" {
		t.Fatalf("on_finish = type %q notnull %d default %v, want TEXT NOT NULL DEFAULT 'leave_open'", typ, notNull, dflt)
	}
	// A save through the store writes the setting the caller asked for, and the
	// CHECK refuses anything outside the three settings.
	saved := seedSaved(t, s, cat, personDef("Rack it"), domain.OnFinishClose)
	var stored string
	if err := s.db.QueryRow(`SELECT on_finish FROM workflow_versions WHERE id=?`, saved).Scan(&stored); err != nil {
		t.Fatalf("read on_finish: %v", err)
	}
	if stored != string(domain.OnFinishClose) {
		t.Fatalf("stored on_finish = %q, want close", stored)
	}
	if _, err := s.db.Exec(`UPDATE workflow_versions SET on_finish='explode' WHERE id=?`, saved); err == nil {
		t.Fatal("on_finish outside the three settings must violate the CHECK")
	}

	if fk := rows0048(t, s, `PRAGMA foreign_key_check`); len(fk) != 0 {
		t.Fatalf("foreign_key_check: %v", fk)
	}
	// A category with no saved version has NO workflow row: the pointer is NOT
	// NULL, so the row is created by the first save.
	fresh := seedCategory(t, s, "Fresh")
	if n := countRows(t, s, `SELECT COUNT(*) FROM category_workflows WHERE category_id=?`, fresh); n != 0 {
		t.Fatalf("rows for a never-saved category = %d, want 0", n)
	}
	seedSaved(t, s, fresh, personDef("Later"), domain.OnFinishLeaveOpen)
	if n := countRows(t, s, `SELECT COUNT(*) FROM category_workflows WHERE category_id=?`, fresh); n != 1 {
		t.Fatalf("rows after the first save = %d, want 1", n)
	}

	if n := countRows(t, s, `SELECT COUNT(*) FROM schema_migrations WHERE version=49`); n != 1 {
		t.Fatalf("schema_migrations version 49 rows = %d, want 1", n)
	}
}

func TestMigration0049FreshInstall(t *testing.T) {
	s := newTestDB(t)
	assertSchemaObjectAbsent(t, s, "ticket_manual_solutions")
	if columnExists(t, s, "category_workflows", "draft_json") {
		t.Fatal("fresh category_workflows still carries draft_json")
	}
	if !columnExists(t, s, "workflow_versions", "on_finish") {
		t.Fatal("fresh workflow_versions lost on_finish")
	}
	if fk := rows0048(t, s, `PRAGMA foreign_key_check`); len(fk) != 0 {
		t.Fatalf("foreign_key_check: %v", fk)
	}
}

func TestMigration0049Rollback(t *testing.T) {
	ctx := context.Background()
	s := openThrough0048(t)
	cat := seedCategory(t, s, "Pre-0049")
	versionID := seedPublished(t, s, cat, domain.WorkflowDefinition{personStep("Rack it")})
	data, err := migrationsFS.ReadFile("migrations/" + migration0049)
	if err != nil {
		t.Fatal(err)
	}
	broken := fstest.MapFS{"migrations/0049_broken.sql": &fstest.MapFile{Data: append(data, []byte("\nINVALID SQL;")...)}}
	if err := migrate(ctx, s.db, broken); err == nil {
		t.Fatal("broken migration succeeded")
	}
	// Everything the migration would have dropped is still there.
	assertSchemaObjectPresent(t, s, "ticket_manual_solutions")
	if !columnExists(t, s, "category_workflows", "draft_json") {
		t.Fatal("category_workflows.draft_json already gone: the failed migration was not rolled back")
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM workflow_versions WHERE id=?`, versionID); n != 1 {
		t.Fatalf("version rows = %d, want the pre-0049 version", n)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM schema_migrations WHERE version=49`); n != 0 {
		t.Fatal("failed migration recorded")
	}
}
