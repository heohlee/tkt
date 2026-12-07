package application

import (
	"context"
	"errors"

	"github.com/heohlee/tkt/internal/domain"
)

// Authorization failure messages for application-layer identity and
// policy gates (application package scope; domain error shapes carry them).
const (
	// ErrMsgClosureRequiresConfirmation rejects a manual resolved -> closed
	// transition on a ticket that has a requester: the resolution closure is
	// exclusively the requester's confirmation path (state-machine and
	// role-authorization deltas: denied for every actor).
	ErrMsgClosureRequiresConfirmation = "a requester-owned resolved ticket can only be closed by the requester's confirmation"
	// ErrMsgNotTicketRequester rejects a confirmation or rejection action by
	// an actor who is not the persisted ticket's requester (role-authorization
	// delta: confirm/reject are requester-only identity paths, no role bypass).
	ErrMsgNotTicketRequester = "only the ticket requester can confirm or reject the resolution"
	// ErrMsgClosingNoteWithoutResolution rejects a closing note on a workflow
	// completion that does not resolve the ticket (issue #541).
	ErrMsgClosingNoteWithoutResolution = "a closing note is only accepted when the step resolves the ticket"
	// ErrMsgTicketViewOnly refuses a change to a ticket the actor can view but
	// not change: a desk teammate's ticket, or one still waiting for a claim
	// (issue #543). Viewing it never authorizes resolving, holding, resuming,
	// cancelling, reopening or editing it.
	ErrMsgTicketViewOnly = "only the assignee can change this ticket"
	// ErrMsgTeammateReassignSelf refuses an agent who moves a desk teammate's
	// ticket to anybody but themselves (issue #543): taking it over is the only
	// assignment a teammate may make.
	ErrMsgTeammateReassignSelf = "you can only reassign a teammate's ticket to yourself"
)

// Capability identifies a single server-side permission (role-authorization
// spec: every authorization check is enforced at the application boundary
// BEFORE any query or view composition; template gating never substitutes
// for a server check). Capabilities follow the closed role hierarchy:
// each role inherits every lower-role capability.
type Capability string

const (
	// CapCreateTicket allows creating tickets (any authenticated role; a
	// user-role actor's tickets start unassigned — ticket-management spec).
	CapCreateTicket Capability = "tickets.create"
	// CapEditTicket allows editing tickets and transitioning state
	// (agent+: assigned-only within scope; admin/root: any ticket).
	CapEditTicket Capability = "tickets.edit"
	// CapAssignTicket allows assignment (agent+ only; assignment must
	// target an active agent-plus person — ticket-access spec).
	CapAssignTicket Capability = "tickets.assign"
	// CapCommentPublic allows public comments on tickets within scope.
	CapCommentPublic Capability = "comments.public"
	// CapCommentInternal allows internal (staff-only) comments (agent+).
	CapCommentInternal Capability = "comments.internal"
	// CapManageUsers allows user create/update/deactivate/delete (admin+).
	CapManageUsers Capability = "users.manage"
	// CapChangeRole allows role changes between user and agent (admin+;
	// root additionally grants and removes admin).
	CapChangeRole Capability = "users.change_role"
	// CapGrantAdmin allows granting or removing the admin role (root only).
	CapGrantAdmin Capability = "users.grant_admin"
	// CapManageDesks allows desk and membership management (admin+).
	CapManageDesks Capability = "desks.manage"
	// CapManageCategories allows category management (admin+).
	CapManageCategories Capability = "categories.manage"
	// CapViewTicketMetrics permits the administrative queue metrics read.
	CapViewTicketMetrics Capability = "tickets.metrics.view"
	// CapManageSettings allows instance-wide configuration (the Settings screen).
	// It is deliberately NOT CapManageUsers: the two were the same thing only
	// while a single appearance setting existed, and reusing the user-management
	// capability would make every future settings route inherit a grant whose
	// meaning is about managing people, not about configuring the instance.
	CapManageSettings Capability = "settings.manage"
	// CapManageEmail allows the SMTP settings and the test email (issue
	// #362). Root only: the SMTP credentials are the instance's own, so an
	// administrator manages the instance without holding them.
	CapManageEmail Capability = "email.manage"
	// CapManageAPI permits administration of service users and API keys.
	CapManageAPI Capability = "api.manage"
	// CapToggleAPI permits switching API access on or off.
	CapToggleAPI Capability = "api.toggle"
)

// capabilityMatrix maps each role to its granted capabilities. The empty
// role grants nothing (fail closed); admin deliberately excludes
// CapGrantAdmin (root-only — role-authorization matrix).
var capabilityMatrix = map[domain.Role][]Capability{
	domain.RoleUser: {
		CapCreateTicket,
		CapCommentPublic,
	},
	domain.RoleAgent: {
		CapCreateTicket,
		CapEditTicket,
		CapAssignTicket,
		CapCommentPublic,
		CapCommentInternal,
	},
	domain.RoleAdmin: {
		CapCreateTicket,
		CapEditTicket,
		CapAssignTicket,
		CapCommentPublic,
		CapCommentInternal,
		CapManageUsers,
		CapChangeRole,
		CapManageDesks,
		CapManageCategories,
		CapViewTicketMetrics,
		CapManageSettings,
		CapManageAPI,
	},
	domain.RoleRoot: {
		CapCreateTicket,
		CapEditTicket,
		CapAssignTicket,
		CapCommentPublic,
		CapCommentInternal,
		CapManageUsers,
		CapChangeRole,
		CapGrantAdmin,
		CapManageDesks,
		CapManageCategories,
		CapViewTicketMetrics,
		CapManageSettings,
		CapManageEmail,
		CapManageAPI,
		CapToggleAPI,
	},
}

// Capabilities is the immutable set of permissions granted to an actor.
type Capabilities struct {
	caps map[Capability]bool
}

// Require reports whether the capability is granted. Unknown capabilities
// and an empty (unset) capability set are denied — authorization fails
// closed, never silently.
func (c Capabilities) Require(cap Capability) bool {
	return c.caps[cap]
}

// TicketScope is the actor's ticket read scope (ticket-access-assignment
// spec), derived from the role before any store query:
//
//	ScopeOwned       user:  only tickets the actor created (requester = self)
//	ScopeAssigned    agent: only tickets assigned to the actor
//	ScopeAll         admin/root: the full queue, including unassigned tickets
//	ScopeAssignable  agent: unassigned tickets, tickets assigned to the actor,
//	                 OR a desk teammate's ticket — the assignment read scope
//	                 (agents may claim an unassigned ticket, reassign their
//	                 own, or take a desk teammate's ticket over for
//	                 themselves; the service refuses any other target)
type TicketScope int

const (
	ScopeNone       TicketScope = iota // no ticket access (unknown role)
	ScopeOwned                         // requester = self
	ScopeAssigned                      // user_id = self
	ScopeAll                           // full queue
	ScopeAssignable                    // agent assignment scope: self, unassigned, or a ticket of a desk the actor belongs to
	// ScopeAssignedOrClaimable is the agent READ scope (design S6, issue #543):
	// assigned to the actor, OR an active workflow run whose pinned immutable step
	// at the current cursor is assign_to_desk[claim] whose desk contains the actor,
	// OR a ticket of a desk the actor is an active member of (a desk teammate's
	// ticket, whoever holds it and whatever its state). The ticket's desk is the
	// one the ticket detail names: the desk of the run's current routing step,
	// else the desk of its latest workflow routing. It is a READ-ONLY widening,
	// plus commenting and following, which every reader of a ticket's staff side
	// may do. It is NEVER the change scope — transition, hold, resume and edit
	// keep ScopeAssigned/ScopeAll (mutableTicket), and assignment keeps
	// ScopeAssignable with its own target rules, so visibility never authorizes
	// a change.
	ScopeAssignedOrClaimable
)

// Policy is the single authorization authority. Handlers and services
// derive the actor's capabilities and ticket scope from the session role
// and enforce them BEFORE calling any store or composing any view
// (role-authorization spec: central server-side checks, not HTTP-only
// guards and not template hiding).
type Policy struct{}

// NewPolicy returns the shared policy instance. It is stateless and safe
// for concurrent use.
func NewPolicy() *Policy { return &Policy{} }

// Capabilities returns the permission set granted to the actor's role.
// Every role inherits all lower-role capabilities; the empty role grants
// nothing.
func (p *Policy) Capabilities(role domain.Role) Capabilities {
	raw, ok := capabilityMatrix[role]
	if !ok {
		return Capabilities{caps: map[Capability]bool{}}
	}
	caps := make(map[Capability]bool, len(raw))
	for _, c := range raw {
		caps[c] = true
	}
	return Capabilities{caps: caps}
}

// CanManageUser reports whether actor may manage a target user. Protected root
// accounts and admin peers are denied before any presentation or mutation path.
func (p *Policy) CanManageUser(actor, target domain.Role) bool {
	if !actor.Valid() || !target.Valid() || !p.Capabilities(actor).Require(CapManageUsers) {
		return false
	}
	return target != domain.RoleRoot && !(actor == domain.RoleAdmin && target == domain.RoleAdmin)
}

// CanGrantUserRole reports whether actor may assign the proposed role. Root is
// never a grantable role and unknown values fail closed.
func (p *Policy) CanGrantUserRole(actor, target domain.Role) bool {
	if !actor.Valid() || !target.Valid() || !p.Capabilities(actor).Require(CapChangeRole) {
		return false
	}
	switch target {
	case domain.RoleUser, domain.RoleAgent:
		return true
	case domain.RoleAdmin:
		return p.Capabilities(actor).Require(CapGrantAdmin)
	default:
		return false
	}
}

// TicketScope returns the actor's ticket access scope for their role.
// Unknown roles get ScopeNone so reads return nothing (fail closed).
func (p *Policy) TicketScope(role domain.Role) TicketScope {
	switch role {
	case domain.RoleUser:
		return ScopeOwned
	case domain.RoleAgent:
		return ScopeAssigned
	case domain.RoleAdmin, domain.RoleRoot:
		return ScopeAll
	default:
		return ScopeNone
	}
}

// ReadScope returns the READ-only ticket scope for list/detail (design S6): an
// agent widens to ScopeAssignedOrClaimable so they see tickets pending a claim on
// their desk and every ticket of their desks (issue #543), while user and
// admin/root keep their read scope. This is the scope
// stamped on read-only queries (GetByID/List/Search). Mutation paths must keep
// using TicketScope/scopedQuery (strict assigned/all) so claim visibility never
// authorizes an edit, comment, transition, or generic assignment.
func (p *Policy) ReadScope(role domain.Role) TicketScope {
	switch role {
	case domain.RoleUser:
		return ScopeOwned
	case domain.RoleAgent:
		return ScopeAssignedOrClaimable
	case domain.RoleAdmin, domain.RoleRoot:
		return ScopeAll
	default:
		return ScopeNone
	}
}

// mutableTicket reads the ticket a CHANGE applies to under the strict change
// scope (scopedQuery). A ticket the actor may only view — a desk teammate's
// ticket or one waiting for a claim (issue #543) — is refused as forbidden,
// the project's answer to an action the reader is not allowed; a ticket the
// actor cannot view at all stays NotFound, so the refusal never reveals a
// ticket's existence to somebody outside its desk. A second read that fails
// for any other reason (a cancelled context, a store error) reports that
// failure, never a missing ticket.
func mutableTicket(ctx context.Context, tickets TicketStore, actor domain.User, ticketID int64) (*domain.Ticket, error) {
	t, err := tickets.GetByID(ctx, ticketID, scopedQuery(ctx, actor, TicketQuery{}))
	if err == nil || !errors.Is(err, domain.ErrNotFound) {
		return t, err
	}
	_, readErr := tickets.GetByID(ctx, ticketID, readQuery(ctx, actor, TicketQuery{}))
	switch {
	case readErr == nil:
		return nil, domain.NewForbiddenError(ErrMsgTicketViewOnly)
	case !errors.Is(readErr, domain.ErrNotFound):
		return nil, readErr
	}
	return nil, err
}

// isTicketRequester reports whether the actor is the persisted ticket's
// requester (identity check, no role bypass — the requireFormActor precedent
// at workflow_runner.go). This is deliberately NOT a Capability:
// capabilities are role-keyed and would wrongly authorize agents/admins,
// whom the role-authorization delta explicitly denies confirmation.
func isTicketRequester(actor domain.User, t *domain.Ticket) bool {
	return t.RequesterUserID != nil && *t.RequesterUserID == actor.ID
}

// scopedQuery returns q restricted to the actor's ticket access scope
// (ticket-access spec): the policy derives the scope from the session role
// and stamps the query BEFORE any store call, so scoped store methods
// exclude unauthorized rows and the actor never sees tickets outside their
// scope (design "Domain, Contracts": policy → scoped store query). It is
// the STRICT mutation/read-baseline scope: an ordinary agent is ScopeAssigned.
// The explicit tickets:all API scope widens eligible service actors only.
func scopedQuery(ctx context.Context, actor domain.User, q TicketQuery) TicketQuery {
	q.Scope = apiTicketScope(ctx, actor, NewPolicy().TicketScope(actor.Role))
	q.ActorID = actor.ID
	return q
}

// readQuery returns q restricted to the actor's READ scope (design S6): an
// agent widens to ScopeAssignedOrClaimable so list/detail reads surface tickets
// waiting on a claim to the actor's desk, while the strict TicketScope remains
// the mutation baseline (never widened here). Used only by read-only paths.
func readQuery(ctx context.Context, actor domain.User, q TicketQuery) TicketQuery {
	q.Scope = apiTicketScope(ctx, actor, NewPolicy().ReadScope(actor.Role))
	q.ActorID = actor.ID
	return q
}

// apiTicketScope widens only the authenticated agent service caller. It never
// changes role capabilities, requester identity gates, or assignment rules.
func apiTicketScope(ctx context.Context, actor domain.User, ordinary TicketScope) TicketScope {
	if ticketScopeAll(ctx) && actor.Active && actor.IsService() && actor.Role == domain.RoleAgent {
		return ScopeAll
	}
	return ordinary
}

// assignQuery returns the assignment read scope (ticket-access-assignment
// spec): ordinary agents can reach their own or unassigned tickets; admin/root
// and tickets:all service actors can reach all. Assignment's role and target
// guards remain in the service after this scoped read.
func assignQuery(ctx context.Context, actor domain.User) TicketQuery {
	q := TicketQuery{ActorID: actor.ID}
	switch actor.Role {
	case domain.RoleAgent:
		q.Scope = ScopeAssignable
	case domain.RoleAdmin, domain.RoleRoot:
		q.Scope = ScopeAll
	default:
		q.Scope = ScopeNone
	}
	q.Scope = apiTicketScope(ctx, actor, q.Scope)
	return q
}
