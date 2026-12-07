package sqlite

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

type terminalClock struct{ now time.Time }

func (c terminalClock) Now() time.Time { return c.now }

// terminalSnapshot builds the execution snapshot of a run WAITING on a version's
// finish step: the authored definition is one requester form step (index 0) that
// the ticket already completed, so the run's cursor is 1 and the finish step S5
// appends sits at that same index. Production never leaves a run waiting there —
// the finish runs inside the request that completes the last authored step — and
// that is exactly why the adapter must recheck it on its own.
func terminalSnapshot(t *testing.T, s *Store, cat int64, onFinish domain.OnFinish, state domain.State, requester int64) (domain.Ticket, int64, application.WorkflowExecutionSnapshot) {
	t.Helper()
	now := testClock
	authored := waitingFormDef()
	versionID := seedPublishedFinishing(t, s, cat, authored, onFinish)
	var resAt, clAt *time.Time
	switch state {
	case domain.StateResolved:
		resAt = &now
	case domain.StateClosed:
		resAt = &now // a closed ticket was resolved first in the domain matrix
		clAt = &now
	}
	ticket := seedPinnedTicket(t, s, domain.Ticket{
		Number: 41, Title: "terminal", RequesterName: "Requester", RequesterEmail: "requester@example.test",
		RequesterUserID: &requester, CategoryID: cat, Priority: domain.PriorityMedium, State: state,
		CreatedAt: now, UpdatedAt: now, ResolvedAt: resAt, ClosedAt: clAt, WorkflowVersionID: &versionID,
	})
	seedRun(t, s, ticket.ID, 1, "active", now)
	return ticket, versionID, application.WorkflowExecutionSnapshot{
		Ticket: &ticket, Run: &application.WorkflowRun{TicketID: ticket.ID, CurrentStepIndex: 1, Status: "active", StartedAt: now},
		Workflow: authored, OnFinish: onFinish,
	}
}

// finishPosition is the one-based position of the finish step in the walked
// definition: the authored form step is 1 and the finish step follows it.
const finishPosition = 2

func TestWorkflowUoW_FinishPersistedMatrix(t *testing.T) {
	cases := []struct {
		name       string
		onFinish   domain.OnFinish
		state      domain.State
		wantState  domain.State
		wantAudits []string
		wantErr    bool
	}{
		{"resolve new", domain.OnFinishResolve, domain.StateNew, domain.StateResolved, []string{"transition|new|resolved"}, false},
		{"resolve in progress", domain.OnFinishResolve, domain.StateInProgress, domain.StateResolved, []string{"transition|in_progress|resolved"}, false},
		{"resolve resolved no-op", domain.OnFinishResolve, domain.StateResolved, domain.StateResolved, nil, false},
		{"resolve closed no-op", domain.OnFinishResolve, domain.StateClosed, domain.StateClosed, nil, false},
		{"resolve cancelled rejects", domain.OnFinishResolve, domain.StateCancelled, domain.StateCancelled, nil, true},
		{"close new", domain.OnFinishClose, domain.StateNew, domain.StateClosed, []string{"transition|new|resolved", "transition|resolved|closed"}, false},
		{"close in progress", domain.OnFinishClose, domain.StateInProgress, domain.StateClosed, []string{"transition|in_progress|resolved", "transition|resolved|closed"}, false},
		{"close resolved", domain.OnFinishClose, domain.StateResolved, domain.StateClosed, []string{"transition|resolved|closed"}, false},
		{"close closed no-op", domain.OnFinishClose, domain.StateClosed, domain.StateClosed, nil, false},
		{"close cancelled rejects", domain.OnFinishClose, domain.StateCancelled, domain.StateCancelled, nil, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestDB(t)
			cat := seedCategory(t, s, "terminal")
			req := seedUser(t, s, "Requester", "requester@example.test", true)
			ticket, versionID, snapshot := terminalSnapshot(t, s, cat, tc.onFinish, tc.state, req)

			runner := application.NewWorkflowRunner(terminalClock{now: testClock})
			plan, err := runner.PlanComplete(context.Background(), snapshot, application.CompleteWorkflowCommand{TicketID: ticket.ID, ActorUserID: req, ExpectedPosition: finishPosition})
			if tc.wantErr {
				if err == nil {
					t.Fatal("cancelled terminal plan must reject")
				}
				return
			}
			if err != nil {
				t.Fatalf("plan finish: %v", err)
			}
			result, err := newWorkflowUnitOfWork(s.db).ApplyWorkflowPlan(context.Background(), plan)
			if err != nil {
				t.Fatalf("apply finish: %v", err)
			}
			if result.Ticket == nil || result.Ticket.State != tc.wantState || result.Ticket.WorkflowVersionID == nil || *result.Ticket.WorkflowVersionID != versionID {
				t.Fatalf("refreshed ticket = %+v, want state=%s pinned=%d", result.Ticket, tc.wantState, versionID)
			}
			if !result.Ticket.CreatedAt.Equal(testClock) || !result.Ticket.UpdatedAt.Equal(testClock) {
				t.Fatalf("refreshed ticket timestamps = created %s updated %s, want %s", result.Ticket.CreatedAt, result.Ticket.UpdatedAt, testClock)
			}
			if result.Run == nil || result.Run.CurrentStepIndex != finishPosition || result.Run.Status != "completed" || result.Run.CompletedAt == nil || !result.Run.CompletedAt.Equal(testClock) {
				t.Fatalf("refreshed run = %+v", result.Run)
			}
			if got := auditActionOrder(t, s, ticket.ID); strings.Join(got, ";") != strings.Join(tc.wantAudits, ";") {
				t.Fatalf("audits = %v, want %v", got, tc.wantAudits)
			}
			var actor string
			var actorID *int64
			var note *string
			var closureVia *string
			if len(tc.wantAudits) > 0 {
				if err := s.db.QueryRow(`SELECT actor, actor_user_id, note, closure_via FROM audit_events WHERE ticket_id=? ORDER BY id LIMIT 1`, ticket.ID).Scan(&actor, &actorID, &note, &closureVia); err != nil {
					t.Fatalf("read terminal audit: %v", err)
				}
				if actor != "workflow" || actorID != nil || note != nil {
					t.Fatalf("terminal audit = actor %q actorID %v note %v", actor, actorID, note)
				}
				// Workflow-terminal closures are attributed by the workflow actor
				// convention ONLY — closure_via stays NULL (issue #55, audit-log
				// delta: transition audit events keep the existing workflow actor
				// convention).
				if closureVia != nil {
					t.Fatalf("terminal audit closure_via = %q, want NULL (workflow actor convention)", *closureVia)
				}
			}
		})
	}
}

// TestWorkflowUoW_LeaveOpenCompletesRunUntouched pins the neutral setting: when
// the LAST authored step completes, leave_open completes the run and changes
// nothing else — no transition, no resolution, no closure.
func TestWorkflowUoW_LeaveOpenCompletesRunUntouched(t *testing.T) {
	s := newTestDB(t)
	cat := seedCategory(t, s, "terminal-open")
	req := seedUser(t, s, "Requester", "requester@example.test", true)
	authored := waitingFormDef()
	versionID := seedPublishedFinishing(t, s, cat, authored, domain.OnFinishLeaveOpen)
	ticket := seedPinnedTicket(t, s, domain.Ticket{Number: 43, Title: "open", RequesterName: "Requester", RequesterEmail: "requester@example.test", RequesterUserID: &req, CategoryID: cat, Priority: domain.PriorityMedium, State: domain.StateInProgress, CreatedAt: testClock, UpdatedAt: testClock, WorkflowVersionID: &versionID})
	seedRun(t, s, ticket.ID, 0, "active", testClock)

	runner := application.NewWorkflowRunner(terminalClock{now: testClock})
	plan, err := runner.PlanComplete(context.Background(), application.WorkflowExecutionSnapshot{Ticket: &ticket, Run: &application.WorkflowRun{TicketID: ticket.ID, Status: "active", StartedAt: testClock}, Workflow: authored, OnFinish: domain.OnFinishLeaveOpen}, application.CompleteWorkflowCommand{TicketID: ticket.ID, ActorUserID: req, ActorName: "Requester", ExpectedPosition: 1})
	if err != nil {
		t.Fatalf("plan leave-open: %v", err)
	}
	if _, err := newWorkflowUnitOfWork(s.db).ApplyWorkflowPlan(context.Background(), plan); err != nil {
		t.Fatalf("apply leave-open: %v", err)
	}
	// The completion itself is the only audit: no lifecycle transition ran.
	if got := auditActionOrder(t, s, ticket.ID); len(got) != 1 || got[0] != "workflow_requester_form||" {
		t.Fatalf("audits = %v, want only the requester-form completion", got)
	}
	cur, status, comp := runRow(t, s, ticket.ID)
	if cur != 1 || status != "completed" || comp == nil {
		t.Fatalf("run = cur %d status %s completed %v, want 1/completed/set", cur, status, comp)
	}
	state, _, _ := ticketRow(t, s, ticket.ID)
	if state != string(domain.StateInProgress) {
		t.Fatalf("leave-open changed the ticket state to %s", state)
	}
	var resolved, closed *string
	if err := s.db.QueryRow(`SELECT resolved_at, closed_at FROM tickets WHERE id=?`, ticket.ID).Scan(&resolved, &closed); err != nil {
		t.Fatalf("read terminal instants: %v", err)
	}
	if resolved != nil || closed != nil {
		t.Fatalf("leave-open stamped resolved=%v closed=%v, want both NULL", resolved, closed)
	}
}

// TestWorkflowUoW_CompletedRunNotReclosedByLegacyTerminalUpdate proves the
// issue #256 closure guard does not fight the workflow completion path: once
// ApplyWorkflowPlan has closed the run at the workflow's timestamp, a later
// legacy terminal ticket write must leave completed_at unchanged (the
// WHERE status='active' guard makes the closure idempotent).
func TestWorkflowUoW_CompletedRunNotReclosedByLegacyTerminalUpdate(t *testing.T) {
	s := newTestDB(t)
	cat := seedCategory(t, s, "terminal-no-reclose")
	req := seedUser(t, s, "Requester", "requester@example.test", true)
	ticket, _, snapshot := terminalSnapshot(t, s, cat, domain.OnFinishResolve, domain.StateNew, req)

	runner := application.NewWorkflowRunner(terminalClock{now: testClock})
	plan, err := runner.PlanComplete(context.Background(), snapshot, application.CompleteWorkflowCommand{TicketID: ticket.ID, ActorUserID: req, ExpectedPosition: finishPosition})
	if err != nil {
		t.Fatalf("plan resolve: %v", err)
	}
	result, err := newWorkflowUnitOfWork(s.db).ApplyWorkflowPlan(context.Background(), plan)
	if err != nil {
		t.Fatalf("apply resolve: %v", err)
	}
	if result.Run == nil || result.Run.Status != "completed" || result.Run.CompletedAt == nil || !result.Run.CompletedAt.Equal(testClock) {
		t.Fatalf("workflow resolve must close the run at %s, got %+v", testClock, result.Run)
	}

	// A later legacy terminal write (resolved -> closed) must not re-date the
	// already-completed run.
	legacy := *result.Ticket
	legacy.State = domain.StateClosed
	legacy.UpdatedAt = testClock.Add(time.Hour)
	closedAt := legacy.UpdatedAt
	legacy.ClosedAt = &closedAt
	if err := s.TicketUnitOfWork().Update(context.Background(), application.TicketMutation{Ticket: &legacy, Events: []domain.AuditEvent{{
		TicketID: legacy.ID, Actor: "workflow", Action: domain.ActionTransition,
		Field: ptr("state"), FromValue: ptr("resolved"), ToValue: ptr("closed"), CreatedAt: legacy.UpdatedAt}}}); err != nil {
		t.Fatalf("legacy terminal update: %v", err)
	}
	_, status, comp := runRow(t, s, ticket.ID)
	if status != "completed" || comp == nil || *comp != formatTime(testClock) {
		t.Fatalf("run completed_at = %v (status %s), want unchanged %s", comp, status, formatTime(testClock))
	}
}

// TestWorkflowUoW_RejectsClosureViaStampedTransitionAudit pins the additive
// attribution guard (issue #55, design D1.3): a plan whose workflow transition
// audit carries a non-nil ClosureVia is rejected with a typed
// ErrWorkflowPositionConflict before ANY write — closure_via stamping belongs
// exclusively to the manual confirmation/agent paths, never to workflow plans.
func TestWorkflowUoW_RejectsClosureViaStampedTransitionAudit(t *testing.T) {
	s := newTestDB(t)
	cat := seedCategory(t, s, "via-stamped")
	req := seedUser(t, s, "Requester", "requester@example.test", true)
	ticket, _, snapshot := terminalSnapshot(t, s, cat, domain.OnFinishClose, domain.StateResolved, req)

	runner := application.NewWorkflowRunner(terminalClock{now: testClock})
	plan, err := runner.PlanComplete(context.Background(), snapshot, application.CompleteWorkflowCommand{TicketID: ticket.ID, ActorUserID: req, ExpectedPosition: finishPosition})
	if err != nil {
		t.Fatalf("plan close: %v", err)
	}

	// Stamp closure_via onto the workflow's closure transition audit — exactly
	// the accident the validator must refuse.
	stamped := false
	for i, op := range plan.Operations {
		tr, ok := op.(application.TransitionOperation)
		if !ok || tr.Audit.ToValue == nil || *tr.Audit.ToValue != string(domain.StateClosed) {
			continue
		}
		via := domain.ClosureViaRequesterConfirmation
		tr.Audit.ClosureVia = &via
		plan.Operations[i] = tr
		stamped = true
	}
	if !stamped {
		t.Fatal("close plan must contain a closure transition operation to stamp")
	}

	_, err = newWorkflowUnitOfWork(s.db).ApplyWorkflowPlan(context.Background(), plan)
	var conflict *domain.WorkflowPositionConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("apply with closure_via-stamped workflow audit = %v, want typed workflow position conflict", err)
	}
	assertApplyNoWritesAt(t, s, ticket, 1, "active")
}

func TestWorkflowUoW_FormThenTerminalRollsBackAndRetriesOnce(t *testing.T) {
	s := newTestDB(t)
	cat := seedCategory(t, s, "responses")
	req := seedUser(t, s, "Requester", "requester@example.test", true)
	authored := domain.WorkflowDefinition{
		{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorRequester, Fields: []domain.FormField{{Key: "secret", Label: "Secret", Kind: domain.FieldShortText, Required: true}}}},
	}
	versionID := seedPublishedFinishing(t, s, cat, authored, domain.OnFinishClose)
	ticket := seedPinnedTicket(t, s, domain.Ticket{Number: 42, Title: "responses", RequesterName: "Requester", RequesterEmail: "requester@example.test", RequesterUserID: &req, CategoryID: cat, Priority: domain.PriorityMedium, State: domain.StateNew, CreatedAt: testClock, UpdatedAt: testClock, WorkflowVersionID: &versionID})
	seedRun(t, s, ticket.ID, 0, "active", testClock)

	runner := application.NewWorkflowRunner(terminalClock{now: testClock})
	plan, err := runner.PlanComplete(context.Background(), application.WorkflowExecutionSnapshot{Ticket: &ticket, Run: &application.WorkflowRun{TicketID: ticket.ID, Status: "active", StartedAt: testClock}, Workflow: authored, OnFinish: domain.OnFinishClose}, application.CompleteWorkflowCommand{TicketID: ticket.ID, ActorUserID: req, ActorName: "Requester", ExpectedPosition: 1, RawAnswers: application.RawPositionalValues{{Position: 0, Values: []string{"private answer"}}}})
	if err != nil {
		t.Fatalf("plan form then close: %v", err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER reject_terminal_audit BEFORE INSERT ON audit_events WHEN NEW.action = 'transition' BEGIN SELECT RAISE(ABORT, 'injected terminal audit failure'); END`); err != nil {
		t.Fatalf("install failure trigger: %v", err)
	}
	if _, err := newWorkflowUnitOfWork(s.db).ApplyWorkflowPlan(context.Background(), plan); err == nil {
		t.Fatal("injected terminal audit failure must roll back")
	}
	assertApplyNoWrites(t, s, ticket)
	if _, err := s.db.Exec(`DROP TRIGGER reject_terminal_audit`); err != nil {
		t.Fatalf("remove failure trigger: %v", err)
	}
	if _, err := newWorkflowUnitOfWork(s.db).ApplyWorkflowPlan(context.Background(), plan); err != nil {
		t.Fatalf("retry after rollback: %v", err)
	}
	if _, err := newWorkflowUnitOfWork(s.db).ApplyWorkflowPlan(context.Background(), plan); !errors.Is(err, domain.ErrWorkflowPositionConflict) {
		t.Fatalf("completed plan retry = %v, want typed conflict", err)
	}
	var answer string
	if err := s.db.QueryRow(`SELECT answers_json FROM ticket_form_answers WHERE ticket_id=?`, ticket.ID).Scan(&answer); err != nil || answer != `["private answer"]` {
		t.Fatalf("typed answer = %q err=%v", answer, err)
	}
	var summaries int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE ticket_id=? AND (COALESCE(note, '') LIKE '%private answer%' OR COALESCE(from_value, '') LIKE '%private answer%' OR COALESCE(to_value, '') LIKE '%private answer%')`, ticket.ID).Scan(&summaries); err != nil || summaries != 0 {
		t.Fatalf("answer leaked into audit summaries: count=%d err=%v", summaries, err)
	}
	// The finish step closed the ticket: the form answer and the two lifecycle
	// transitions committed in ONE unit.
	if state, _, _ := ticketRow(t, s, ticket.ID); state != "closed" {
		t.Fatalf("ticket state = %s, want closed after the finish step", state)
	}
}

// TestWorkflowUoW_DetachedTicketPlanFailsWithVersionConflict pins the D4
// detachment guard (issue #55): once the ticket's workflow_version_id is NULL
// (requester rejection detached it), ANY in-flight ApplyWorkflowPlan expecting
// the old pin must fail with a typed ErrWorkflowPositionConflict "workflow
// version mismatch" BEFORE any write. This proves the 1.2 evidence: the UoW pin
// recheck (persisted-pin reload in ApplyWorkflowPlan + validateMutationPlan's
// nil-pin rejection) already enforces detachment, so no workflow_runner.go
// change is needed.
func TestWorkflowUoW_DetachedTicketPlanFailsWithVersionConflict(t *testing.T) {
	s := newTestDB(t)
	cat := seedCategory(t, s, "detached")
	req := seedUser(t, s, "Requester", "requester@example.test", true)
	ticket, _, snapshot := terminalSnapshot(t, s, cat, domain.OnFinishResolve, domain.StateNew, req)

	runner := application.NewWorkflowRunner(terminalClock{now: testClock})
	plan, err := runner.PlanComplete(context.Background(), snapshot, application.CompleteWorkflowCommand{TicketID: ticket.ID, ActorUserID: req, ExpectedPosition: finishPosition})
	if err != nil {
		t.Fatalf("plan resolve: %v", err)
	}

	// Detach the pin via direct SQL — exactly what RejectResolution's full-row
	// update persists (design D4).
	if _, err := s.db.Exec(`UPDATE tickets SET workflow_version_id=NULL WHERE id=?`, ticket.ID); err != nil {
		t.Fatalf("detach pin: %v", err)
	}

	_, err = newWorkflowUnitOfWork(s.db).ApplyWorkflowPlan(context.Background(), plan)
	var conflict *domain.WorkflowPositionConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("apply on detached ticket = %v, want typed workflow position conflict", err)
	}
	if conflict.Error() != "workflow version mismatch" {
		t.Fatalf("conflict = %q, want \"workflow version mismatch\" (pin recheck, not definition reload)", conflict.Error())
	}
	assertApplyNoWritesAt(t, s, ticket, 1, "active")
}

func TestWorkflowRunner_PersonFormRejectsClosedTickets(t *testing.T) {
	for _, state := range []domain.State{domain.StateResolved, domain.StateClosed} {
		t.Run(string(state), func(t *testing.T) {
			now := testClock
			assignee := int64(7)
			snapshot := application.WorkflowExecutionSnapshot{
				Ticket:   &domain.Ticket{ID: 1, State: state, UserID: &assignee, CreatedAt: now, UpdatedAt: now},
				Run:      &application.WorkflowRun{TicketID: 1, Status: "active", StartedAt: now},
				Workflow: domain.WorkflowDefinition{personStep("do it")},
			}
			plan, err := application.NewWorkflowRunner(terminalClock{now: now}).PlanComplete(context.Background(), snapshot, application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: assignee, ExpectedPosition: 1})
			var validation *domain.ValidationError
			if !errors.As(err, &validation) {
				t.Fatalf("person completion on %s = %v, want existing validation rejection", state, err)
			}
			if len(plan.Operations) != 0 {
				t.Fatalf("person completion on %s produced %d operations, want no-write plan", state, len(plan.Operations))
			}
		})
	}
}

// TestWorkflowUoW_ClosingCommentCommitsWithTheResolution pins issue #541 at the
// adapter: the closing note of a resolving completion is stored as ONE public
// comment marked as the closing note, in the same transaction as the
// resolution. A plan whose closing comment does not match the plan's own actor,
// or that does not resolve the ticket, is refused with nothing written.
func TestWorkflowUoW_ClosingCommentCommitsWithTheResolution(t *testing.T) {
	plan := func(t *testing.T, onFinish domain.OnFinish) (*Store, domain.Ticket, int64, application.WorkflowMutationPlan) {
		t.Helper()
		s := newTestDB(t)
		cat := seedCategory(t, s, "terminal")
		req := seedUser(t, s, "Requester", "requester@example.test", true)
		ticket, _, snapshot := terminalSnapshot(t, s, cat, onFinish, domain.StateInProgress, req)
		note := ""
		if onFinish == domain.OnFinishResolve {
			note = "Restarted the ERP service."
		}
		pl, err := application.NewWorkflowRunner(terminalClock{now: testClock}).PlanComplete(context.Background(), snapshot,
			application.CompleteWorkflowCommand{TicketID: ticket.ID, ActorUserID: req, ActorName: "Requester", ActorRole: domain.RoleUser, ExpectedPosition: finishPosition, ClosingNote: note})
		if err != nil {
			t.Fatalf("plan: %v", err)
		}
		return s, ticket, req, pl
	}
	t.Run("stored with the resolution", func(t *testing.T) {
		s, ticket, req, pl := plan(t, domain.OnFinishResolve)
		if _, err := newWorkflowUnitOfWork(s.db).ApplyWorkflowPlan(context.Background(), pl); err != nil {
			t.Fatalf("apply: %v", err)
		}
		comments, err := s.CommentStore().ListByTicket(context.Background(), ticket.ID, false)
		if err != nil || len(comments) != 1 {
			t.Fatalf("comments = %+v, %v", comments, err)
		}
		c := comments[0]
		if !c.ClosingNote || c.Body != "Restarted the ERP service." || c.Visibility != domain.CommentPublic || c.AuthorUserID == nil || *c.AuthorUserID != req || !c.CreatedAt.Equal(testClock) {
			t.Fatalf("closing comment = %+v", c)
		}
	})
	for _, tc := range []struct {
		name   string
		mutate func(*application.WorkflowMutationPlan)
		finish domain.OnFinish
	}{
		{"another author", func(p *application.WorkflowMutationPlan) {
			other := p.ActorUserID + 100
			p.ClosingComment.AuthorUserID = &other
		}, domain.OnFinishResolve},
		{"not marked as the closing note", func(p *application.WorkflowMutationPlan) { p.ClosingComment.ClosingNote = false }, domain.OnFinishResolve},
		{"internal", func(p *application.WorkflowMutationPlan) { p.ClosingComment.Visibility = domain.CommentInternal }, domain.OnFinishResolve},
		{"blank body", func(p *application.WorkflowMutationPlan) { p.ClosingComment.Body = "  " }, domain.OnFinishResolve},
		{"a plan that closes", func(p *application.WorkflowMutationPlan) {
			author := p.ActorUserID
			p.ClosingComment = &domain.Comment{TicketID: p.TicketID, Author: p.ActorName, AuthorUserID: &author, Body: "x", Visibility: domain.CommentPublic, ClosingNote: true, CreatedAt: testClock}
		}, domain.OnFinishClose},
	} {
		t.Run("refused: "+tc.name, func(t *testing.T) {
			s, ticket, _, pl := plan(t, tc.finish)
			tc.mutate(&pl)
			_, err := newWorkflowUnitOfWork(s.db).ApplyWorkflowPlan(context.Background(), pl)
			if !errors.Is(err, domain.ErrWorkflowPositionConflict) {
				t.Fatalf("err = %v, want a workflow conflict", err)
			}
			if n := countRows(t, s, `SELECT COUNT(*) FROM comments WHERE ticket_id=?`, ticket.ID); n != 0 {
				t.Fatalf("comments written = %d, want 0", n)
			}
			if n := countRows(t, s, `SELECT COUNT(*) FROM audit_events WHERE ticket_id=?`, ticket.ID); n != 0 {
				t.Fatalf("audits written = %d, want 0", n)
			}
		})
	}
}
