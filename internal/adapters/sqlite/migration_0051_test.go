package sqlite

import (
	"context"
	"testing"

	"github.com/heohlee/tkt/internal/domain"
)

const migration0051 = "0051_workflow_run_version.sql"

// TestMigration0051RunRemembersItsVersion pins issue #542's schema: a workflow
// run gains the version it walked (nullable, referencing workflow_versions), so
// a reopen can detach the ticket while its Steps panel and Activity keep the
// run's history. Existing rows:
//   - a pinned ticket's run copies the pin, and the ticket stays pinned;
//   - a pinned ticket that was already reopened (a reopen transition in its
//     trail) is detached, as every reopen is now, and its run keeps the version;
//   - a run whose ticket was detached before (issue #541) has no provable
//     version and stays NULL;
//   - a ticket that never reopened keeps its pin even when its run completed
//     with the ticket left open.
//
// The version is recorded once.
func TestMigration0051RunRemembersItsVersion(t *testing.T) {
	ctx := context.Background()
	s, err := openDSN(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	s.db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = s.db.Close() })
	if err := migrate(ctx, s.db, migrationsBefore(t, migration0051, false)); err != nil {
		t.Fatalf("upgrade through 0050: %v", err)
	}
	if columnExists(t, s, "ticket_workflow_runs", "workflow_version_id") {
		t.Fatal("0051 column existed before the migration")
	}
	cat := seedCategory(t, s, "General")
	mustExec(t, s, `INSERT INTO workflow_versions (category_id, version_no, steps_json, published_at, on_finish) VALUES (?, 1, '[{"type":"form","form":{"actor":"assignee","instructions":"Handle the ticket"}}]', ?, 'resolve')`,
		cat, formatTime(testClock))
	version := int64(countRows(t, s, `SELECT MAX(id) FROM workflow_versions`))
	ticket := func(number int, state domain.State, pinned bool) int64 {
		id := seedTicket(t, s, domain.Ticket{Number: number, Title: "t", CategoryID: cat, Priority: domain.PriorityMedium,
			State: state, CreatedAt: testClock, UpdatedAt: testClock}).ID
		if pinned {
			mustExec(t, s, `UPDATE tickets SET workflow_version_id = ? WHERE id = ?`, version, id)
		}
		mustExec(t, s, `INSERT INTO ticket_workflow_runs (ticket_id, current_step_index, status, started_at, completed_at) VALUES (?, 1, 'completed', ?, ?)`,
			id, formatTime(testClock), formatTime(testClock))
		return id
	}
	reopen := func(id int64, from domain.State) {
		mustExec(t, s, `INSERT INTO audit_events (ticket_id, actor, action, field, from_value, to_value, note, created_at) VALUES (?, 'Ana', 'transition', 'state', ?, 'in_progress', 'again', ?)`,
			id, string(from), formatTime(testClock))
	}
	resolved := ticket(1, domain.StateResolved, true)
	reopenedFromResolved := ticket(2, domain.StateInProgress, true)
	reopen(reopenedFromResolved, domain.StateResolved)
	reopenedFromClosed := ticket(3, domain.StateResolved, true)
	reopen(reopenedFromClosed, domain.StateClosed)
	alreadyDetached := ticket(4, domain.StateInProgress, false)
	reopen(alreadyDetached, domain.StateCancelled)
	leftOpen := ticket(5, domain.StateInProgress, true)

	if err := migrate(ctx, s.db, migrationsBefore(t, migration0051, true)); err != nil {
		t.Fatalf("migrate 0051: %v", err)
	}

	if n := countRows(t, s, `SELECT COUNT(*) FROM schema_migrations WHERE version=51`); n != 1 {
		t.Fatalf("schema_migrations version 51 rows = %d, want 1", n)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM pragma_table_info('ticket_workflow_runs') WHERE name='workflow_version_id' AND "notnull"=0`); n != 1 {
		t.Fatal("ticket_workflow_runs.workflow_version_id must be a nullable column")
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM pragma_foreign_key_list('ticket_workflow_runs') WHERE "from"='workflow_version_id' AND "table"='workflow_versions' AND "to"='id'`); n != 1 {
		t.Fatal("ticket_workflow_runs.workflow_version_id must reference workflow_versions(id)")
	}
	for _, tc := range []struct {
		name       string
		id         int64
		wantPinned bool
		wantRun    bool
	}{
		{"resolved, never reopened", resolved, true, true},
		{"reopened from resolved", reopenedFromResolved, false, true},
		{"reopened from closed, resolved again", reopenedFromClosed, false, true},
		{"detached before 0051", alreadyDetached, false, false},
		{"completed run left open", leftOpen, true, true},
	} {
		pinned := countRows(t, s, `SELECT COUNT(*) FROM tickets WHERE id = ? AND workflow_version_id = ?`, tc.id, version) == 1
		run := countRows(t, s, `SELECT COUNT(*) FROM ticket_workflow_runs WHERE ticket_id = ? AND workflow_version_id = ?`, tc.id, version) == 1
		if pinned != tc.wantPinned || run != tc.wantRun {
			t.Errorf("%s: pinned=%v run version=%v, want pinned=%v run version=%v", tc.name, pinned, run, tc.wantPinned, tc.wantRun)
		}
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM ticket_workflow_runs WHERE ticket_id = ? AND workflow_version_id IS NULL`, alreadyDetached); n != 1 {
		t.Fatal("a run detached before 0051 must keep a NULL version")
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM ticket_workflow_runs WHERE status = 'completed' AND current_step_index = 1`); n != 5 {
		t.Fatalf("runs must keep their cursor and status, got %d of 5", n)
	}
}
