package sqlite

import (
	"context"
	"testing"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// PR10 task 10.1 — step-indexed semantic audit persistence. These REAL SQLite
// tests prove:
//   - a least_loaded assignment audit built by the ADAPTER inside the immediate
//     transaction persists its sealed zero-based step index;
//   - plan-carried semantic form audits persist their carried index through
//     appendAuditEventsTx;
//   - transition audits and the created audit stay NULL;
//   - every value round-trips nil-safe through AuditStore.ListByTicket.

func TestWorkflowUoW_LeastLoadedAssignment_StepIndexPersisted(t *testing.T) {
	s := newTestDB(t)
	cat := seedCategory(t, s, "SI-Cat")
	req := seedUserRole(t, s, "Req", "r@x", true, domain.RoleUser)
	agent := seedUserRole(t, s, "Ag", "a@x", true, domain.RoleAgent)
	deskID := seedDeskWithMember(t, s, agent)
	def := leastLoadedDef(deskID)
	vid := seedPublished(t, s, cat, def)
	now := testClock
	in := buildCreateInput(cat, vid, req, def, leastLoadedCreateOps(deskID, now), 1, "completed", domain.StateInProgress, &now)

	tk, err := newWorkflowUnitOfWork(s.db).CreateTicketWithRun(context.Background(), in)
	if err != nil {
		t.Fatalf("least_loaded create: %v", err)
	}
	events, err := s.AuditStore().ListByTicket(context.Background(), tk.ID)
	if err != nil {
		t.Fatalf("list audits: %v", err)
	}
	var assignment, transition, created *domain.AuditEvent
	for i := range events {
		switch events[i].Action {
		case domain.ActionWorkflowAssignment:
			assignment = &events[i]
		case domain.ActionTransition:
			transition = &events[i]
		case domain.ActionCreated:
			created = &events[i]
		}
	}
	if assignment == nil || assignment.StepIndex == nil || *assignment.StepIndex != 0 {
		t.Fatalf("least_loaded assignment StepIndex = %v, want sealed 0", assignment)
	}
	if transition == nil || transition.StepIndex != nil {
		t.Fatalf("transition StepIndex = %v, want nil", transition)
	}
	if created == nil || created.StepIndex != nil {
		t.Fatalf("created StepIndex = %v, want nil (non-flow audits carry no index)", created)
	}
}

// TestWorkflowUoW_FormSteps_StepIndexRoundTrip proves both form actors persist
// their sealed index, and that an INSTRUCTIONS-ONLY person step (no fields)
// completes with an empty answer array: one answer row, one completion audit.
func TestWorkflowUoW_FormSteps_StepIndexRoundTrip(t *testing.T) {
	s := newTestDB(t)
	cat := seedCategory(t, s, "SI-Form")
	requester := seedUserRole(t, s, "Requester", "req@x", true, domain.RoleUser)
	agent := seedUserRole(t, s, "Agent", "agent@x", true, domain.RoleAgent)
	def := domain.WorkflowDefinition{
		{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorRequester, Fields: []domain.FormField{{Key: "host", Label: "Host", Kind: domain.FieldShortText}}}},
		personStep("Rack the server"),
	}
	versionID := seedPublished(t, s, cat, def)
	now := testClock
	ticket := seedPinnedTicket(t, s, domain.Ticket{Number: 1, Title: "T", RequesterName: "Requester", RequesterEmail: "req@x", RequesterUserID: &requester, CategoryID: cat, Priority: domain.PriorityMedium, State: domain.StateNew, CreatedAt: now, UpdatedAt: now, WorkflowVersionID: &versionID})
	// A person step for the assignee requires the current assignee; the fixture
	// assigns an agent directly so both completions run without an intermediate
	// assignment step (index round-trip is the behavior under test).
	ticket.UserID = &agent
	if _, err := s.db.Exec(`UPDATE tickets SET user_id=? WHERE id=?`, agent, ticket.ID); err != nil {
		t.Fatalf("assign ticket: %v", err)
	}
	seedRun(t, s, ticket.ID, 0, "active", now)

	runner := application.NewWorkflowRunner(terminalClock{now: testClock})
	snap := application.WorkflowExecutionSnapshot{
		Ticket:   &ticket,
		Run:      &application.WorkflowRun{TicketID: ticket.ID, CurrentStepIndex: 0, Status: "active", StartedAt: testClock},
		Workflow: def,
	}

	// Step 0: requester form completion.
	formCmd := application.CompleteWorkflowCommand{
		TicketID: ticket.ID, ActorUserID: requester, ActorName: "Requester",
		ExpectedPosition: 1,
		RawAnswers:       application.RawPositionalValues{{Position: 0, Values: []string{"api-01"}}},
	}
	plan, err := runner.PlanComplete(context.Background(), snap, formCmd)
	if err != nil {
		t.Fatalf("plan form: %v", err)
	}
	if _, err := newWorkflowUnitOfWork(s.db).ApplyWorkflowPlan(context.Background(), plan); err != nil {
		t.Fatalf("apply form plan: %v", err)
	}

	// Step 1: the instructions-only person step, completed by the assignee with
	// no answers at all.
	snap.Run.CurrentStepIndex = 1
	personCmd := application.CompleteWorkflowCommand{
		TicketID: ticket.ID, ActorUserID: agent, ActorName: "Agent", ExpectedPosition: 2,
	}
	plan, err = runner.PlanComplete(context.Background(), snap, personCmd)
	if err != nil {
		t.Fatalf("plan person step: %v", err)
	}
	if _, err := newWorkflowUnitOfWork(s.db).ApplyWorkflowPlan(context.Background(), plan); err != nil {
		t.Fatalf("apply person plan: %v", err)
	}

	events, err := s.AuditStore().ListByTicket(context.Background(), ticket.ID)
	if err != nil {
		t.Fatalf("list audits: %v", err)
	}
	indexes := map[string]*int{}
	for i := range events {
		indexes[events[i].Action] = events[i].StepIndex
	}
	if got := indexes[domain.ActionWorkflowRequesterForm]; got == nil || *got != 0 {
		t.Fatalf("workflow_requester_form persisted StepIndex = %v, want 0", got)
	}
	if got := indexes[domain.ActionWorkflowAssigneeForm]; got == nil || *got != 1 {
		t.Fatalf("workflow_assignee_form persisted StepIndex = %v, want 1", got)
	}
	var emptyAnswers int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM ticket_form_answers WHERE ticket_id=? AND step_index=1 AND answers_json='[]'`, ticket.ID).Scan(&emptyAnswers); err != nil {
		t.Fatalf("read step 1 answers: %v", err)
	}
	if emptyAnswers != 1 {
		t.Fatalf("instructions-only completion persisted %d empty answer rows, want 1", emptyAnswers)
	}
	// The run completed without any transition: nothing else may carry an index.
	for _, ev := range events {
		switch ev.Action {
		case domain.ActionWorkflowRequesterForm, domain.ActionWorkflowAssigneeForm:
		default:
			if ev.StepIndex != nil {
				t.Fatalf("action %q must keep StepIndex NULL, got %d", ev.Action, *ev.StepIndex)
			}
		}
	}
}
