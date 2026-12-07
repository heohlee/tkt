package sqlite

import (
	"context"
	"testing"

	"github.com/heohlee/tkt/internal/domain"
)

const migration0050 = "0050_ticket_action_notes.sql"

// TestMigration0050AddsClosingNoteAndNotificationNote pins issue #541's schema:
// comments gain the closing-note mark (NOT NULL, default 0, only 0 or 1) and
// notifications gain the optional requester note. Rows written before the
// migration keep every value and read back as an ordinary comment and a note-less
// notification; the version is recorded once.
func TestMigration0050AddsClosingNoteAndNotificationNote(t *testing.T) {
	ctx := context.Background()
	s, err := openDSN(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	s.db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = s.db.Close() })
	if err := migrate(ctx, s.db, migrationsBefore(t, migration0050, false)); err != nil {
		t.Fatalf("upgrade through 0049: %v", err)
	}
	if columnExists(t, s, "comments", "closing_note") || columnExists(t, s, "notifications", "note") {
		t.Fatal("0050 columns existed before the migration")
	}
	user, ticket := notificationFixture(t, s)
	mustExec(t, s, `INSERT INTO comments (ticket_id, author, body, visibility, created_at, author_user_id, author_role) VALUES (?, 'Ana', 'legacy body', 'public', ?, ?, 'agent')`,
		ticket, formatTime(testClock), user)
	mustExec(t, s, `INSERT INTO notifications (user_id, ticket_id, kind, from_value, to_value, created_at) VALUES (?, ?, 'resolution_rejected', 'resolved', 'in_progress', ?)`,
		user, ticket, formatTime(testClock))

	if err := migrate(ctx, s.db, migrationsBefore(t, migration0050, true)); err != nil {
		t.Fatalf("migrate 0050: %v", err)
	}

	if n := countRows(t, s, `SELECT COUNT(*) FROM schema_migrations WHERE version=50`); n != 1 {
		t.Fatalf("schema_migrations version 50 rows = %d, want 1", n)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM pragma_table_info('comments') WHERE name='closing_note' AND "notnull"=1 AND dflt_value='0'`); n != 1 {
		t.Fatal("comments.closing_note must be NOT NULL DEFAULT 0")
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM pragma_table_info('notifications') WHERE name='note' AND "notnull"=0`); n != 1 {
		t.Fatal("notifications.note must be a nullable column")
	}
	if _, err := s.db.Exec(`UPDATE comments SET closing_note = 2`); err == nil {
		t.Fatal("closing_note must only admit 0 or 1")
	}

	comments, err := s.CommentStore().ListByTicket(ctx, ticket, true)
	if err != nil || len(comments) != 1 {
		t.Fatalf("legacy comments = %+v, %v", comments, err)
	}
	if c := comments[0]; c.Body != "legacy body" || c.ClosingNote || c.AuthorRole != domain.RoleAgent {
		t.Fatalf("legacy comment = %+v, want an ordinary comment with its values", c)
	}
	rows, err := s.NotificationStore().ListForUser(ctx, user, 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("legacy notifications = %+v, %v", rows, err)
	}
	if n := rows[0]; n.Note != nil || n.ToValue == nil || *n.ToValue != "in_progress" {
		t.Fatalf("legacy notification = %+v, want its facts and no note", n)
	}
}

// TestClosingNoteAndNotificationNoteRoundTrip proves the stores write and read
// the two 0050 facts through their ports.
func TestClosingNoteAndNotificationNoteRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := newTestDB(t)
	user, ticket := notificationFixture(t, s)
	actor := seedUser(t, s, "Dani", "dani@example.com", true)
	closing := &domain.Comment{TicketID: ticket, Author: "Ana", AuthorUserID: &user, Body: "Restarted the ERP", Visibility: domain.CommentPublic, ClosingNote: true, CreatedAt: testClock}
	if err := s.CommentStore().Add(ctx, closing); err != nil {
		t.Fatal(err)
	}
	comments, err := s.CommentStore().ListByTicket(ctx, ticket, false)
	if err != nil || len(comments) != 1 || !comments[0].ClosingNote {
		t.Fatalf("closing comment = %+v, %v", comments, err)
	}
	note := "Accounting still cannot invoice"
	insertNotifications(t, s, domain.Notification{UserID: user, TicketID: ticket, Kind: domain.NotificationResolutionRejected,
		ActorUserID: &actor, Note: &note, CreatedAt: testClock})
	rows, err := s.NotificationStore().ListForUser(ctx, user, 10)
	if err != nil || len(rows) != 1 || rows[0].Note == nil || *rows[0].Note != note {
		t.Fatalf("notification note = %+v, %v", rows, err)
	}
}
