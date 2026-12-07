package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// commentStore implements application.CommentStore (task 4.3): the
// append-only comment timeline (comment-timeline spec). There is no update
// or delete path — the port surface is the guard.
type commentStore struct {
	db *sql.DB
}

var _ application.CommentStore = (*commentStore)(nil)

func newCommentStore(db *sql.DB) *commentStore { return &commentStore{db: db} }

// Add stores c, assigning c.ID. A comment referencing an unknown ticket
// or user, or with an empty body, fails the FK / CHECK constraint. The
// visibility is persisted; an empty visibility falls back to 'public' — the
// migration 0003 DEFAULT that backfills legacy rows, mirrored here so
// legacy callers that omit visibility keep producing public comments (5.4).
// The authorship columns (migration 0013) persist as given; an empty
// AuthorRole — the "unknown / legacy" domain value — is stored as SQL NULL
// because the column CHECK only admits the four roles.
//
// This is the STORE-level insert (fixtures, seeds, direct store use). The
// production comment path is CommentUnitOfWork.Add, which inserts through the
// same insertCommentTx and adds the comment's notifications in the same
// transaction (issue #344 spec S12).
func (cs *commentStore) Add(ctx context.Context, c *domain.Comment) error {
	return insertCommentTx(ctx, cs.db, c)
}

// ListByTicket returns the ticket's comments in creation order (ASC); the
// id tiebreak preserves insertion order when timestamps are equal.
// includeInternal=false excludes internal (staff-only) rows at the SQL
// boundary — a user-role actor never receives internal content
// (comment-visibility spec: filtering precedes composition).
func (cs *commentStore) ListByTicket(ctx context.Context, ticketID int64, includeInternal bool) ([]domain.Comment, error) {
	where := "ticket_id = ?"
	if !includeInternal {
		where += " AND visibility = 'public'"
	}
	rows, err := cs.db.QueryContext(ctx,
		`SELECT id, ticket_id, author, body, visibility, created_at, author_user_id, author_role, closing_note FROM comments
		 WHERE `+where+` ORDER BY created_at ASC, id ASC`, ticketID)
	if err != nil {
		return nil, fmt.Errorf("sqlite: list comments: %w", err)
	}
	defer rows.Close()

	var out []domain.Comment
	for rows.Next() {
		var c domain.Comment
		var vis, createdAt string
		var authorUserID sql.NullInt64
		var authorRole sql.NullString
		if err := rows.Scan(&c.ID, &c.TicketID, &c.Author, &c.Body, &vis, &createdAt, &authorUserID, &authorRole, &c.ClosingNote); err != nil {
			return nil, fmt.Errorf("sqlite: scan comment: %w", err)
		}
		if authorUserID.Valid {
			v := authorUserID.Int64
			c.AuthorUserID = &v
		}
		if authorRole.Valid {
			c.AuthorRole = domain.Role(authorRole.String)
		}
		c.Visibility = domain.CommentVisibility(vis)
		if c.CreatedAt, err = time.Parse(timeLayout, createdAt); err != nil {
			return nil, fmt.Errorf("sqlite: parse comment created_at %q: %w", createdAt, err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sqlite: list comments: %w", err)
	}
	return out, nil
}
