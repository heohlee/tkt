package domain

import (
	"errors"
	"fmt"
)

// English user-facing message constants (D5): single source of truth in the
// domain. The HTTP adapter maps typed errors to status codes, never rewrites
// these messages.
const (
	ErrMsgTransitionNotAllowed      = "transition not allowed"
	ErrMsgReopenReasonRequired      = "a reason is required to reopen the ticket"
	ErrMsgCancelReasonRequired      = "a reason is required to cancel the ticket"
	ErrMsgTitleRequired             = "title is required"
	ErrMsgInvalidPriority           = "invalid priority"
	ErrMsgConflictingUserAssignment = "cannot assign and unassign the user at the same time"
	ErrMsgPasswordRequired          = "password is required"
	ErrMsgCommentBodyRequired       = "comment body is required"
	ErrMsgUserNameRequired          = "name is required"
	ErrMsgUserEmailRequired         = "email is required"
	ErrMsgCategoryNameRequired      = "category name is required"
	ErrMsgUserInactive              = "user is inactive"
	ErrMsgUserRoleCannotAssign      = "user role cannot assign tickets"
	ErrMsgAssignTargetRole          = "assignment target must be an agent or above"
	// ErrMsgAssignTargetService refuses a service user as an assignee (issue
	// #488): desks and people assign work to people only.
	ErrMsgAssignTargetService         = "a service user cannot be assigned tickets"
	ErrMsgReassignReasonRequired      = "a reason is required to reassign the ticket"
	ErrMsgUserCannotTransition        = "user role cannot transition tickets"
	ErrMsgUserCannotEdit              = "user role cannot edit tickets"
	ErrMsgAssignmentViaAssign         = "assignment changes must use the assign flow"
	ErrMsgBootstrapUnavailable        = "first-user setup is no longer available"
	ErrMsgRootProtected               = "the root account is protected"
	ErrMsgCommentVisibilityInvalid    = "invalid comment visibility"
	ErrMsgUserCannotCommentInternal   = "user role cannot add internal comments"
	ErrMsgCommentOnClosedTicket       = "comments on closed tickets are not allowed"
	ErrMsgClosedTicketReadOnly        = "closed tickets cannot be modified"
	ErrMsgCategoryWorkflowUnavailable = "category is not available for new tickets — publish its workflow first"
	ErrMsgCreateUnassignedOnly        = "tickets are created unassigned — assignment happens later through the category flow"
	ErrMsgSolutionTooLong             = "solution must be 2,000 characters or fewer"
	ErrMsgHoldReasonRequired          = "a reason is required to put the ticket on hold"
	ErrMsgTicketAlreadyOnHold         = "the ticket is already on hold"
	ErrMsgTicketNotOnHold             = "the ticket is not on hold"
	ErrMsgTicketOnHold                = "take the ticket off hold before closing it"
	ErrMsgHoldConflict                = "the ticket's hold changed meanwhile — reload the ticket and try again"
	// Attachment messages (issue #366). The ones carrying a file name are
	// formats: the English catalogue entry is the same format, so the English
	// UI and the Message read identically.
	ErrMsgAttachmentTooManyFmt        = "you can attach at most %d files at a time"
	ErrMsgAttachmentNameRequired      = "every attached file needs a name"
	ErrMsgAttachmentEmptyFmt          = "%s is empty"
	ErrMsgAttachmentTooLargeFmt       = "%s is larger than 10 MB"
	ErrMsgAttachmentTypeNotAllowedFmt = "%s cannot be attached: only images, PDF, Office documents, text files and zip files are allowed"
	// ErrMsgCategoryNotRunnable is read by the REQUESTER on the ticket form and by
	// an agent on a stalled step, so it names no mechanism and points at the only
	// person who can act. One wording covers both: the cause is the same category
	// fact — nobody available to take its tickets.
	ErrMsgCategoryNotRunnable = "no one can take tickets in this category right now — an administrator needs to review it"
)

// Sentinel errors naming the store contract failures (ports.go uses them as
// ErrNotFound/ErrDuplicate/ErrReferenced). The typed errors below carry
// structured data and satisfy errors.Is against these sentinels.
var (
	ErrNotFound                 = errors.New("not found")
	ErrDuplicate                = errors.New("duplicate")
	ErrReferenced               = errors.New("referenced")
	ErrBootstrapUnavailable     = errors.New("bootstrap unavailable")
	ErrRootProtected            = errors.New("root protected")
	ErrWorkflowPositionConflict = errors.New("workflow position conflict")
	// ErrWorkflowUnrunnable names the store-contract failure where a workflow
	// cannot advance because nothing can act on its current step. It lives here,
	// with the other contract sentinels (ErrNotFound, ErrDuplicate, ErrReferenced),
	// so the adapter can return it and the HTTP layer can map it.
	ErrWorkflowUnrunnable = errors.New("workflow unrunnable")
	// ErrHoldConflict names the store-contract failure where a hold change
	// lost a race (issue #352): the stored hold is not the one the caller
	// read, so nothing was written.
	ErrHoldConflict = errors.New("hold conflict")
)

// HoldConflictError reports a hold change refused because the stored hold
// changed after the caller read it (issue #352). It satisfies errors.Is
// against ErrHoldConflict.
type HoldConflictError struct {
	TicketID int64
}

func (e *HoldConflictError) Error() string { return ErrMsgHoldConflict }

func (e *HoldConflictError) Is(target error) bool { return target == ErrHoldConflict }

// ValidationError reports a field-level validation failure (422).
//
// Key and Args, when set, name the SAME finding as structured data for the
// presentation layer (issue #335, S8): Key is a catalogue entry every shipped
// locale carries and Args are the values its sentence interpolates (a step
// position, a priority enum, a field key). The English Message stays the
// single source of the wording and an error built without a key renders its
// Message verbatim, so English bytes never change. The domain owns no locale
// logic; it only names the fact.
type ValidationError struct {
	Field   string
	Message string
	Key     string
	Args    []any
}

func (e *ValidationError) Error() string { return e.Message }

// InvalidTransitionError reports a move rejected by the transition matrix (422).
type InvalidTransitionError struct {
	From, To State
	Message  string
}

func (e *InvalidTransitionError) Error() string { return e.Message }

func NewInvalidTransitionError(from, to State) *InvalidTransitionError {
	return &InvalidTransitionError{
		From:    from,
		To:      to,
		Message: fmt.Sprintf("%s from %s to %s", ErrMsgTransitionNotAllowed, from, to),
	}
}

// ReopenReasonRequiredError reports a closed reopen without a reason (422).
type ReopenReasonRequiredError struct {
	Message string
}

func (e *ReopenReasonRequiredError) Error() string { return e.Message }

func NewReopenReasonRequiredError() *ReopenReasonRequiredError {
	return &ReopenReasonRequiredError{Message: ErrMsgReopenReasonRequired}
}

// ReassignReasonRequiredError reports an assignment change from person A to
// person B without a reason (422, ticket-access-assignment spec: the initial
// unassigned → person assignment never needs a reason; a reassignment
// ALWAYS does).
type ReassignReasonRequiredError struct {
	Message string
}

func (e *ReassignReasonRequiredError) Error() string { return e.Message }

func NewReassignReasonRequiredError() *ReassignReasonRequiredError {
	return &ReassignReasonRequiredError{Message: ErrMsgReassignReasonRequired}
}

// ForbiddenError reports an action the actor's role is not permitted to
// perform (403): a capability-gated operation the actor may still be able
// to READ — e.g. a user-role owner cannot transition or edit their own
// ticket (ticket-state-machine spec: role user MUST NOT perform
// transitions; design route policy: edit requires an assigned agent or
// admin/root). The check runs at the application boundary BEFORE any store
// mutation, so denied actors change nothing.
type ForbiddenError struct {
	Message string
}

func (e *ForbiddenError) Error() string { return e.Message }

func NewForbiddenError(message string) *ForbiddenError {
	return &ForbiddenError{Message: message}
}

// InvalidPriorityError reports an unsupported priority value (422).
type InvalidPriorityError struct {
	Field   string
	Message string
}

func (e *InvalidPriorityError) Error() string { return e.Message }

// InactiveUserError reports an operation that assigns a deactivated user
// (422, user-management spec). The user's historical assignments stay.
type InactiveUserError struct {
	Field   string
	Message string
}

func (e *InactiveUserError) Error() string { return e.Message }

func NewInactiveUserError(field string) *InactiveUserError {
	return &InactiveUserError{Field: field, Message: ErrMsgUserInactive}
}

// NotFoundError reports a missing entity (404). Kind names the entity
// ("ticket", "user", "category", "session"); ID carries the structured
// identifier for the handler. The message deliberately omits the ID.
type NotFoundError struct {
	Kind string
	ID   any
}

func (e *NotFoundError) Error() string { return fmt.Sprintf("%s not found", e.Kind) }

func (e *NotFoundError) Is(target error) bool { return target == ErrNotFound }

// DuplicateError reports a uniqueness violation (409): the email or name
// already exists.
type DuplicateError struct {
	Kind string
	Name string
}

func (e *DuplicateError) Error() string {
	return fmt.Sprintf("%s %q already exists", e.Kind, e.Name)
}

func (e *DuplicateError) Is(target error) bool { return target == ErrDuplicate }

// ReferencedError reports a delete blocked by references (409): the user is
// assigned to tickets or the category is used by tickets. Deactivation is the
// removal path for such entities.
type ReferencedError struct {
	Kind string
	ID   any
}

func (e *ReferencedError) Error() string {
	return fmt.Sprintf("%s is referenced and cannot be deleted", e.Kind)
}

func (e *ReferencedError) Is(target error) bool { return target == ErrReferenced }

// BootstrapUnavailableError reports that the first-user bootstrap cannot run
// because a user already exists (role-authorization "Concurrent bootstrap",
// user-management "Bootstrap unavailable with users present"). It is the
// deliberate failure of the concurrent /setup loser and of any later visitor
// racing the bootstrap; the setup flow redirects to login instead of
// surfacing an error page.
type BootstrapUnavailableError struct {
	Message string
}

func (e *BootstrapUnavailableError) Error() string { return e.Message }

func NewBootstrapUnavailableError() *BootstrapUnavailableError {
	return &BootstrapUnavailableError{Message: ErrMsgBootstrapUnavailable}
}

func (e *BootstrapUnavailableError) Is(target error) bool {
	return target == ErrBootstrapUnavailable
}

// RootProtectedError reports an action the root invariants forbid
// (role-authorization "Root Invariants"): editing, deactivating, deleting,
// or granting/demoting the root account. No actor — including root itself —
// may perform these actions; the typed error lets the adapter answer 403
// before any store call mutates state.
type RootProtectedError struct {
	Message string
}

func (e *RootProtectedError) Error() string { return e.Message }

func NewRootProtectedError() *RootProtectedError {
	return &RootProtectedError{Message: ErrMsgRootProtected}
}

func (e *RootProtectedError) Is(target error) bool { return target == ErrRootProtected }

// WorkflowPositionConflictError reports a stale or mismatched workflow cursor (422).
type WorkflowPositionConflictError struct {
	Message string
}

func (e *WorkflowPositionConflictError) Error() string { return e.Message }

func (e *WorkflowPositionConflictError) Is(target error) bool {
	return target == ErrWorkflowPositionConflict
}

func NewWorkflowPositionConflictError(msg string) *WorkflowPositionConflictError {
	if msg == "" {
		msg = "workflow position conflict"
	}
	return &WorkflowPositionConflictError{Message: msg}
}

// WorkflowUnrunnableError reports that a workflow cannot advance because nothing
// can act on its current step: the desk it routes to has no eligible member, or
// a human step was reached with nobody assigned.
//
// It exists so this state stops arriving at the HTTP layer as an unwrapped
// sentinel and falling through mapError's default arm to a bare 500. The admin
// who published it never sees a 500; the requester who pays should not either.
// The default message is requester-facing, so it names no mechanism.
type WorkflowUnrunnableError struct {
	Message string
}

func (e *WorkflowUnrunnableError) Error() string { return e.Message }

func (e *WorkflowUnrunnableError) Is(target error) bool { return target == ErrWorkflowUnrunnable }

func NewWorkflowUnrunnableError(msg string) *WorkflowUnrunnableError {
	if msg == "" {
		msg = ErrMsgCategoryNotRunnable
	}
	return &WorkflowUnrunnableError{Message: msg}
}
