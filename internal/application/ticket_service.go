package application

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/heohlee/tkt/internal/domain"
)

// TicketService implements the ticket use cases (ticket-management,
// ticket-state-machine, audit-log specs): create, transition, update, and
// read. Every mutation is audited with the actor from the session (D14) and
// persisted through the TicketUnitOfWork port, which applies the ticket
// write and its audit events atomically — a failed audit append rolls the
// ticket mutation back (no-silent-mutations contract). Read paths use the
// TicketStore port; numbering is the store's concern (D8).
type TicketService struct {
	tickets    TicketStore
	users      UserStore
	categories CategoryStore
	tx         TicketUnitOfWork
	builder    *ViewBuilder
	clock      domain.Clock
	// Workflow create path (design S5): resolved version store, runner, and
	// workflow unit of work. Wired only by
	// NewTicketServiceWithWorkflowCreate — nil keeps the legacy create path so
	// cmd/server and the HTTP harness compile unchanged until the SQLite
	// adapters land (PR5 Batch B).
	versions   WorkflowVersionStore
	runner     *WorkflowRunner
	workflowTx WorkflowUnitOfWork
	// SLA resolution (issue #211): resolves the commitment frozen onto NEW
	// tickets at creation. Wired only by NewTicketServiceWithWorkflowCreate —
	// nil keeps the legacy behaviour for callers that do not supply it (no
	// resolution, no commitment).
	sla *SLAService
	// followers resolves the staff subscribed to a ticket (issue #418), so the
	// state, priority, assignment and resolution changes below also reach the
	// people who asked to hear about it. Nil keeps the wiring without follower
	// fan-out.
	followers *FollowService
}

// WithFollowers wires the follower collaborator (issue #418) and returns the
// service, so the composition root chains it onto the constructor. Without it
// the ticket changes notify the requester and the assignee only, exactly as
// before the follower fan-out existed.
func (s *TicketService) WithFollowers(followers *FollowService) *TicketService {
	s.followers = followers
	return s
}

// NewTicketService wires the ticket use cases against the given ports: the
// ticket store (reads), user/category stores (validation refs), the
// unit-of-work (atomic ticket+audit mutations), the view builder (composed
// reads, D13), and the injected clock (D7). This constructor keeps the legacy
// create path; wire the workflow create path with
// NewTicketServiceWithWorkflowCreate.
func NewTicketService(tickets TicketStore, users UserStore, categories CategoryStore, tx TicketUnitOfWork, builder *ViewBuilder, clock domain.Clock) *TicketService {
	return newTicketService(tickets, users, categories, tx, builder, clock, nil, nil, nil, nil)
}

// NewTicketServiceWithWorkflowCreate wires the atomic create+pin+run path
// (design S5): Create resolves the category's current published version, pins
// that exact version id on the ticket, plans the initial automatic advancement
// with the WorkflowRunner, and submits ONE CreateTicketWithRun plan to the
// WorkflowUnitOfWork. A category without a published version is unavailable for
// new tickets (exact 422 category ValidationError, no writes). The trailing
// sla resolves the SLA commitment frozen onto new tickets at creation (issue
// #211): one service because SLAService already carries the store, the
// settings port and the clock; nil skips resolution entirely so tickets carry
// no commitment. SQLite
// implementations of WorkflowVersionStore/WorkflowUnitOfWork arrive with PR5
// Batch B; the application contract is served by fakes in Batch A.
func NewTicketServiceWithWorkflowCreate(tickets TicketStore, users UserStore, categories CategoryStore, tx TicketUnitOfWork, builder *ViewBuilder, clock domain.Clock, versions WorkflowVersionStore, runner *WorkflowRunner, workflowTx WorkflowUnitOfWork, sla *SLAService) *TicketService {
	return newTicketService(tickets, users, categories, tx, builder, clock, versions, runner, workflowTx, sla)
}

func newTicketService(tickets TicketStore, users UserStore, categories CategoryStore, tx TicketUnitOfWork, builder *ViewBuilder, clock domain.Clock, versions WorkflowVersionStore, runner *WorkflowRunner, workflowTx WorkflowUnitOfWork, sla *SLAService) *TicketService {
	return &TicketService{
		tickets:    tickets,
		users:      users,
		categories: categories,
		tx:         tx,
		builder:    builder,
		clock:      clock,
		versions:   versions,
		runner:     runner,
		workflowTx: workflowTx,
		sla:        sla,
	}
}

// CreateTicketInput is the creation payload. There is NO assignee input:
// Amendment 2 makes creation strictly unassigned (the handler rejects any
// assignee-carrying request before binding) so no application path can
// smuggle a creation-time assignee — person assignment happens only later
// through the pinned category workflow flow. There are no requester fields:
// the requester is ALWAYS the creating actor, derived from the session
// (ticket-management spec) — the caller can never file a ticket impersonating
// someone else.
type CreateTicketInput struct {
	Title       string
	Description string
	CategoryID  int64
	Priority    domain.Priority
	// Attachments are the files sent with the creation (issue #366); they are
	// validated with the rest of the payload, before anything is written.
	Attachments []domain.AttachmentUpload
}

// Create validates the payload, then persists ticket + created audit event
// in ONE unit-of-work call: the store assigns the ticket's ID and number
// (D8), stamps the event's TicketID, and rolls the ticket back if the audit
// append fails.
func (s *TicketService) Create(ctx context.Context, actor domain.User, in CreateTicketInput) (*domain.Ticket, error) {
	if strings.TrimSpace(in.Title) == "" {
		return nil, &domain.ValidationError{Field: "title", Message: domain.ErrMsgTitleRequired, Key: "error.title_required"}
	}
	if !domain.IsValidPriority(in.Priority) {
		return nil, &domain.InvalidPriorityError{Field: "priority", Message: domain.ErrMsgInvalidPriority}
	}
	if _, err := s.categories.GetByID(ctx, in.CategoryID); err != nil {
		return nil, err
	}

	now := s.clock.Now()
	// Attachments (issue #366) are validated here, with the rest of the
	// payload: a refused file refuses the creation before any write.
	files, err := stampedAttachments(in.Attachments, actor, now)
	if err != nil {
		return nil, err
	}
	// SLA resolution (issue #211): resolve the commitment to freeze ONCE,
	// after category validation and from the SAME now stamped on the ticket,
	// before either create path. A resolution error fails the whole create
	// with nothing written: a ticket silently lacking its commitment is a
	// data loss the SLA reports would then hide. A nil s.sla skips
	// resolution (legacy callers keep the no-commitment behaviour).
	var sla *domain.TicketSLA
	if s.sla != nil {
		resolved, err := s.sla.ResolveForCreate(ctx, in.CategoryID, in.Priority, now)
		if err != nil {
			return nil, err
		}
		sla = resolved
	}
	// Workflow create path (design S5): a category must have a published workflow
	// version to accept new tickets; the create pins that version and applies the
	// planned initial automatic advancement in one unit-of-work call. Without
	// published workflows the exact 422 category message is returned and nothing
	// is written.
	if s.workflowTx != nil {
		return s.createWithWorkflow(ctx, actor, in, now, sla, files)
	}

	t, event := newCreateTicket(actor, in, now)
	t.SLA = sla
	if err := s.tx.Create(ctx, TicketMutation{Ticket: t, Events: []domain.AuditEvent{event}, Attachments: files}); err != nil {
		return nil, err
	}
	return t, nil
}

// createWithWorkflow orchestrates the atomic create+pin+run contract: resolve
// the immutable current version once, require it (exact 422 category
// ValidationError when the category has no published workflow), pin the exact
// version id on the ticket, plan the initial automatic advancement, and submit
// ONE fixed CreateTicketWithRun plan to the WorkflowUnitOfWork. sla is the
// commitment resolved ONCE by Create from the ticket's own creation instant;
// it is set on the ticket before the unit-of-work call so the adapter freezes
// it in the same transaction. The service
// never retries, never falls back to the legacy create, and never writes
// itself — persistence atomicity is entirely the WorkflowUnitOfWork's
// responsibility (design S5 all-or-nothing: ticket + pin + created audit +
// active run + planned automatic operations).
func (s *TicketService) createWithWorkflow(ctx context.Context, actor domain.User, in CreateTicketInput, now time.Time, sla *domain.TicketSLA, files []domain.Attachment) (*domain.Ticket, error) {
	pv, err := s.versions.GetCurrentVersion(ctx, in.CategoryID)
	if err != nil {
		return nil, err
	}
	if pv == nil {
		return nil, &domain.ValidationError{Field: "category", Message: domain.ErrMsgCategoryWorkflowUnavailable, Key: "error.category_workflow_unavailable"}
	}

	t, event := newCreateTicket(actor, in, now)
	t.SLA = sla
	// Deep-snapshot the untrusted published definition EXACTLY ONCE at the
	// application trust boundary (createWithWorkflow): pv.Workflow is
	// store/caller-owned memory the adapter may cache or alias, and a concurrent
	// publisher can replace it between reads. The runner-planning definition and
	// the persisted CreateTicketWithRunInput.Workflow are two INDEPENDENT clones
	// derived from THIS single trusted snapshot, so a mutation of the original
	// can never yield operations from snapshot A and a persisted workflow from
	// snapshot B. pv.Workflow is never read again after this capture, and the
	// version id is pinned by value for the same reason.
	trusted := pv.Workflow.Clone()
	ver := pv.VersionID
	t.WorkflowVersionID = &ver
	plan, err := s.runner.PlanInitialAutomatic(ctx, *t, trusted.Clone(), pv.OnFinish)
	if err != nil {
		return nil, err
	}
	input := CreateTicketWithRunInput{
		CategoryID:        in.CategoryID,
		ExpectedVersionID: pv.VersionID,
		Workflow:          trusted.WithFinish(pv.OnFinish),
		Ticket:            t,
		CreatedAudit:      event,
		StartedAt:         now,
		ExpectedCursor:    0,
		ExpectedRunStatus: "active",
		Operations:        plan.Operations,
		NextCursor:        plan.NextCursor,
		NextRunStatus:     plan.NextRunStatus,
		NextTicketState:   plan.NextTicketState,
		Attachments:       files,
	}
	if plan.NextRunStatus == "completed" {
		ct := now
		input.CompletedAt = &ct
	}
	return s.workflowTx.CreateTicketWithRun(ctx, input)
}

// newCreateTicket builds the creation aggregate and its created audit event:
// requester is ALWAYS the creating session actor, timestamps come from the
// injected clock, and the created audit carries the session actor identity.
func newCreateTicket(actor domain.User, in CreateTicketInput, now time.Time) (*domain.Ticket, domain.AuditEvent) {
	t := &domain.Ticket{
		Title:           strings.TrimSpace(in.Title),
		Description:     in.Description,
		RequesterName:   actor.Name,
		RequesterEmail:  actor.Email,
		RequesterUserID: &actor.ID,
		CategoryID:      in.CategoryID,
		Priority:        in.Priority,
		State:           domain.StateNew,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	event := domain.AuditEvent{
		Actor:       actor.Name,
		ActorUserID: &actor.ID,
		Action:      domain.ActionCreated,
		CreatedAt:   now,
	}
	return t, event
}

// Assign sets or clears the ticket's assignee under the person-only
// assignment rules (ticket-access-assignment spec): only agent+ roles may
// assign (CapAssignTicket); the target must be an ACTIVE agent-plus person;
// the initial assignment (unassigned → person) never requires a reason,
// while a reassignment (person A → person B) ALWAYS requires a non-empty
// reason recorded in the audit event with the session actor as actor.
// Clearing the assignment (person → unassigned) is allowed without a
// reason. The read is scoped per role — agents may claim an unassigned
// ticket, reassign their OWN ticket, or take a desk teammate's ticket over
// for themselves (ScopeAssignable, issue #543), admin/root any ticket
// (ScopeAll) — so a ticket outside the agent's desks is ErrNotFound (no
// existence leak), and a teammate's ticket moved to anybody but the actor is
// Forbidden. Ticket + audit event persist in ONE unit-of-work call.
func (s *TicketService) Assign(ctx context.Context, actor domain.User, ticketID int64, assigneeID *int64, reason string) (*domain.Ticket, error) {
	if !NewPolicy().Capabilities(actor.Role).Require(CapAssignTicket) {
		return nil, &domain.ValidationError{Field: "user", Message: domain.ErrMsgUserRoleCannotAssign, Key: "error.user_role_cannot_assign"}
	}
	t, err := s.tickets.GetByID(ctx, ticketID, assignQuery(ctx, actor))
	if err != nil {
		return nil, err
	}
	// A closed ticket (resolved/closed/cancelled) is read-only except for its
	// state transition: assignment is refused BEFORE any store mutation
	// (closed-ticket read-only spec).
	if domain.IsClosed(t.State) {
		return nil, domain.NewForbiddenError(domain.ErrMsgClosedTicketReadOnly)
	}
	// A desk teammate's ticket (issue #543) changes hands only to the actor: the
	// reassignment to themselves is the one way a teammate takes it over, and it
	// still needs its reason below. Clearing it or handing it to a third person
	// is the holder's call, never a teammate's.
	if actor.Role == domain.RoleAgent && t.UserID != nil && *t.UserID != actor.ID &&
		(assigneeID == nil || *assigneeID != actor.ID) && apiTicketScope(ctx, actor, ScopeNone) != ScopeAll {
		return nil, domain.NewForbiddenError(ErrMsgTeammateReassignSelf)
	}
	var newAssignee *NotificationRecipient
	assigneeName := ""
	if assigneeID != nil {
		if actor.Role == domain.RoleAgent && t.UserID == nil && *assigneeID != actor.ID {
			return nil, domain.NewForbiddenError("agents may only claim tickets for themselves")
		}
		user, err := s.users.GetByID(ctx, *assigneeID)
		if err != nil {
			return nil, err
		}
		if !user.Active {
			return nil, domain.NewInactiveUserError("user")
		}
		if !user.Role.AtLeast(domain.RoleAgent) {
			return nil, &domain.ValidationError{Field: "user", Message: domain.ErrMsgAssignTargetRole, Key: "error.assign_target_role"}
		}
		if user.IsService() {
			return nil, &domain.ValidationError{Field: "user", Message: domain.ErrMsgAssignTargetService, Key: "error.assign_target_service"}
		}
		// The assignment target is already loaded and validated, so it is the
		// notification candidate: S10 tells the new assignee about the
		// assignment (and the actor rule drops a self-claim). Its display name is
		// the fact the followers' row carries.
		newAssignee = recipientOf(user)
		assigneeName = user.Name
	}
	// Same assignee (or both unassigned): no-op — no event, no refresh.
	if t.UserID != nil && assigneeID != nil && *t.UserID == *assigneeID {
		return t, nil
	}
	// Reassignment (person A → person B) always requires a non-empty reason.
	if t.UserID != nil && assigneeID != nil && strings.TrimSpace(reason) == "" {
		return nil, domain.NewReassignReasonRequiredError()
	}

	followers, err := s.followers.followerRecipients(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	// The outgoing assignee is dropped: this change takes the ticket away from
	// them, so a row about its new holder would address somebody it locked out.
	followers = withoutRecipient(followers, t.UserID)

	now := s.clock.Now()
	from := ""
	if t.UserID != nil {
		from = strconv.FormatInt(*t.UserID, 10)
	}
	to := ""
	if assigneeID != nil {
		to = strconv.FormatInt(*assigneeID, 10)
	}
	field := "user"
	event := domain.AuditEvent{
		TicketID:    t.ID,
		Actor:       actor.Name,
		ActorUserID: &actor.ID,
		Action:      domain.ActionUpdate,
		Field:       &field,
		FromValue:   &from,
		ToValue:     &to,
		CreatedAt:   now,
	}
	if r := strings.TrimSpace(reason); r != "" {
		event.Reason = &r
	}
	t.UserID = assigneeID
	t.UpdatedAt = now
	mutation := TicketMutation{
		Ticket:        t,
		Events:        []domain.AuditEvent{event},
		Notifications: assignmentNotifications(t, newAssignee, assigneeName, &actor.ID, now, followers),
	}
	if err := s.tx.Update(ctx, mutation); err != nil {
		return nil, err
	}
	return t, nil
}

// Transition moves the ticket through the domain state machine, stamps the
// audit event with the session actor, and persists ticket + audit event in
// ONE unit-of-work call (atomic; a failed audit append rolls the transition
// back). Authorization is enforced server-side BEFORE the read or any state
// change: role user never transitions (ticket-state-machine spec), and the
// scoped read restricts agents to their own assigned tickets — an
// out-of-scope ticket is ErrNotFound (ticket-access spec). Note: the
// requester's exit from resolved is the separate RejectResolution path. Every
// reopen through here — from resolved, closed or cancelled — states its reason
// and detaches the workflow pin (issue #542), exactly as a rejected resolution
// does. A ticket on hold that reaches a terminal state ends its hold in the
// same atomic write (issue #352 S5).
func (s *TicketService) Transition(ctx context.Context, actor domain.User, ticketID int64, to domain.State, reason string) (*domain.Ticket, error) {
	if !NewPolicy().Capabilities(actor.Role).Require(CapEditTicket) {
		return nil, domain.NewForbiddenError(domain.ErrMsgUserCannotTransition)
	}
	t, err := mutableTicket(ctx, s.tickets, actor, ticketID)
	if err != nil {
		return nil, err
	}
	// Manual-closure gate (state-machine delta): a manual resolved -> closed
	// transition on a ticket that HAS a requester is rejected for every actor —
	// closure of a requester-owned resolution is exclusively the requester's
	// confirmation path. Requester-NULL tickets keep manual agent closure.
	from := t.State
	if from == domain.StateResolved && to == domain.StateClosed && t.RequesterUserID != nil {
		return nil, domain.NewForbiddenError(ErrMsgClosureRequiresConfirmation)
	}
	// Resolving or cancelling a ticket that is on hold ends the hold in the SAME
	// write (issue #352 S5): the resume runs FIRST, because the domain refuses
	// any terminal state over a live hold, and it re-applies the paused working
	// time to the frozen resolution instants at THIS instant. Non-terminal moves
	// keep the hold and stay on the ordinary Update path.
	now := s.clock.Now()
	var hold *HoldWrite
	var pausedAt time.Time
	events := make([]domain.AuditEvent, 0, 2)
	if t.IsOnHold() && domain.IsClosed(to) {
		var resumeEvent *domain.AuditEvent
		var rerr error
		pausedAt, resumeEvent, rerr = t.ResumeFromHold(now)
		if rerr != nil {
			return nil, rerr
		}
		resumeEvent.Actor = actor.Name
		resumeEvent.ActorUserID = &actor.ID
		expected := pausedAt
		hold = &HoldWrite{ExpectedOnHoldSince: &expected}
		events = append(events, *resumeEvent)
	}
	event, err := t.Transition(to, reason, now)
	if err != nil {
		return nil, err
	}
	// Any reopen voids the workflow (issue #542), exactly as a rejected
	// resolution does: the run already ended with the terminal state, so the
	// ticket continues as a manual ticket handled by the people involved, and
	// no workflow step can target it again. The nil pin rides this one write.
	if to == domain.StateInProgress && domain.IsClosed(from) {
		t.WorkflowVersionID = nil
	}
	event.Actor = actor.Name
	event.ActorUserID = &actor.ID
	// Closure attribution (audit-log delta): a manual agent closure of a
	// requester-NULL ticket is stamped manual_agent; requester-confirmed and
	// workflow-terminal closures attribute themselves elsewhere (D1).
	if to == domain.StateClosed && from == domain.StateResolved {
		via := domain.ClosureViaManualAgent
		event.ClosureVia = &via
	}
	events = append(events, *event)
	r, err := ticketChangeRecipients(ctx, s.users, s.followers, t)
	if err != nil {
		return nil, err
	}
	// S10 state row (#344): requester and assignee, with the resolve move
	// asking the requester to confirm instead; the ticket's followers hear the
	// plain state change (issue #418). Ending a hold on the way to a terminal
	// state adds no notification of its own: the state change is the news.
	notifications := stateChangeNotifications(t, from, to, &actor.ID, event.CreatedAt, r)
	if hold != nil {
		// The shift is computed only once the move is legal: a refused transition
		// must not read the SLA or the calendar on its way out.
		shifted, serr := s.shiftResolveForHold(ctx, t.ID, pausedAt, now)
		if serr != nil {
			return nil, serr
		}
		hold.Ticket = t
		hold.ShiftedSLA = shifted
		hold.Events = events
		hold.Notifications = notifications
		if err := s.tx.UpdateHold(ctx, *hold); err != nil {
			return nil, err
		}
		return t, nil
	}
	if err := s.tx.Update(ctx, TicketMutation{Ticket: t, Events: events, Notifications: notifications}); err != nil {
		return nil, err
	}
	return t, nil
}

// PutOnHold pauses the ticket's resolution clock while it waits for the
// requester (issue #352 S3). Authorization is the same as Transition — the
// CapEditTicket gate runs BEFORE the read, so a role user is refused without
// ever loading the ticket — and the read is the strict mutation scope, so an
// agent's out-of-scope ticket is ErrNotFound (no existence leak). The pause
// reason is mandatory: the domain refuses a blank one, a ticket already on hold
// and a closed ticket BEFORE any field changes, so every rejection writes
// nothing. The hold is persisted through the compare-and-set hold write with a
// nil expectation (the ticket was not on hold); the frozen SLA is NOT touched
// here — only the resume shifts it.
func (s *TicketService) PutOnHold(ctx context.Context, actor domain.User, ticketID int64, reason string) (*domain.Ticket, error) {
	if !NewPolicy().Capabilities(actor.Role).Require(CapEditTicket) {
		return nil, domain.NewForbiddenError(domain.ErrMsgUserCannotEdit)
	}
	t, err := mutableTicket(ctx, s.tickets, actor, ticketID)
	if err != nil {
		return nil, err
	}
	event, err := t.PutOnHold(reason, s.clock.Now())
	if err != nil {
		return nil, err
	}
	event.Actor = actor.Name
	event.ActorUserID = &actor.ID
	requester, err := recipientFacts(ctx, s.users, t.RequesterUserID)
	if err != nil {
		return nil, err
	}
	write := HoldWrite{
		Ticket:        t,
		Events:        []domain.AuditEvent{*event},
		Notifications: onHoldNotifications(t, &actor.ID, event.CreatedAt, requester),
	}
	if err := s.tx.UpdateHold(ctx, write); err != nil {
		return nil, err
	}
	return t, nil
}

// ResumeFromHold takes the ticket off hold (issue #352 S1: the agent's manual
// resume) and re-applies the working time spent paused to the frozen resolution
// instants. Authorization matches PutOnHold and Transition. The compare-and-set
// expectation is the hold instant the READ observed, handed back by the domain
// resume itself, so a concurrent resume or re-hold refuses this write with a
// *domain.HoldConflictError instead of shifting the SLA twice.
func (s *TicketService) ResumeFromHold(ctx context.Context, actor domain.User, ticketID int64) (*domain.Ticket, error) {
	if !NewPolicy().Capabilities(actor.Role).Require(CapEditTicket) {
		return nil, domain.NewForbiddenError(domain.ErrMsgUserCannotEdit)
	}
	t, err := mutableTicket(ctx, s.tickets, actor, ticketID)
	if err != nil {
		return nil, err
	}
	now := s.clock.Now()
	pausedAt, event, err := t.ResumeFromHold(now)
	if err != nil {
		return nil, err
	}
	shifted, err := s.shiftResolveForHold(ctx, t.ID, pausedAt, now)
	if err != nil {
		return nil, err
	}
	event.Actor = actor.Name
	event.ActorUserID = &actor.ID
	write := HoldWrite{
		Ticket:              t,
		ExpectedOnHoldSince: &pausedAt,
		ShiftedSLA:          shifted,
		Events:              []domain.AuditEvent{*event},
	}
	if err := s.tx.UpdateHold(ctx, write); err != nil {
		return nil, err
	}
	return t, nil
}

// shiftResolveForHold asks the SLA service to move the frozen resolution
// instants by the working time the ticket spent paused (issue #352 S2). The
// legacy NewTicketService wiring carries no SLA collaborator: no commitment was
// resolved for its tickets, so there is nothing to shift and the answer is nil
// (the hold write then leaves the SLA side untouched).
func (s *TicketService) shiftResolveForHold(ctx context.Context, ticketID int64, pausedAt, resumedAt time.Time) (*domain.TicketSLA, error) {
	if s.sla == nil {
		return nil, nil
	}
	return s.sla.ShiftForHold(ctx, ticketID, pausedAt, resumedAt)
}

// ConfirmResolution closes a requester-owned resolved ticket on the
// requester's explicit OK (confirmation-closure delta): requester says yes,
// the ticket becomes closed with closed_at stamped and resolved_at kept, and
// the audit event is attributed as requester_confirmation under the
// requester's identity. Authorization is the identity predicate (D3), NOT a
// role capability: agents/admins/root can read the ticket and get Forbidden;
// an out-of-scope role user gets NotFound from the scoped read (which already
// denies). A non-resolved state is rejected by the state machine with no
// write. No capability gate here by design: role user must reach this path —
// it is the one role-user mutation the carve-out grants.
func (s *TicketService) ConfirmResolution(ctx context.Context, actor domain.User, ticketID int64) (*domain.Ticket, error) {
	t, err := mutableTicket(ctx, s.tickets, actor, ticketID)
	if err != nil {
		return nil, err
	}
	if !isTicketRequester(actor, t) {
		return nil, domain.NewForbiddenError(ErrMsgNotTicketRequester)
	}
	event, err := t.Transition(domain.StateClosed, "", s.clock.Now())
	if err != nil {
		return nil, err
	}
	event.Actor = actor.Name
	event.ActorUserID = &actor.ID
	via := domain.ClosureViaRequesterConfirmation
	event.ClosureVia = &via
	r, err := ticketChangeRecipients(ctx, s.users, s.followers, t)
	if err != nil {
		return nil, err
	}
	mutation := TicketMutation{
		Ticket: t,
		Events: []domain.AuditEvent{*event},
		// The assignee and the ticket's followers learn the resolution was
		// confirmed; the requester is the actor and is never told about their own
		// answer.
		Notifications: resolutionNotifications(t, domain.NotificationResolutionConfirmed,
			domain.StateResolved, t.State, &actor.ID, event.CreatedAt, r),
	}
	if err := s.tx.Update(ctx, mutation); err != nil {
		return nil, err
	}
	return t, nil
}

// RejectResolution returns a requester-owned resolved ticket to in_progress
// on the requester's explicit NO (confirmation-closure delta): the same
// identity gate as ConfirmResolution — scoped read, then isTicketRequester,
// else Forbidden (readable roles) or NotFound (out-of-scope role users). For
// a workflow-pinned ticket the rejection DETACHES the workflow link
// (WorkflowVersionID nil-ed, D4): the ticket continues as a manual ticket and
// no further workflow step can target it — an in-flight ApplyWorkflowPlan
// already fails on the persisted-pin recheck with a typed conflict, and the
// pending-actions presentation reads the nil pin as no workflow. The
// detachment is a pure field nil-ing persisted by the existing full-row
// update: ONE s.tx.Update persists the reopened ticket row and the single
// requester-attributed audit event atomically — rejection is a manual
// transition, never a workflow operation (no plan, no cursor/step/answer
// mutation, actor is the requester, not "workflow"). An already-manual ticket
// is a plain resolved -> in_progress reopen; resolved_at is cleared by the
// domain transition (ticket-management delta). Any state other than resolved
// is refused as an invalid transition with no write (issue #494). The
// requester's optional reason (issue #541) — the one reopen whose reason stays
// optional (issue #542) — is stored trimmed as the transition's audit note and
// on the resolution_rejected rows, so Activity, the bell and the email quote
// it; a blank reason stores neither.
func (s *TicketService) RejectResolution(ctx context.Context, actor domain.User, ticketID int64, reason string) (*domain.Ticket, error) {
	t, err := mutableTicket(ctx, s.tickets, actor, ticketID)
	if err != nil {
		return nil, err
	}
	if !isTicketRequester(actor, t) {
		return nil, domain.NewForbiddenError(ErrMsgNotTicketRequester)
	}
	// Only a resolution can be rejected (issue #494): the domain move refuses
	// every other state before anything changes.
	event, err := t.RejectResolution(reason, s.clock.Now())
	if err != nil {
		return nil, err
	}
	t.WorkflowVersionID = nil
	event.Actor = actor.Name
	event.ActorUserID = &actor.ID
	note := event.Note
	r, err := ticketChangeRecipients(ctx, s.users, s.followers, t)
	if err != nil {
		return nil, err
	}
	// The assignee and the ticket's followers learn the resolution was
	// rejected; the requester is the actor and is never told about their own
	// answer. Each row carries its own copy of the reason.
	notifications := resolutionNotifications(t, domain.NotificationResolutionRejected,
		domain.StateResolved, t.State, &actor.ID, event.CreatedAt, r)
	for i := range notifications {
		if note != nil {
			copied := *note
			notifications[i].Note = &copied
		}
	}
	mutation := TicketMutation{
		Ticket:        t,
		Events:        []domain.AuditEvent{*event},
		Notifications: notifications,
	}
	if err := s.tx.Update(ctx, mutation); err != nil {
		return nil, err
	}
	return t, nil
}

// Update applies field edits (title, priority). The description and the
// category are immutable after creation — they exist on the aggregate but
// the update surface (TicketUpdate) does not carry them, so they can never
// be changed or audited here. Assignment changes do NOT belong here: they
// go through Assign, which enforces the reason and target rules
// (ticket-access-assignment spec) — Update rejects assignment fields so the
// reassignment-reason rule cannot be bypassed through a generic edit.
// Authorization is enforced server-side BEFORE the read: role user never
// edits (design route policy: edit requires an assigned agent or
// admin/root); the scoped read restricts agents to their own assigned
// tickets (ticket-access spec).
func (s *TicketService) Update(ctx context.Context, actor domain.User, ticketID int64, u domain.TicketUpdate) (*domain.Ticket, error) {
	if !NewPolicy().Capabilities(actor.Role).Require(CapEditTicket) {
		return nil, domain.NewForbiddenError(domain.ErrMsgUserCannotEdit)
	}
	if u.UserID != nil || u.ClearUserID {
		return nil, &domain.ValidationError{Field: "user", Message: domain.ErrMsgAssignmentViaAssign, Key: "error.assignment_via_assign"}
	}
	t, err := mutableTicket(ctx, s.tickets, actor, ticketID)
	if err != nil {
		return nil, err
	}
	// A closed ticket (resolved/closed/cancelled) is read-only except for its
	// state transition: field edits are refused BEFORE any store mutation
	// (closed-ticket read-only spec).
	if domain.IsClosed(t.State) {
		return nil, domain.NewForbiddenError(domain.ErrMsgClosedTicketReadOnly)
	}

	events, err := t.ApplyUpdate(u, s.clock.Now())
	if err != nil {
		return nil, err
	}
	for i := range events {
		events[i].Actor = actor.Name
		events[i].ActorUserID = &actor.ID
	}
	// S10 edit rows and the maintainer's decision (L4): a priority edit tells
	// the requester and the assignee, and every other edit (title, description)
	// tells nobody.
	var notifications []domain.Notification
	for _, ev := range events {
		if ev.Field == nil || *ev.Field != "priority" {
			continue
		}
		r, err := ticketChangeRecipients(ctx, s.users, s.followers, t)
		if err != nil {
			return nil, err
		}
		notifications = priorityChangeNotifications(t, domain.Priority(derefString(ev.FromValue)),
			domain.Priority(derefString(ev.ToValue)), &actor.ID, ev.CreatedAt, r)
	}
	if err := s.tx.Update(ctx, TicketMutation{Ticket: t, Events: events, Notifications: notifications}); err != nil {
		return nil, err
	}
	return t, nil
}

// GetByID returns the composed detail view — ticket, category, assigned
// user (inactive users stay visible), comment timeline, and audit history
// (D13) — scoped to the actor's ticket access scope, or a NotFoundError
// when the ticket is absent OR outside the actor's scope (ticket-access
// spec: direct lookup is denied for out-of-scope tickets). The comment
// visibility scope derives from the same session role: only agents+ include
// internal (staff-only) comments (comment-visibility spec).
func (s *TicketService) GetByID(ctx context.Context, actor domain.User, id int64) (*TicketView, error) {
	includeInternal := NewPolicy().Capabilities(actor.Role).Require(CapCommentInternal)
	// Read-only detail uses the widened READ scope (ScopeAssignedOrClaimable for
	// agents) so a claim-pending ticket on the actor's desk is visible; the
	// mutation paths keep the strict scopedQuery and never inherit this widening.
	return s.builder.TicketView(ctx, id, readQuery(ctx, actor, TicketQuery{}), includeInternal)
}

// stampedAttachments validates one submission's files (issue #366) and stamps
// each with its uploader and the operation instant. No files answers nil.
func stampedAttachments(uploads []domain.AttachmentUpload, actor domain.User, now time.Time) ([]domain.Attachment, error) {
	if len(uploads) == 0 {
		return nil, nil
	}
	files, err := domain.ValidateAttachments(uploads)
	if err != nil {
		return nil, err
	}
	for i := range files {
		uploader := actor.ID
		files[i].UploaderUserID = &uploader
		files[i].CreatedAt = now
	}
	return files, nil
}
