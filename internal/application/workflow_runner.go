package application

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/heohlee/tkt/internal/domain"
)

type WorkflowRunner struct {
	clock domain.Clock
	// followers resolves the staff subscribed to a ticket (issue #418), so a
	// workflow-driven state change also reaches them. Nil keeps the wiring
	// without follower fan-out.
	followers *FollowService
}

func NewWorkflowRunner(c domain.Clock) *WorkflowRunner { return &WorkflowRunner{clock: c} }

// WithFollowers wires the follower collaborator (issue #418) and returns the
// runner, so the composition root chains it onto the constructor. Without it a
// planned state change notifies the requester and the assignee only.
func (r *WorkflowRunner) WithFollowers(followers *FollowService) *WorkflowRunner {
	r.followers = followers
	return r
}

// PlanInitialAutomatic plans a fresh run's creation-time automatic advancement
// (design S5): from cursor 0, every automatic step (least_loaded and the runtime
// finish step) is planned until a human-pending step (claim or form) stops the
// walk or the definition ends. The walk is over steps.WithFinish(onFinish), so a
// workflow whose every step is automatic resolves or closes its ticket at
// creation, and the authored step indexes never move. Ticket state changes only
// on the in-memory copy; the planned transitions carry the exact
// Ticket.Transition facts (actor "workflow", NULL user id, timestamps) for the
// adapter. The caller (TicketService.Create) pins the resolved version id before
// submitting the plan, so a later save never alters an in-flight create.
func (r *WorkflowRunner) PlanInitialAutomatic(_ context.Context, ticket domain.Ticket, wf domain.WorkflowDefinition, onFinish domain.OnFinish) (InitialAutomaticPlan, error) {
	// The AUTHORED steps are what the store persisted, so they are what must be
	// valid; the finish step is appended after that check and is never authored.
	if iss := wf.Validate(); len(iss) > 0 {
		return InitialAutomaticPlan{}, issueError(iss[0])
	}
	steps := wf.WithFinish(onFinish)
	copyTicket := ticket
	ops, next, err := advanceAutomatics(WorkflowExecutionSnapshot{Workflow: steps}, &copyTicket, nil, 0, r.clock.Now())
	if err != nil {
		return InitialAutomaticPlan{}, err
	}
	status := "active"
	if next >= len(steps) {
		status = "completed"
	}
	return InitialAutomaticPlan{Operations: ops, NextCursor: next, NextRunStatus: status, NextTicketState: copyTicket.State}, nil
}

// issueError reports one validation finding as the typed error the callers
// already map, keeping its catalogue key so the message follows the instance
// language. A finding with no key of its own (internal parse detail) falls back
// to the generic entry, so the error is never keyless.
func issueError(iss domain.WorkflowValidationIssue) error {
	key := iss.Key
	if key == "" {
		key = "error.workflow_invalid"
	}
	return &domain.ValidationError{Field: iss.Field, Message: iss.Message, Key: key, Args: iss.Args}
}

func (r *WorkflowRunner) PlanComplete(ctx context.Context, snap WorkflowExecutionSnapshot, cmd CompleteWorkflowCommand) (WorkflowMutationPlan, error) {
	if cmd.ExpectedPosition <= 0 || snap.Run == nil || snap.Ticket == nil || snap.Run.Status != "active" {
		return WorkflowMutationPlan{}, domain.NewWorkflowPositionConflictError("workflow position conflict")
	}
	// The snapshot carries the AUTHORED steps (the views and the persisted
	// answers read those); a run walks them followed by the version's finish
	// setting, so the same resolve/close terminal logic closes the run as its
	// final automatic step.
	//
	// An EMPTY authored definition is the shape a run has once every authored
	// step is complete, so it is not a shape problem here: the version's own
	// validity was proven when it was saved (ValidateForSave requires at least
	// one step) and the unit of work re-proves the stored definition before any
	// write.
	if len(snap.Workflow) > 0 {
		if iss := snap.Workflow.Validate(); len(iss) > 0 {
			return WorkflowMutationPlan{}, issueError(iss[0])
		}
	}
	snap.Workflow = snap.Workflow.WithFinish(snap.OnFinish)
	if len(snap.Workflow) == 0 {
		return WorkflowMutationPlan{}, domain.NewWorkflowPositionConflictError("workflow position conflict")
	}
	exp := cmd.ExpectedPosition - 1
	if exp != snap.Run.CurrentStepIndex || exp < 0 || exp >= len(snap.Workflow) {
		return WorkflowMutationPlan{}, domain.NewWorkflowPositionConflictError("workflow position conflict")
	}
	step := snap.Workflow[exp]
	ticket := *snap.Ticket
	now := r.clock.Now()
	actor := cmd.ActorUserID
	actorName := cmd.ActorName
	var ops []WorkflowOperation

	// Read-only lifecycle guard: a non-terminal step MUST NOT complete on a
	// resolved/closed/cancelled ticket; automatic terminal steps follow their
	// own state matrices instead (resolve/close from resolved/closed complete
	// as a no-op, cancelled rejects with no writes — ticket-workflow-execution
	// spec).
	if domain.IsClosed(ticket.State) && step.Type != domain.StepResolve && step.Type != domain.StepClose {
		return WorkflowMutationPlan{}, &domain.ValidationError{Field: "state", Message: "workflow step cannot complete in current ticket state", Key: "error.workflow_step_state"}
	}

	stepAudit := func(action string) {
		// Seal the exact zero-based pinned index onto the semantic completion
		// audit: it is the only correlation key the view may use (PR10). A
		// fresh allocation per event prevents later cursor moves from aliasing
		// an already-sealed index.
		idx := exp
		ops = append(ops, WorkflowStepOperation{StepIndex: exp, Audit: domain.AuditEvent{TicketID: ticket.ID, Actor: actorName, ActorUserID: &actor, Action: action, StepIndex: &idx, CreatedAt: now}})
	}
	switch step.Type {
	case domain.StepAssignToDesk:
		if step.AssignToDesk == nil {
			return WorkflowMutationPlan{}, &domain.ValidationError{Field: "type", Message: "assign_to_desk requires config"}
		}
		switch step.AssignToDesk.Strategy {
		case domain.StrategyClaim:
			claim, err := newClaimOperation(ticket, exp, step.AssignToDesk.DeskID, actor, actorName, now)
			if err != nil {
				return WorkflowMutationPlan{}, err
			}
			if claim != nil {
				ops = append(ops, *claim)
				// A claim assigns the claimant as the ticket assignee (a same-person
				// claim is already the owner, an unassigned claim takes ownership).
				// Reflect that on the local copy so NextAssigneeUserID and the final
				// plan facts agree with the persisted assignment the adapter rechecks.
				ticket.UserID = &actor
			}
			op, err := inProgressTransitionOp(&ticket, exp, now)
			if err != nil {
				return WorkflowMutationPlan{}, err
			}
			if op != nil {
				ops = append(ops, *op)
			}
			// A claim's visible completion IS its contextual assignment row (the
			// structured "Assigned to …" timeline entry); no separate workflow_step
			// audit is emitted.
		case domain.StrategyLeastLoaded:
			ops = append(ops, LeastLoadedAssignmentOperation{StepIndex: exp, DeskID: step.AssignToDesk.DeskID})
			op, err := inProgressTransitionOp(&ticket, exp, now)
			if err != nil {
				return WorkflowMutationPlan{}, err
			}
			if op != nil {
				ops = append(ops, *op)
			}
		default:
			return WorkflowMutationPlan{}, &domain.ValidationError{Field: "strategy", Message: "unknown strategy"}
		}
	case domain.StepForm:
		if step.Form == nil {
			return WorkflowMutationPlan{}, &domain.ValidationError{Field: "type", Message: "form requires config"}
		}
		if err := requireFormActor(ticket, step.Form.Actor, actor); err != nil {
			return WorkflowMutationPlan{}, err
		}
		b, err := decodePositionalAnswers(step.Form.Fields, cmd.RawAnswers, exp+1)
		if err != nil {
			return WorkflowMutationPlan{}, err
		}
		ops = append(ops, FormAnswerOperation{StepIndex: exp, AnswersJSON: b, SubmittedByUserID: actor, SubmittedAt: now})
		formAction := domain.ActionWorkflowAssigneeForm
		if step.Form.Actor == domain.FormActorRequester {
			formAction = domain.ActionWorkflowRequesterForm
		}
		stepAudit(formAction)
	case domain.StepResolve, domain.StepClose:
		termOps, err := applyTerminal(&ticket, step.Type, exp, now)
		if err != nil {
			return WorkflowMutationPlan{}, err
		}
		ops = append(ops, termOps...)
	default:
		return WorkflowMutationPlan{}, &domain.ValidationError{Field: "type", Message: fmt.Sprintf("unknown step type %q", step.Type)}
	}

	// One request transaction includes the submitted human completion and all
	// immediately following automatic steps, so no automatic step is stranded
	// without a scheduler (design S4 linear execution). Terminal steps are final
	// and always end the run.
	nextCursor := exp + 1
	if step.Type == domain.StepResolve || step.Type == domain.StepClose {
		nextCursor = len(snap.Workflow)
	} else {
		var err error
		ops, nextCursor, err = advanceAutomatics(snap, &ticket, ops, nextCursor, now)
		if err != nil {
			return WorkflowMutationPlan{}, err
		}
	}
	status := "active"
	if nextCursor >= len(snap.Workflow) {
		status = "completed"
	}
	closing, err := closingComment(cmd, snap, ticket, status, now)
	if err != nil {
		return WorkflowMutationPlan{}, err
	}
	// S10: the notifications for the change this plan produces, computed HERE
	// (the application layer) from the snapshot's policy facts. The requester is
	// stable across a plan, so its facts always apply. The assignee facts apply
	// when the plan leaves the assignee unchanged: a claim moves the ticket to the
	// claimant, who is the actor and therefore never notified. A least_loaded
	// selection is a persistence fact, so the assignee rows it affects are made
	// conditional below instead of being decided on a plan-time guess.
	assigneeFacts := snap.Assignee
	if assigneeFacts != nil && (ticket.UserID == nil || *ticket.UserID != assigneeFacts.UserID) {
		assigneeFacts = nil
	}
	// The ticket's followers hear the planned state change (issue #418). They are
	// judged against the ticket this plan LEAVES BEHIND — its assignee, workflow
	// position and desk — not the stored row the plan is about to invalidate: a
	// routing step can move the ticket to a desk a follower is not in, in the same
	// transaction that would notify them, while a follower who is a member of the
	// resulting desk keeps reading it as a teammate (issue #543). The desk
	// membership that decides it is read here; the unit of work applies the rows
	// it is given.
	followers, err := r.followers.followerRecipientsForResulting(ctx, ticket, snap.Workflow, nextCursor, ops)
	if err != nil {
		return WorkflowMutationPlan{}, err
	}
	notifications := stateChangeNotifications(&ticket, snap.Ticket.State, ticket.State, &actor, now, recipients{requester: snap.Requester, assignee: assigneeFacts, followers: followers})

	// S10 last row: a form step this plan leaves pending is somebody's turn — the
	// requester for a requester form, the assignee for an assignee form. A plan
	// that ROUTES the ticket cannot name the assignee form's recipient at plan
	// time (the selection only exists inside the transaction), so that row travels
	// on the routing operation's template instead and the pre-plan assignee is
	// passed as nil here (see notification_form.go).
	routed := hasLeastLoadedAssignment(ops)
	pendingFormStep, pendingAssigneeForm := assigneeFormStepIndex(snap.Workflow, nextCursor)
	formAssignee := assigneeFacts
	if routed && pendingAssigneeForm {
		formAssignee = nil
	}
	notifications = append(notifications,
		formWaitingNotifications(&ticket, snap.Workflow, nextCursor, &actor, now, snap.Requester, formAssignee)...)

	// A claim completion assigns the ticket to the acting agent, a person this
	// plan knows by name, so the followers' rows are decided HERE exactly as the
	// manual assignment decides them (issue #418). A claim that re-selects the
	// current holder moves nothing and tells nobody. assignable is the follower
	// list every assignment path of this plan uses: the outgoing assignee is left
	// out, because this change takes the ticket away from them.
	assignable := withoutRecipient(followers, snap.Ticket.UserID)
	if claimant := claimedAssignee(ops); claimant != nil && (snap.Ticket.UserID == nil || *snap.Ticket.UserID != *claimant) {
		notifications = append(notifications,
			assignmentChangedNotifications(&ticket, actorName, &actor, now, assignable, notifications)...)
	}

	// A least_loaded step picks its assignee INSIDE the transaction, so this plan
	// cannot know whether the ticket keeps its holder or moves: the snapshot's
	// assignee is a guess about the selection. The rows that describe that person
	// therefore travel as a CONDITIONAL block, resolved against the selection the
	// transaction actually made (S10):
	//   - the routing re-selects the holder → the holder keeps every row it is
	//     owed (the state change) and gets no redundant "assigned" row; a form
	//     left waiting on the assignee is NOT part of the block, because its
	//     recipient is the final selection the template resolves;
	//   - the routing moves the ticket → the outgoing holder gets nothing (it may
	//     no longer be able to open the ticket) and the new holder's rows come
	//     from the operation template.
	var conditional []ConditionalAssigneeNotification
	if assigneeFacts != nil && routed {
		var kept, holder []domain.Notification
		for _, n := range notifications {
			if n.UserID == assigneeFacts.UserID {
				holder = append(holder, n)
				continue
			}
			kept = append(kept, n)
		}
		notifications = kept
		if len(holder) > 0 {
			conditional = append(conditional, ConditionalAssigneeNotification{AssigneeUserID: assigneeFacts.UserID, Rows: holder})
		}
	}

	plan := WorkflowMutationPlan{
		TicketID:           ticket.ID,
		ExpectedVersionID:  pinnedVersionID(snap.Ticket),
		Workflow:           snap.Workflow.Clone(),
		RequesterUserID:    int64Ptr(&snap.Ticket.RequesterUserID),
		AssigneeUserID:     int64Ptr(&snap.Ticket.UserID),
		ActorUserID:        actor,
		ActorName:          actorName,
		ExpectedCursor:     snap.Run.CurrentStepIndex,
		ExpectedRunStatus:  snap.Run.Status,
		TicketBeforeState:  snap.Ticket.State,
		Operations:         ops,
		NextCursor:         nextCursor,
		NextRunStatus:      status,
		NextTicketState:    ticket.State,
		NextAssigneeUserID: int64Ptr(&ticket.UserID),
		Result: WorkflowExecutionResult{Ticket: &ticket, Run: &WorkflowRun{
			TicketID: ticket.ID, CurrentStepIndex: nextCursor, Status: status, StartedAt: snap.Run.StartedAt,
		}},
		Notifications:            notifications,
		ConditionalNotifications: conditional,
		ClosingComment:           closing,
	}
	// A least_loaded step selects its assignee INSIDE the transaction, so the
	// only fact the application cannot supply is the recipient: each such
	// operation carries the "assigned" notification template and the unit of work
	// fills it with the member it selected (S10 automatic routing, S11). The
	// template DOES carry the human actor, because the transaction is the first
	// place the selection is known: a selection that lands back on the acting
	// agent (a single-member desk, or the actor being the least loaded member) is
	// their own action and must be dropped (S10 "never the person who performed
	// the action"). The actor is also the actor of this plan's completion audit,
	// so the row keeps the actors-are-audit-actors invariant.
	//
	// The LAST routing step additionally carries the pending assignee form: the
	// member it selects is the plan's final assignee, so that member — and only
	// that member — is told the run now waits on them (S10, decision L20). An
	// earlier step selects an intermediate member who cannot act on that form.
	lastRouting := -1
	for i, op := range plan.Operations {
		if _, ok := op.(LeastLoadedAssignmentOperation); ok {
			lastRouting = i
		}
	}
	for i, op := range plan.Operations {
		ll, ok := op.(LeastLoadedAssignmentOperation)
		if !ok {
			continue
		}
		template := &AssigneeNotification{TicketID: plan.TicketID, ActorUserID: &actor, CreatedAt: now, Followers: recipientIDs(assignable)}
		if pendingAssigneeForm && i == lastRouting {
			step := pendingFormStep
			template.FormWaitingStepIndex = &step
		}
		ll.NotifyAssignee = template
		plan.Operations[i] = ll
	}
	if status == "completed" {
		ct := now
		plan.Result.Run.CompletedAt = &ct
	}
	return plan, nil
}

// closingComment builds the public closing note of a completion that resolves
// the ticket (issue #541). A blank note answers nil. A note is accepted only when
// THIS plan ends the run on the resolve finish step and leaves the ticket
// resolved; any other completion refuses it, so a note can never be stored as a
// "resolution" that did not happen.
func closingComment(cmd CompleteWorkflowCommand, snap WorkflowExecutionSnapshot, ticket domain.Ticket, status string, now time.Time) (*domain.Comment, error) {
	note := strings.TrimSpace(cmd.ClosingNote)
	if note == "" {
		return nil, nil
	}
	last := len(snap.Workflow) - 1
	resolves := status == "completed" && last >= 0 && snap.Workflow[last].Type == domain.StepResolve &&
		ticket.State == domain.StateResolved && snap.Ticket.State != domain.StateResolved
	if !resolves {
		return nil, &domain.ValidationError{Field: "closing_note", Message: ErrMsgClosingNoteWithoutResolution, Key: "error.closing_note_without_resolution"}
	}
	author := cmd.ActorUserID
	return &domain.Comment{
		TicketID:     cmd.TicketID,
		Author:       cmd.ActorName,
		AuthorUserID: &author,
		AuthorRole:   cmd.ActorRole,
		Body:         note,
		Visibility:   domain.CommentPublic,
		ClosingNote:  true,
		CreatedAt:    now,
	}, nil
}

// claimedAssignee returns the person a claim completion in this plan assigns the
// ticket to, or nil when the plan completes no claim step. A claim always assigns
// the acting agent, so this is also the plan's actor.
func claimedAssignee(ops []WorkflowOperation) *int64 {
	for _, op := range ops {
		if c, ok := op.(ClaimAssignmentOperation); ok {
			assignee := c.AssigneeUserID
			return &assignee
		}
	}
	return nil
}

// hasLeastLoadedAssignment reports whether ops contain a least_loaded routing
// step. Such a step's assignee exists only inside the transaction, so a plan
// carrying one cannot name the post-plan assignee from its snapshot.
func hasLeastLoadedAssignment(ops []WorkflowOperation) bool {
	for _, op := range ops {
		if _, ok := op.(LeastLoadedAssignmentOperation); ok {
			return true
		}
	}
	return false
}

// pinnedVersionID returns the ticket's pinned workflow version id, or 0 when the
// ticket is an unpinned legacy ticket. The adapter treats a 0 expected version on
// a workflow plan as a nil-safe mismatch against an unpinned persisted ticket.
func pinnedVersionID(t *domain.Ticket) int64 {
	if t == nil || t.WorkflowVersionID == nil {
		return 0
	}
	return *t.WorkflowVersionID
}

// int64Ptr copies a *int64 field value into a fresh allocation: nil stays nil,
// non-nil is dereferenced into a NEW +int64 so the plan never aliases the
// snapshot/ticket it was derived from (nil-safe identity semantics).
func int64Ptr(p **int64) *int64 {
	if p == nil || *p == nil {
		return nil
	}
	v := **p
	return &v
}

// requireFormActor enforces strict form actor identity: requester forms accept
// only the requester, assignee forms only the current assignee, no role bypass.
func requireFormActor(t domain.Ticket, a domain.FormActor, actor int64) error {
	switch a {
	case domain.FormActorRequester:
		if t.RequesterUserID == nil || *t.RequesterUserID != actor {
			return domain.NewForbiddenError("form requires the ticket requester")
		}
	case domain.FormActorAssignee:
		if t.UserID == nil || *t.UserID != actor {
			return domain.NewForbiddenError("form requires the current assignee")
		}
	default:
		return &domain.ValidationError{Field: "actor", Message: "unknown form actor"}
	}
	return nil
}

// newClaimOperation builds the reasonless pinned-workflow claim operation for
// the authenticated claimant. It preserves exact step/desk/actor facts for the
// UoW recheck and one contextual assignment audit; generic manual reassignment
// remains the only path that accepts or requires a reason.
func newClaimOperation(t domain.Ticket, stepIndex int, deskID int64, actor int64, actorName string, now time.Time) (*ClaimAssignmentOperation, error) {
	from := ""
	if t.UserID != nil {
		from = strconv.FormatInt(*t.UserID, 10)
	}
	to := strconv.FormatInt(actor, 10)
	field := "user"
	idx := stepIndex
	audit := domain.AuditEvent{
		TicketID: t.ID, Actor: actorName, ActorUserID: &actor, Action: domain.ActionWorkflowAssignment, Field: &field,
		FromValue: &from, ToValue: &to, DeskID: &deskID, StepIndex: &idx, CreatedAt: now,
	}
	return &ClaimAssignmentOperation{StepIndex: stepIndex, DeskID: deskID, AssigneeUserID: actor, AssignmentAudit: audit}, nil
}

// inProgressTransitionOp returns the new→in_progress workflow transition
// operation when the ticket copy is still new (person routing assigns a person
// to a new ticket, so the same atomic unit transitions it; ticket-workflow
// execution spec). An in_progress or later ticket receives no redundant
// transition. The audit keeps the exact Ticket.Transition facts and stamps
// actor "workflow" with a NULL user id (audit-log spec).
func inProgressTransitionOp(ticket *domain.Ticket, stepIndex int, now time.Time) (*TransitionOperation, error) {
	if ticket.State != domain.StateNew {
		return nil, nil
	}
	ev, err := ticket.Transition(domain.StateInProgress, "", now)
	if err != nil {
		return nil, err
	}
	ev.Actor = "workflow"
	return &TransitionOperation{StepIndex: stepIndex, Audit: *ev}, nil
}

// applyTerminal plans the automatic lifecycle transition(s) for a terminal step
// on the in-memory ticket copy (design S4 terminal matrices):
//
//	resolve_ticket: new/in_progress → resolved (one workflow audit);
//	                resolved/closed → completed no-op with no transition audit.
//	close_ticket:   new/in_progress → resolved then closed (two ordered audits);
//	                resolved → closed (one audit); closed → completed no-op.
//	cancelled:      always rejected with no writes.
//
// Every planned transition keeps the exact Ticket.Transition facts/time/order
// and stamps actor "workflow" with a NULL user id.
func applyTerminal(ticket *domain.Ticket, stepType domain.StepType, stepIndex int, now time.Time) ([]WorkflowOperation, error) {
	if ticket.State == domain.StateCancelled {
		return nil, &domain.ValidationError{Field: "state", Message: "terminal step cannot complete on a cancelled ticket", Key: "error.workflow_terminal_cancelled"}
	}
	transition := func(to domain.State) (WorkflowOperation, error) {
		ev, err := ticket.Transition(to, "", now)
		if err != nil {
			return nil, err
		}
		ev.Actor = "workflow"
		return TransitionOperation{StepIndex: stepIndex, Audit: *ev}, nil
	}
	var ops []WorkflowOperation
	switch stepType {
	case domain.StepResolve:
		if ticket.State == domain.StateResolved || ticket.State == domain.StateClosed {
			return nil, nil // already in a terminal lifecycle state: completed no-op
		}
		op, err := transition(domain.StateResolved)
		if err != nil {
			return nil, err
		}
		ops = append(ops, op)
	case domain.StepClose:
		switch ticket.State {
		case domain.StateClosed:
			return nil, nil // completed no-op
		case domain.StateResolved:
			op, err := transition(domain.StateClosed)
			if err != nil {
				return nil, err
			}
			ops = append(ops, op)
		default: // new or in_progress: resolve first, then close
			r, err := transition(domain.StateResolved)
			if err != nil {
				return nil, err
			}
			ops = append(ops, r)
			c, err := transition(domain.StateClosed)
			if err != nil {
				return nil, err
			}
			ops = append(ops, c)
		}
	default:
		return nil, &domain.ValidationError{Field: "type", Message: fmt.Sprintf("unknown terminal step type %q", stepType)}
	}
	return ops, nil
}

// advanceAutomatics walks the steps immediately following the submitted human
// completion and plans every automatic step (least_loaded and the runtime finish
// step) until a step needs human input (claim or form) or the definition ends. It returns the extended operations and the planned cursor.
// The loop is finite and closed: definitions are linear and immutable, the walk
// only moves forward, and every step type takes exactly one branch — no
// registry, callback, function payload, or generic transaction API.
func advanceAutomatics(snap WorkflowExecutionSnapshot, ticket *domain.Ticket, ops []WorkflowOperation, from int, now time.Time) ([]WorkflowOperation, int, error) {
	next := from
	for next < len(snap.Workflow) {
		step := snap.Workflow[next]
		switch step.Type {
		case domain.StepAssignToDesk:
			if step.AssignToDesk == nil {
				return ops, next, &domain.ValidationError{Field: "type", Message: "assign_to_desk requires config"}
			}
			if step.AssignToDesk.Strategy != domain.StrategyLeastLoaded {
				return ops, next, nil // claim is a human decision: stop pending input
			}
			ops = append(ops, LeastLoadedAssignmentOperation{StepIndex: next, DeskID: step.AssignToDesk.DeskID})
			op, err := inProgressTransitionOp(ticket, next, now)
			if err != nil {
				return ops, next, err
			}
			if op != nil {
				ops = append(ops, *op)
			}
			next++
		case domain.StepResolve, domain.StepClose:
			termOps, err := applyTerminal(ticket, step.Type, next, now)
			if err != nil {
				return ops, next, err
			}
			ops = append(ops, termOps...)
			return ops, len(snap.Workflow), nil // terminal is final: the run completes
		default:
			return ops, next, nil // form stops pending human input
		}
	}
	return ops, next, nil
}

// decodePositionalAnswers decodes one person step's raw answers into the typed
// JSON array the run stores. step is the ONE-BASED position of the step the
// operator is completing: a rejected answer names that step and the field's
// label, the two things the operator can see, never the field's index inside the
// step or its internal key. The Field of the error stays f.Key so the surface
// can still anchor the message to the control it belongs to.
func decodePositionalAnswers(fields []domain.FormField, raw RawPositionalValues, step int) ([]byte, error) {
	seen := map[int]bool{}
	for _, rv := range raw {
		if rv.Position < 0 || rv.Position >= len(fields) {
			return nil, &domain.ValidationError{Field: "answers", Message: fmt.Sprintf("unknown position %d", rv.Position), Key: "error.answers.unknown_position", Args: []any{rv.Position}}
		}
		if seen[rv.Position] {
			return nil, &domain.ValidationError{Field: "answers", Message: fmt.Sprintf("duplicate position %d", rv.Position), Key: "error.answers.duplicate_position", Args: []any{rv.Position}}
		}
		seen[rv.Position] = true
		if len(rv.Values) > 1 {
			return nil, &domain.ValidationError{Field: "answers", Message: fmt.Sprintf("ambiguous values for position %d", rv.Position), Key: "error.answers.ambiguous_position", Args: []any{rv.Position}}
		}
	}
	m := map[int]string{}
	has := map[int]bool{}
	for _, rv := range raw {
		if len(rv.Values) == 1 {
			m[rv.Position] = rv.Values[0]
			has[rv.Position] = true
		}
	}
	out := make([]any, len(fields))
	for i, f := range fields {
		v := m[i]
		present := has[i]
		switch f.Kind {
		case domain.FieldCheckbox:
			b := false
			if present && strings.TrimSpace(v) != "" {
				s := strings.TrimSpace(v)
				if s == "on" || s == "true" {
					b = true
				} else {
					return nil, &domain.ValidationError{Field: f.Key, Message: fmt.Sprintf("Step %d: %s has an invalid checkbox value", step, f.Label), Key: "error.answers.invalid_checkbox", Args: []any{step, f.Label}}
				}
			}
			// Required on a checkbox means "must be ticked" (#317): the box has
			// exactly one answer, so an unticked, absent or empty box is not it.
			// This mirrors the unit-of-work recheck, which is now the second layer
			// rather than the only one.
			if f.Required && !b {
				return nil, &domain.ValidationError{Field: f.Key, Message: fmt.Sprintf("Step %d: %s must be ticked", step, f.Label), Key: "error.answers.must_be_ticked", Args: []any{step, f.Label}}
			}
			out[i] = b
		case domain.FieldShortText, domain.FieldLongText:
			s := ""
			if present {
				s = strings.TrimSpace(v)
			}
			if f.Required && s == "" {
				return nil, &domain.ValidationError{Field: f.Key, Message: fmt.Sprintf("Step %d: %s is required", step, f.Label), Key: "error.answers.required", Args: []any{step, f.Label}}
			}
			out[i] = s
		case domain.FieldSingleSelect:
			s := ""
			if present {
				s = v
			}
			if s == "" {
				if f.Required {
					return nil, &domain.ValidationError{Field: f.Key, Message: fmt.Sprintf("Step %d: %s is required", step, f.Label), Key: "error.answers.required", Args: []any{step, f.Label}}
				}
				out[i] = ""
				continue
			}
			ok := false
			for _, o := range f.Options {
				if s == o {
					ok = true
					break
				}
			}
			if !ok {
				return nil, &domain.ValidationError{Field: f.Key, Message: fmt.Sprintf("Step %d: %s has an invalid option %q", step, f.Label, s), Key: "error.answers.invalid_option", Args: []any{step, f.Label, s}}
			}
			out[i] = s
		default:
			return nil, &domain.ValidationError{Field: f.Key, Message: "unknown field kind"}
		}
	}
	return json.Marshal(out)
}
