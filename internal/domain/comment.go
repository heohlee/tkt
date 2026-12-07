package domain

import "time"

// CommentVisibility is the audience of a comment (comment-visibility spec):
// public comments are visible to every actor within the ticket's access
// scope; internal comments are staff-only (agent+). Role user SHALL create
// and read only public comments.
type CommentVisibility string

const (
	// CommentPublic is visible to every actor within ticket scope.
	CommentPublic CommentVisibility = "public"
	// CommentInternal is staff-only (agent+); user-role actors must never
	// receive its content.
	CommentInternal CommentVisibility = "internal"
)

// Valid reports whether v is a legal visibility value. Unknown values are
// invalid — authorization fails closed, never silently.
func (v CommentVisibility) Valid() bool {
	return v == CommentPublic || v == CommentInternal
}

// Comment is a single entry on a ticket's chronological, append-only timeline
// (comment-timeline spec). Author is the logged-in user taken from the
// session (D14); the domain never fills it. Visibility is the comment's
// audience (comment-visibility spec): public or internal.
type Comment struct {
	ID       int64
	TicketID int64
	Author   string
	// AuthorUserID is the acting session user's id (design: "Events store
	// session actor ID/snapshot"). NULL for legacy/backfill comments whose
	// actor id is not provable.
	AuthorUserID *int64
	// AuthorRole is the author's role SNAPSHOT taken when the comment is
	// written — never a live join against users.role, so a later role
	// change must not rewrite what a historical comment was. The empty
	// value means "unknown / legacy".
	AuthorRole Role
	Body       string
	Visibility CommentVisibility
	// ClosingNote marks the public note an agent left while completing the
	// workflow step that resolves the ticket (issue #541): the timeline reads
	// it as "resolved the ticket" instead of "added a public comment". It is
	// only ever written by that completion, inside its own transaction.
	ClosingNote bool
	CreatedAt   time.Time
}
