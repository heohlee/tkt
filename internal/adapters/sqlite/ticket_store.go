package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// ticketStore implements application.TicketStore (task 4.2). Reads go
// through the shared filter builder (filters.go); the mutation methods
// (Create/Update) run in immediate transactions.
type ticketStore struct {
	db *sql.DB
}

var _ application.TicketStore = (*ticketStore)(nil)
var _ application.AgentQueueContextStore = (*ticketStore)(nil)
var _ application.TicketActivityStore = (*ticketStore)(nil)

func newTicketStore(db *sql.DB) *ticketStore { return &ticketStore{db: db} }

// unitOfWork implements application.TicketUnitOfWork (C1): the ticket write
// and its audit events persist in ONE immediate transaction, and a failed
// audit append rolls the ticket write back — a mutation can never be
// committed without its audit trail (no-silent-mutations contract).
type unitOfWork struct {
	db *sql.DB
}

var _ application.TicketUnitOfWork = (*unitOfWork)(nil)

func newUnitOfWork(db *sql.DB) *unitOfWork { return &unitOfWork{db: db} }

// timeLayout is the persisted timestamp format (D7): ISO-8601 UTC TEXT.
const timeLayout = time.RFC3339

// ticketColumns is the SELECT column list shared by every ticket read. The
// hold columns (migration 0022, issue #352) belong here because every read
// must know whether the resolution clock is paused — the SLA projection, the
// timeline narrative and the list badges all decide from the ticket itself.
const ticketColumns = `t.id, t.number, t.title, t.description, t.requester_name, t.requester_email, t.requester_user_id, t.category_id, t.priority, t.state, t.user_id, t.workflow_version_id, t.created_at, t.updated_at, t.resolved_at, t.closed_at, t.on_hold_since, t.on_hold_reason`

// Create persists t inside an immediate transaction, assigning the
// store-owned identity fields: ID (autoincrement) and Number (MAX+1, D8).
// The UNIQUE backstop retries the whole insert up to 3 times if a number
// collision ever slips through (belt-and-suspenders; _txlock=immediate
// serializes writers so it cannot happen in practice).
func (st *ticketStore) Create(ctx context.Context, t *domain.Ticket) error {
	return retryUnique(3, func() error {
		tx, err := st.db.BeginTx(ctx, nil) // _txlock=immediate → BEGIN IMMEDIATE
		if err != nil {
			return fmt.Errorf("sqlite: begin create: %w", err)
		}
		defer tx.Rollback()
		if err := createTicketTx(ctx, tx, t); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("sqlite: commit create: %w", err)
		}
		return nil
	})
}

// createTicketTx inserts t inside the caller's transaction. The caller
// holds an immediate transaction, so the MAX+1 read is race-free (D8).
func createTicketTx(ctx context.Context, tx *sql.Tx, t *domain.Ticket) error {
	var number int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(number), 0) + 1 FROM tickets`).Scan(&number); err != nil {
		return fmt.Errorf("sqlite: next ticket number: %w", err)
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO tickets (number, title, description, requester_name, requester_email, requester_user_id, category_id, priority, state, user_id, created_at, updated_at, resolved_at, closed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		number, t.Title, t.Description, t.RequesterName, t.RequesterEmail,
		nullableInt64(t.RequesterUserID), t.CategoryID,
		string(t.Priority), string(t.State), nullableInt64(t.UserID),
		formatTime(t.CreatedAt), formatTime(t.UpdatedAt),
		formatTimePtr(t.ResolvedAt), formatTimePtr(t.ClosedAt))
	if err != nil {
		return fmt.Errorf("sqlite: insert ticket: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("sqlite: ticket id: %w", err)
	}
	t.ID = id
	t.Number = number
	// Freeze the creation-time SLA commitment (issue #211) in the SAME
	// transaction: written once or not at all. A nil SLA (SLA disabled or
	// no policy row) is a no-op inside the helper.
	if err := insertTicketSLATx(ctx, tx, t.ID, t.SLA); err != nil {
		return err
	}
	return nil
}

// Update persists the ticket's fields, state, and timestamps. A missing id
// is a NotFoundError (the caller's transaction rolls back).
func (st *ticketStore) Update(ctx context.Context, t *domain.Ticket) error {
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("sqlite: begin update: %w", err)
	}
	defer tx.Rollback()
	if err := updateTicketTx(ctx, tx, t); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("sqlite: commit update: %w", err)
	}
	return nil
}

// updateTicketTx writes the ticket row inside the caller's transaction.
// It never writes ticket_sla (the SLA commitment is creation-only, issue
// #211 — the same mould as resolved_at/closed_at: written once by the create
// path) with ONE sanctioned exception, which lives in UpdateHold: resuming a
// hold re-applies the resolution instants by the working time spent paused
// (issue #352). It also never writes the hold columns (migration 0022): the
// hold is written only by the compare-and-set in UpdateHold, so a stale field
// edit can neither clear nor resurrect a hold.
func updateTicketTx(ctx context.Context, tx *sql.Tx, t *domain.Ticket) error {
	res, err := tx.ExecContext(ctx, `UPDATE tickets SET title = ?, description = ?, requester_name = ?, requester_email = ?, requester_user_id = ?, category_id = ?, priority = ?, state = ?, user_id = ?, workflow_version_id = ?, created_at = ?, updated_at = ?, resolved_at = ?, closed_at = ?
		WHERE id = ?`,
		t.Title, t.Description, t.RequesterName, t.RequesterEmail,
		nullableInt64(t.RequesterUserID), t.CategoryID,
		string(t.Priority), string(t.State), nullableInt64(t.UserID),
		nullableInt64(t.WorkflowVersionID),
		formatTime(t.CreatedAt), formatTime(t.UpdatedAt),
		formatTimePtr(t.ResolvedAt), formatTimePtr(t.ClosedAt), t.ID)
	if err != nil {
		return fmt.Errorf("sqlite: update ticket: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("sqlite: update ticket rows: %w", err)
	}
	if n == 0 {
		return &domain.NotFoundError{Kind: "ticket", ID: t.ID}
	}
	return nil
}

// GetByID returns the ticket or a NotFoundError, restricted to the actor's
// ticket access scope carried in q (ticket-access spec): a ticket outside
// the actor's scope is indistinguishable from a missing one, so direct
// lookups never leak existence. Only the scope restriction of q applies;
// the filter fields are ignored.
func (st *ticketStore) GetByID(ctx context.Context, id int64, q application.TicketQuery) (*domain.Ticket, error) {
	where := "WHERE t.id = ?"
	args := []any{id}
	if scope, scopeArgs := scopeClause(q); scope != "" {
		where += " AND " + scope
		args = append(args, scopeArgs...)
	}
	t, err := scanTicketFrom(st.db.QueryRowContext(ctx, `SELECT `+ticketColumns+` FROM tickets t `+where, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &domain.NotFoundError{Kind: "ticket", ID: id}
	}
	if err != nil {
		return nil, err
	}
	return t, nil
}

// ActivitySince serves application.TicketActivityStore (issue #545): the
// scope restriction of GetByID and the visit store's "somebody else's event or
// visible comment" test, against the marks one rendered page carried. Both
// subqueries are range reads on the ticket's own index. An audit event the
// ticket page never shows does not count: the automatic resolution a closing
// note stands for (application.WithoutNotedResolutions, the same pairing by
// instant against a note the reader may read).
func (st *ticketStore) ActivitySince(ctx context.Context, ticketID int64, q application.TicketQuery, since application.VisitMark, viewerID int64, includeInternal bool) (bool, error) {
	where := "t.id = ?"
	args := []any{ticketID}
	if scope, scopeArgs := scopeClause(q); scope != "" {
		where += " AND " + scope
		args = append(args, scopeArgs...)
	}
	args = append(args, since.AuditID, viewerID, domain.AutomaticActorSystem, includeInternal, since.CommentID, viewerID, includeInternal)
	var changed bool
	if err := st.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM tickets t WHERE `+where+`
		   AND (EXISTS (SELECT 1 FROM audit_events a
		          WHERE a.ticket_id = t.id AND a.id > ?
		            AND (a.actor_user_id IS NULL OR a.actor_user_id <> ?)
		            AND NOT (a.action = 'transition' AND a.to_value = 'resolved' AND a.actor IN ('workflow', ?)
		              AND EXISTS (SELECT 1 FROM comments n WHERE n.ticket_id = t.id AND n.closing_note = 1
		                AND n.created_at = a.created_at AND (? OR n.visibility = 'public'))))
		     OR EXISTS (SELECT 1 FROM comments c
		          WHERE c.ticket_id = t.id AND c.id > ?
		            AND (c.author_user_id IS NULL OR c.author_user_id <> ?)
		            AND (? OR c.visibility = 'public'))))`, args...).Scan(&changed); err != nil {
		return false, fmt.Errorf("sqlite: ticket activity: %w", err)
	}
	return changed, nil
}

// List returns tickets matching q, newest first with a stable id tiebreak
// (D2), limited by p.
func (st *ticketStore) List(ctx context.Context, q application.TicketQuery, p application.Page) ([]domain.Ticket, error) {
	where, args := buildTicketWhere(q)
	args = append(args, p.Limit, p.Offset)
	rows, err := st.db.QueryContext(ctx, `SELECT `+ticketColumns+` FROM `+listFrom(q)+` `+where+` `+orderBy(q)+` LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("sqlite: list tickets: %w", err)
	}
	defer rows.Close()
	var out []domain.Ticket
	for rows.Next() {
		t, err := scanTicketFrom(rows)
		if err != nil {
			return nil, fmt.Errorf("sqlite: scan ticket: %w", err)
		}
		out = append(out, *t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sqlite: list tickets: %w", err)
	}
	return out, nil
}

// AgentQueueContext serves application.AgentQueueContextStore on the ticket
// store port (issue #122): SearchService discovers the capability by type
// assertion, so no wiring changes are needed and stores without the method
// keep working. The single bounded batched query lives in
// agent_ticket_context_store.go.
func (st *ticketStore) AgentQueueContext(ctx context.Context, ticketIDs []int64) (map[int64]application.AgentTicketRowContext, error) {
	return agentQueueContext(ctx, st.db, ticketIDs)
}

// Count returns the number of tickets matching q (no pagination).
func (st *ticketStore) Count(ctx context.Context, q application.TicketQuery) (int, error) {
	where, args := buildTicketWhere(q)
	var n int
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tickets t `+where, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("sqlite: count tickets: %w", err)
	}
	return n, nil
}

// CountsByState returns chips counts per state for the filtered result set
// (no pagination): the chips reflect the filters, not the whole table.
func (st *ticketStore) CountsByState(ctx context.Context, q application.TicketQuery) (map[domain.State]int, error) {
	where, args := buildTicketWhere(q)
	rows, err := st.db.QueryContext(ctx, `SELECT t.state, COUNT(*) FROM tickets t `+where+` GROUP BY t.state`, args...)
	if err != nil {
		return nil, fmt.Errorf("sqlite: state counts: %w", err)
	}
	defer rows.Close()
	m := map[domain.State]int{}
	for rows.Next() {
		var state string
		var n int
		if err := rows.Scan(&state, &n); err != nil {
			return nil, fmt.Errorf("sqlite: scan state count: %w", err)
		}
		m[domain.State(state)] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sqlite: state counts: %w", err)
	}
	return m, nil
}

// CountsByPriority returns chips counts per priority for the filtered
// result set (no pagination).
func (st *ticketStore) CountsByPriority(ctx context.Context, q application.TicketQuery) (map[domain.Priority]int, error) {
	where, args := buildTicketWhere(q)
	rows, err := st.db.QueryContext(ctx, `SELECT t.priority, COUNT(*) FROM tickets t `+where+` GROUP BY t.priority`, args...)
	if err != nil {
		return nil, fmt.Errorf("sqlite: priority counts: %w", err)
	}
	defer rows.Close()
	m := map[domain.Priority]int{}
	for rows.Next() {
		var priority string
		var n int
		if err := rows.Scan(&priority, &n); err != nil {
			return nil, fmt.Errorf("sqlite: scan priority count: %w", err)
		}
		m[domain.Priority(priority)] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sqlite: priority counts: %w", err)
	}
	return m, nil
}

// --- TicketUnitOfWork (atomic ticket + audit writes, C1) ---

// Create persists t and its created audit event as ONE atomic unit: both in
// the same immediate transaction, event.TicketID stamped from the
// store-assigned ID (port contract). A failed audit append rolls the ticket
// back; the UNIQUE number backstop retries the whole unit.
func (u *unitOfWork) Create(ctx context.Context, m application.TicketMutation) error {
	return retryUnique(3, func() error {
		tx, err := u.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("sqlite: begin create unit: %w", err)
		}
		defer tx.Rollback()
		if err := createTicketTx(ctx, tx, m.Ticket); err != nil {
			return err
		}
		// Files attached at creation commit with the ticket (issue #366).
		if err := insertAttachmentsTx(ctx, tx, m.Ticket.ID, nil, m.Attachments); err != nil {
			return err
		}
		for i := range m.Events {
			m.Events[i].TicketID = m.Ticket.ID
		}
		if err := appendAuditEventsTx(ctx, tx, m.Events...); err != nil {
			return err
		}
		if err := appendNotificationsTx(ctx, tx, m.Notifications); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("sqlite: commit create unit: %w", err)
		}
		return nil
	})
}

// Update persists t and its event batch (a transition or field-edit batch)
// as ONE atomic unit; a failed append restores the pre-mutation ticket.
// events may be empty: a plain ticket write is still atomic by construction.
// A ticket that reaches a terminal state (domain.IsClosed) also closes its
// still-active workflow run in the SAME transaction (issue #256).
//
// A terminal state over a ticket that is still on hold is REFUSED instead:
// resolving or cancelling ends the hold and shifts the resolution SLA, so it
// must go through UpdateHold, which owns both. Refusing here means a caller
// holding a stale read (one taken before the hold) cannot resolve the ticket
// behind the hold — the store half of the invariant, with no writes at all.
func (u *unitOfWork) Update(ctx context.Context, m application.TicketMutation) error {
	t, events := m.Ticket, m.Events
	tx, err := u.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("sqlite: begin update unit: %w", err)
	}
	defer tx.Rollback()
	if domain.IsClosed(t.State) {
		onHold, err := ticketOnHoldTx(ctx, tx, t.ID)
		if err != nil {
			return err
		}
		if onHold {
			return &domain.HoldConflictError{TicketID: t.ID}
		}
	}
	if err := updateTicketTx(ctx, tx, t); err != nil {
		return err
	}
	// A ticket that leaves the workflow for a terminal state must not keep an
	// active run: the frozen cursor would survive and its pinned claim step
	// would keep the ticket claimable. Closing the run in THIS transaction
	// keeps the ticket state and the run state consistent (issue #256, option
	// A — the existing schema already models it, no migration).
	if domain.IsClosed(t.State) {
		if err := closeActiveRunTx(ctx, tx, t.ID, t.UpdatedAt); err != nil {
			return err
		}
	}
	if err := appendAuditEventsTx(ctx, tx, events...); err != nil {
		return err
	}
	if err := appendNotificationsTx(ctx, tx, m.Notifications); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("sqlite: commit update unit: %w", err)
	}
	return nil
}

// closeActiveRunTx closes a ticket's active workflow run, reusing the existing
// completed/completed_at schema (issue #256, option A). The ticket
// unit-of-work owns it because the closure MUST share the ticket write's
// transaction. The WHERE status='active' predicate makes the write idempotent
// and lets it never fight the workflow path that already closes the run when
// the last step completes: an already-completed run has no active row to
// update.
func closeActiveRunTx(ctx context.Context, tx *sql.Tx, ticketID int64, completedAt time.Time) error {
	if _, err := tx.ExecContext(ctx, `UPDATE ticket_workflow_runs
		SET status = 'completed', completed_at = ?
		WHERE ticket_id = ? AND status = 'active'`, formatTime(completedAt), ticketID); err != nil {
		return fmt.Errorf("sqlite: close active run: %w", err)
	}
	return nil
}

// ticketOnHoldTx reports whether the STORED row is on hold, read inside the
// caller's transaction so the answer is the one the write is about to face.
// A missing ticket answers false: the follow-up ticket write reports the
// NotFoundError with the id the caller asked for.
func ticketOnHoldTx(ctx context.Context, tx *sql.Tx, ticketID int64) (bool, error) {
	var onHold sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT on_hold_since FROM tickets WHERE id = ?`, ticketID).Scan(&onHold)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("sqlite: read ticket hold: %w", err)
	}
	return onHold.Valid, nil
}

// UpdateHold persists one hold change (put on hold, resume, or a terminal
// change that ends the hold) as ONE atomic unit (issue #352): the hold
// columns, the rest of the ticket row, the shifted resolution SLA, and the
// audit events and the notifications all commit together or not at all. The requester reply that
// ends a hold is NOT written here — it rides the comment unit of work, so the
// comment, its notifications and the resume share that one transaction.
//
// The hold columns are written by ONE compare-and-set on the stored
// on_hold_since, so the write applies only against the hold the caller read:
// two concurrent resumes cannot shift the SLA twice, and a stale read can
// never resurrect a hold the database already cleared. A mismatch is a
// *domain.HoldConflictError with NO writes — the hold, the ticket, the SLA
// and the timeline are exactly as they were.
func (u *unitOfWork) UpdateHold(ctx context.Context, w application.HoldWrite) error {
	tx, err := u.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("sqlite: begin hold unit: %w", err)
	}
	defer tx.Rollback()
	applied, err := casTicketHoldTx(ctx, tx, w.Ticket, w.ExpectedOnHoldSince)
	if err != nil {
		return err
	}
	if !applied {
		return holdWriteConflictTx(ctx, tx, w.Ticket.ID)
	}
	if err := applyHoldChangeTx(ctx, tx, w.Ticket, w.ShiftedSLA, w.Events); err != nil {
		return err
	}
	// The notifications commit with the hold change they describe (#344):
	// a refused or rolled-back hold leaves no notification behind.
	if err := appendNotificationsTx(ctx, tx, w.Notifications); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("sqlite: commit hold unit: %w", err)
	}
	return nil
}

// casTicketHoldTx writes the hold columns ONLY when the stored on_hold_since
// still equals expected (issue #352), and reports whether it did. It is the one
// writer of the hold columns, shared by UpdateHold and by the comment unit of
// work (the requester's reply that ends a hold), so both paths race on the same
// predicate: two resumes of one hold can never both apply.
func casTicketHoldTx(ctx context.Context, tx *sql.Tx, t *domain.Ticket, expected *time.Time) (bool, error) {
	res, err := tx.ExecContext(ctx, `UPDATE tickets SET on_hold_since = ?, on_hold_reason = ?
		WHERE id = ? AND on_hold_since IS ?`,
		formatTimePtr(t.OnHoldSince), t.OnHoldReason, t.ID, formatTimePtr(expected))
	if err != nil {
		return false, fmt.Errorf("sqlite: write ticket hold: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("sqlite: write ticket hold rows: %w", err)
	}
	return n == 1, nil
}

// applyHoldChangeTx writes everything an APPLIED hold change carries besides
// the hold columns: the rest of the ticket row, the shifted resolution SLA, the
// run closure of a terminal change, and the audit events.
func applyHoldChangeTx(ctx context.Context, tx *sql.Tx, t *domain.Ticket, shifted *domain.TicketSLA, events []domain.AuditEvent) error {
	if err := updateTicketTx(ctx, tx, t); err != nil {
		return err
	}
	// The resumed hold is the ONE sanctioned update of the frozen resolution
	// instants (issue #352): the commitment moves by the working time the
	// ticket spent paused, frozen at resume like the instants were frozen at
	// creation. The first-response instants never move.
	if shifted != nil {
		if err := updateTicketSLAResolveTx(ctx, tx, t.ID, *shifted); err != nil {
			return err
		}
	}
	// A terminal state ends the hold too (issue #352 S5: resolving or
	// cancelling a held ticket takes it off hold), and a ticket that leaves
	// the workflow must not keep an active run (the same rule Update applies,
	// issue #256).
	if domain.IsClosed(t.State) {
		if err := closeActiveRunTx(ctx, tx, t.ID, t.UpdatedAt); err != nil {
			return err
		}
	}
	return appendAuditEventsTx(ctx, tx, events...)
}

// holdWriteConflictTx explains a compare-and-set that matched no row: a
// MISSING ticket is a NotFoundError (the caller asked about a ticket that is
// not there), anything else is a lost race against another hold change and
// answers the port's *domain.HoldConflictError.
func holdWriteConflictTx(ctx context.Context, tx *sql.Tx, ticketID int64) error {
	var exists int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM tickets WHERE id = ?`, ticketID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return &domain.NotFoundError{Kind: "ticket", ID: ticketID}
	}
	if err != nil {
		return fmt.Errorf("sqlite: check ticket %d: %w", ticketID, err)
	}
	return &domain.HoldConflictError{TicketID: ticketID}
}

// RemindHold appends ONE reminder batch for a held ticket (issue #353, S3)
// under the same compare-and-set the hold writes use: the reminder applies
// only while the stored on_hold_since is still the hold the caller read, so a
// requester who replied meanwhile is never told about a hold that already
// ended. Nothing but the notifications is written — a reminder changes nothing
// about the hold it announces — and a refused reminder leaves no row behind.
func (u *unitOfWork) RemindHold(ctx context.Context, ticketID int64, expectedOnHoldSince time.Time, notifications []domain.Notification) error {
	tx, err := u.db.BeginTx(ctx, nil) // _txlock=immediate → BEGIN IMMEDIATE
	if err != nil {
		return fmt.Errorf("sqlite: begin reminder unit: %w", err)
	}
	defer tx.Rollback()
	expected := expectedOnHoldSince
	var matched int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM tickets WHERE id = ? AND on_hold_since IS ?`,
		ticketID, formatTimePtr(&expected)).Scan(&matched)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return holdWriteConflictTx(ctx, tx, ticketID)
	case err != nil:
		return fmt.Errorf("sqlite: check ticket %d hold: %w", ticketID, err)
	}
	if err := appendNotificationsTx(ctx, tx, notifications); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("sqlite: commit reminder unit: %w", err)
	}
	return nil
}

// nullableInt converts a *int into a driver value: nil stays SQL NULL.
func nullableInt(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

// appendAuditEventsTx inserts the events in occurrence order inside the
// caller's transaction. Defined here (the unit-of-work's atomicity half)
// and reused by the audit store (4.3). closure_via persists NULL when the
// event carries no closure attribution (every non-closure event, workflow
// closures, and legacy rows keep it NULL — issue #55).
func appendAuditEventsTx(ctx context.Context, tx *sql.Tx, events ...domain.AuditEvent) error {
	var apiKeyID any
	if id, ok := application.APIKeyIDFrom(ctx); ok {
		apiKeyID = id
	}
	var oauthGrantID any
	if id, ok := application.OAuthGrantIDFrom(ctx); ok {
		oauthGrantID = id
	}
	for _, e := range events {
		if _, err := tx.ExecContext(ctx, `INSERT INTO audit_events (ticket_id, actor, action, field, from_value, to_value, note, actor_user_id, reason, desk_id, step_index, closure_via, created_at, api_key_id, oauth_grant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			e.TicketID, e.Actor, e.Action, nullableString(e.Field), nullableString(e.FromValue),
			nullableString(e.ToValue), nullableString(e.Note), nullableInt64(e.ActorUserID),
			nullableString(e.Reason), nullableInt64(e.DeskID), nullableInt(e.StepIndex), nullableString(e.ClosureVia), formatTime(e.CreatedAt), apiKeyID, oauthGrantID); err != nil {
			return fmt.Errorf("sqlite: append audit event: %w", err)
		}
	}
	return nil
}

// --- scan helpers ---

// rowScanner is satisfied by *sql.Row and *sql.Rows (single-row projection
// shared by GetByID and List).
type rowScanner interface {
	Scan(dest ...any) error
}

// scanTicketFrom projects one row into a domain.Ticket. Timestamps are
// stored as ISO-8601 UTC TEXT (D7) and parsed back; NULL user_id, NULL
// lifecycle timestamps and a NULL on_hold_since map to nil pointers.
func scanTicketFrom(scan rowScanner) (*domain.Ticket, error) {
	var (
		t                    domain.Ticket
		userID               sql.NullInt64
		requesterUserID      sql.NullInt64
		workflowVersionID    sql.NullInt64
		priority, state      string
		createdAt, updatedAt string
		resolvedAt, closedAt sql.NullString
		onHoldSince          sql.NullString
	)
	if err := scan.Scan(&t.ID, &t.Number, &t.Title, &t.Description, &t.RequesterName, &t.RequesterEmail,
		&requesterUserID, &t.CategoryID, &priority, &state, &userID, &workflowVersionID, &createdAt, &updatedAt, &resolvedAt, &closedAt,
		&onHoldSince, &t.OnHoldReason); err != nil {
		return nil, err
	}
	t.Priority = domain.Priority(priority)
	t.State = domain.State(state)

	var err error
	if t.CreatedAt, err = time.Parse(timeLayout, createdAt); err != nil {
		return nil, fmt.Errorf("sqlite: parse created_at %q: %w", createdAt, err)
	}
	if t.UpdatedAt, err = time.Parse(timeLayout, updatedAt); err != nil {
		return nil, fmt.Errorf("sqlite: parse updated_at %q: %w", updatedAt, err)
	}
	if resolvedAt.Valid {
		v, err := time.Parse(timeLayout, resolvedAt.String)
		if err != nil {
			return nil, fmt.Errorf("sqlite: parse resolved_at %q: %w", resolvedAt.String, err)
		}
		t.ResolvedAt = &v
	}
	if closedAt.Valid {
		v, err := time.Parse(timeLayout, closedAt.String)
		if err != nil {
			return nil, fmt.Errorf("sqlite: parse closed_at %q: %w", closedAt.String, err)
		}
		t.ClosedAt = &v
	}
	if onHoldSince.Valid {
		v, err := time.Parse(timeLayout, onHoldSince.String)
		if err != nil {
			return nil, fmt.Errorf("sqlite: parse on_hold_since %q: %w", onHoldSince.String, err)
		}
		t.OnHoldSince = &v
	}
	if userID.Valid {
		v := userID.Int64
		t.UserID = &v
	}
	if requesterUserID.Valid {
		v := requesterUserID.Int64
		t.RequesterUserID = &v
	}
	if workflowVersionID.Valid {
		v := workflowVersionID.Int64
		t.WorkflowVersionID = &v
	}
	return &t, nil
}
