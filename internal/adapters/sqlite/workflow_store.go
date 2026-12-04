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

type workflowStore struct{ db *sql.DB }

var _ application.WorkflowStore = (*workflowStore)(nil)
var _ application.WorkflowVersionStore = (*workflowStore)(nil)

func newWorkflowStore(db *sql.DB) *workflowStore { return &workflowStore{db: db} }

// GetCurrentVersion resolves a category's current saved workflow for ticket
// creation (WorkflowVersionStore, design S5) and for the builder's read.
// Availability is a saved version: the query reads
// category_workflows.current_version_id joined to the IMMUTABLE
// workflow_versions row. A category with no row returns (nil, nil) — the
// application answers the exact 422 category-unavailable message and writes
// nothing. The returned PublishedWorkflow.Workflow is parsed fresh from the
// stored canonical JSON, so it is a deep INDEPENDENT snapshot owned by the
// caller (no aliasing of store memory).
func (w *workflowStore) GetCurrentVersion(ctx context.Context, categoryID int64) (*application.PublishedWorkflow, error) {
	var (
		ver      int64
		version  int64
		steps    string
		onFinish string
		pubBy    sql.NullInt64
		pubName  sql.NullString
		pubAt    string
	)
	err := w.db.QueryRowContext(ctx, `SELECT wv.id, wv.version_no, wv.steps_json, wv.on_finish,
			wv.published_by_user_id, u.name, wv.published_at
		FROM category_workflows cw
		JOIN workflow_versions wv ON wv.id = cw.current_version_id AND wv.category_id = cw.category_id
		LEFT JOIN users u ON u.id = wv.published_by_user_id
		WHERE cw.category_id = ?`, categoryID).Scan(&ver, &version, &steps, &onFinish, &pubBy, &pubName, &pubAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil // no saved version: unavailable
	}
	if err != nil {
		return nil, fmt.Errorf("sqlite: get current version: %w", err)
	}
	wf, err := domain.ParseWorkflowDefinition([]byte(steps))
	if err != nil {
		return nil, fmt.Errorf("sqlite: parse current workflow: %w", err)
	}
	// The immutable steps_json must be a VALID closed definition: domain
	// validation runs after JSON decode so a corrupt/unknown persisted snapshot
	// returns an error and never escapes as a usable current workflow.
	if iss := wf.Validate(); len(iss) > 0 {
		return nil, fmt.Errorf("sqlite: invalid current workflow: %v", iss)
	}
	out := &application.PublishedWorkflow{
		CategoryID: categoryID,
		VersionID:  ver,
		VersionNo:  version,
		OnFinish:   domain.OnFinish(onFinish),
		Workflow:   wf,
	}
	if pubBy.Valid {
		by := pubBy.Int64
		out.PublishedByUserID = &by
	}
	out.PublishedByName = pubName.String
	if out.PublishedAt, err = time.Parse(timeLayout, pubAt); err != nil {
		return nil, fmt.Errorf("sqlite: parse published_at %q: %w", pubAt, err)
	}
	return out, nil
}

// SaveVersion is the ONE authoring write: saving IS publishing (S3). Inside one
// immediate transaction it
//
//  1. parses and validates the definition with the desk facts read IN THE SAME
//     transaction (ValidateForSave), so an unrunnable workflow is refused with
//     its issues and nothing is written, and a desk cannot be emptied or deleted
//     between the check and the version insert;
//  2. compares the category's current version number with expectedVersionNo
//     (0 = no version yet). A mismatch writes NOTHING and returns
//     application.ErrVersionConflict, so an editor whose tab is stale can never
//     overwrite the newer save;
//  3. inserts the next immutable version with its on-finish setting and points
//     category_workflows at it. The pointer is NOT NULL, so the workflow row is
//     created by the first save: a category with no saved version has no row.
func (w *workflowStore) SaveVersion(ctx context.Context, categoryID int64, steps []byte, onFinish domain.OnFinish, expectedVersionNo int64, by *int64) (int64, []domain.WorkflowValidationIssue, error) {
	def, err := domain.ParseWorkflowDefinition(steps)
	if err != nil {
		return 0, []domain.WorkflowValidationIssue{{Step: 1, Field: "steps", Message: err.Error()}}, nil
	}
	tx, err := beginImmediate(ctx, w.db, "save workflow version")
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback()

	facts, err := readDeskFacts(ctx, tx.QueryContext)
	if err != nil {
		return 0, nil, err
	}
	if iss := def.ValidateForSave(func(deskID int64) (string, int, bool) {
		f, ok := facts[deskID]
		return f.name, f.members, ok
	}); len(iss) > 0 {
		return 0, iss, nil
	}

	current, err := currentVersionNoTx(ctx, tx, categoryID)
	if err != nil {
		return 0, nil, err
	}
	if current != expectedVersionNo {
		return 0, nil, application.ErrVersionConflict
	}
	next := current + 1
	now := formatTime(time.Now().UTC())
	res, err := tx.ExecContext(ctx, `INSERT INTO workflow_versions (category_id, version_no, steps_json, on_finish, published_by_user_id, published_at)
		VALUES (?, ?, ?, ?, ?, ?)`, categoryID, next, string(steps), string(onFinish), nullableInt64(by), now)
	if err != nil {
		return 0, nil, fmt.Errorf("sqlite: insert workflow version: %w", err)
	}
	vid, err := res.LastInsertId()
	if err != nil {
		return 0, nil, fmt.Errorf("sqlite: workflow version id: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO category_workflows (category_id, current_version_id) VALUES (?, ?)
		ON CONFLICT(category_id) DO UPDATE SET current_version_id = excluded.current_version_id`, categoryID, vid); err != nil {
		return 0, nil, fmt.Errorf("sqlite: switch current workflow version: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, nil, fmt.Errorf("sqlite: save workflow version commit: %w", err)
	}
	return next, nil, nil
}

// currentVersionNoTx reads the category's current version number, or 0 when the
// category has no saved version (no category_workflows row). The pointer is NOT
// NULL, so the join never needs a NULL branch.
func currentVersionNoTx(ctx context.Context, tx *sql.Tx, categoryID int64) (int64, error) {
	var version int64
	err := tx.QueryRowContext(ctx, `SELECT wv.version_no FROM category_workflows cw
		JOIN workflow_versions wv ON wv.id = cw.current_version_id AND wv.category_id = cw.category_id
		WHERE cw.category_id = ?`, categoryID).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("sqlite: read current workflow version number: %w", err)
	}
	return version, nil
}

// deskFact is one desk's name and the number of members who could actually act on
// a ticket: active users holding agent, admin or root.
type deskFact struct {
	name    string
	members int
}

// deskActiveAgentCount is the ONE desk agent-count predicate in the SQLite
// adapter. It is written once because the workflow save gate (readDeskFacts)
// and the catalog tree (ListTreeDesks) must agree about who can act on a desk:
// active, and agent or above — the same set the executor's least_loaded
// selection admits. The alias `ds` is the desk table in both queries on purpose,
// so the constant can be pasted into either SELECT.
const deskActiveAgentCount = `(SELECT COUNT(*)
		    FROM desk_members dm
		    JOIN users u ON u.id = dm.user_id
		   WHERE dm.desk_id = ds.id
		     AND u.active = 1
		     AND u.role IN ('agent', 'admin', 'root'))`

// allDeskFacts resolves every desk's name and the number of members who could
// actually act on a ticket. An absent desk is simply not in the map, which is
// what makes the rule report "choose a desk".
func (w *workflowStore) allDeskFacts(ctx context.Context) (map[int64]deskFact, error) {
	return readDeskFacts(ctx, w.db.QueryContext)
}

// Share the exact membership predicate between read-only summaries and the
// transaction-bound save gate, without opening a second pooled connection.
func readDeskFacts(ctx context.Context, query func(context.Context, string, ...any) (*sql.Rows, error)) (map[int64]deskFact, error) {
	rows, err := query(ctx, `
		SELECT ds.id, ds.name, `+deskActiveAgentCount+`
		  FROM desks ds`)
	if err != nil {
		return nil, fmt.Errorf("sqlite: read desk facts: %w", err)
	}
	defer rows.Close()
	facts := map[int64]deskFact{}
	for rows.Next() {
		var id int64
		var f deskFact
		if err := rows.Scan(&id, &f.name, &f.members); err != nil {
			return nil, fmt.Errorf("sqlite: scan desk facts: %w", err)
		}
		facts[id] = f
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sqlite: desk facts rows: %w", err)
	}
	return facts, nil
}

// ListSummaries answers every category's workflow facts in three passes, never a
// read per row: the current version and its steps, the open-ticket counts, and
// the desk facts the "cannot run" check needs.
//
// "Cannot run" is RE-DERIVED from the SAVED definition on every read (S7): a
// workflow whose desks all had members when it was saved must still be reported
// as broken once those desks are emptied, and a warning-free save means the
// check cannot have been cached anywhere.
func (w *workflowStore) ListSummaries(ctx context.Context) ([]application.WorkflowSummary, error) {
	// Two passes on purpose. This store's pool can hold a single connection (the
	// test DSN does), so issuing a second query while these rows are still open
	// would block on itself. Collect the raw columns, close the rows, then resolve
	// desk facts once for the whole list.
	type rawSummary struct {
		id      int64
		name    string
		version sql.NullInt64
		steps   sql.NullString
	}
	rows, err := w.db.QueryContext(ctx, `SELECT c.id, c.name, wv.version_no, wv.steps_json
		FROM categories c
		LEFT JOIN category_workflows cw ON cw.category_id = c.id
		LEFT JOIN workflow_versions wv ON wv.id = cw.current_version_id
		ORDER BY c.id ASC`)
	if err != nil {
		return nil, fmt.Errorf("sqlite: list summaries: %w", err)
	}
	var raw []rawSummary
	for rows.Next() {
		var r rawSummary
		if err := rows.Scan(&r.id, &r.name, &r.version, &r.steps); err != nil {
			rows.Close()
			return nil, fmt.Errorf("sqlite: scan summary: %w", err)
		}
		raw = append(raw, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("sqlite: summaries rows: %w", err)
	}
	rows.Close()

	// A second query, deliberately after the cursor above is closed: this store's
	// pool can hold a single connection and a nested query would block on itself.
	// "Open" means not closed and not cancelled — resolved counts, because an
	// unconfirmed resolution is still work somebody owes.
	openByCategory := map[int64]int{}
	countRows, err := w.db.QueryContext(ctx, `
		SELECT category_id, COUNT(*) FROM tickets
		 WHERE state IN ('new', 'in_progress', 'resolved')
		 GROUP BY category_id`)
	if err != nil {
		return nil, fmt.Errorf("sqlite: count open tickets: %w", err)
	}
	for countRows.Next() {
		var cid int64
		var n int
		if err := countRows.Scan(&cid, &n); err != nil {
			countRows.Close()
			return nil, fmt.Errorf("sqlite: scan open tickets: %w", err)
		}
		openByCategory[cid] = n
	}
	if err := countRows.Err(); err != nil {
		countRows.Close()
		return nil, fmt.Errorf("sqlite: open ticket rows: %w", err)
	}
	countRows.Close()

	facts, err := w.allDeskFacts(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]application.WorkflowSummary, 0, len(raw))
	for _, r := range raw {
		s := application.WorkflowSummary{CategoryID: r.id, CategoryName: r.name, OpenTickets: openByCategory[r.id]}
		if r.version.Valid && r.steps.Valid {
			s.Version = int(r.version.Int64)
			def, perr := domain.ParseWorkflowDefinition([]byte(r.steps.String))
			switch {
			case perr != nil:
				// A saved definition that cannot be read is a broken category, not a
				// silent one: say so rather than reporting nothing.
				s.CannotRun = application.MsgRef("error.workflow_unreadable")
			default:
				if iss := def.ValidateForSave(func(deskID int64) (string, int, bool) {
					f, ok := facts[deskID]
					return f.name, f.members, ok
				}); len(iss) > 0 {
					b := iss[0]
					if b.ReasonKey != "" {
						s.CannotRun = application.MsgValues(b.ReasonKey, b.ReasonArgs...)
					} else {
						s.CannotRun = application.Data(b.Reason)
					}
				}
			}
		}
		out = append(out, s)
	}
	return out, nil
}
func (w *workflowStore) ListAvailableCategories(ctx context.Context) ([]domain.Category, error) {
	rows, err := w.db.QueryContext(ctx, `SELECT c.id, c.name, c.description, c.created_at FROM categories c JOIN category_workflows cw ON cw.category_id=c.id ORDER BY c.id ASC`)
	if err != nil {
		return nil, fmt.Errorf("sqlite: available: %w", err)
	}
	defer rows.Close()
	var out []domain.Category
	for rows.Next() {
		// scanCategoryFrom consumes all four columns selected above.
		c, err := scanCategoryFrom(rows)
		if err != nil {
			return nil, fmt.Errorf("sqlite: scan available: %w", err)
		}
		out = append(out, *c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sqlite: available rows: %w", err)
	}
	return out, nil
}
