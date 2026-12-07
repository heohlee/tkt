package sqlite

import (
	"context"
	"testing"

	"github.com/heohlee/tkt/internal/domain"
)

// TestDetachedWorkflowKeepsItsHistory pins issue #542: a run records the
// version its ticket was pinned to when it started, so once a reopen detaches
// the ticket the run is still readable as history — its steps, cursor and
// finish setting for the Steps panel, and its form answers for Activity —
// while the execution read reports no workflow at all. A pinned ticket has no
// detached history, a run that predates migration 0051 reads without its
// steps, and a ticket that never ran a workflow has none.
func TestDetachedWorkflowKeepsItsHistory(t *testing.T) {
	s := newTestDB(t)
	ctx := context.Background()
	category := seedCategory(t, s, "General")
	requester := seedUser(t, s, "Requester", "requester@example.com", true)
	def := domain.WorkflowDefinition{{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorRequester, Instructions: "Tell us the region",
		Fields: []domain.FormField{{Key: "region", Label: "Region", Kind: domain.FieldShortText}}}}, personStep("Handle the ticket")}
	versionID := seedPublishedFinishing(t, s, category, def, domain.OnFinishResolve)
	ticket := seedPinnedTicket(t, s, domain.Ticket{Number: 1, Title: "T", RequesterUserID: &requester, CategoryID: category,
		Priority: domain.PriorityMedium, State: domain.StateResolved, CreatedAt: testClock, UpdatedAt: testClock, WorkflowVersionID: &versionID})
	seedRun(t, s, ticket.ID, 2, "active", testClock)
	mustExec(t, s, `UPDATE ticket_workflow_runs SET status = 'completed', completed_at = ? WHERE ticket_id = ?`, formatTime(testClock), ticket.ID)
	mustExec(t, s, `INSERT INTO ticket_form_answers(ticket_id, step_index, answers_json, submitted_by_user_id, submitted_at) VALUES (?, 0, ?, ?, ?)`,
		ticket.ID, `["eu-west-1"]`, requester, formatTime(testClock))

	if n := countRows(t, s, `SELECT COUNT(*) FROM ticket_workflow_runs WHERE ticket_id = ? AND workflow_version_id = ?`, ticket.ID, versionID); n != 1 {
		t.Fatal("a new run must record the version its ticket is pinned to")
	}
	if snap, err := s.WorkflowRunStore().GetDetachedWorkflow(ctx, ticket.ID); err != nil || snap != nil {
		t.Fatalf("a pinned ticket has no detached history, got %+v, %v", snap, err)
	}

	mustExec(t, s, `UPDATE tickets SET workflow_version_id = NULL, state = 'in_progress' WHERE id = ?`, ticket.ID)
	if snap, err := s.WorkflowRunStore().GetWorkflowExecution(ctx, ticket.ID); err != nil || snap != nil {
		t.Fatalf("a detached ticket has no workflow execution, got %+v, %v", snap, err)
	}
	snap, err := s.WorkflowRunStore().GetDetachedWorkflow(ctx, ticket.ID)
	if err != nil || snap == nil || snap.Run == nil {
		t.Fatalf("detached history = %+v, %v", snap, err)
	}
	if snap.Run.Status != "completed" || snap.Run.CurrentStepIndex != 2 || len(snap.Workflow) != 2 || snap.OnFinish != domain.OnFinishResolve {
		t.Fatalf("detached history = run %+v, %d steps, finish %q", snap.Run, len(snap.Workflow), snap.OnFinish)
	}
	if snap.Workflow[1].Form == nil || snap.Workflow[1].Form.Instructions != "Handle the ticket" {
		t.Fatalf("detached history must carry the run's own steps, got %+v", snap.Workflow)
	}
	stepCtx, err := s.WorkflowResponseStore().WorkflowStepContext(ctx, ticket.ID, 0)
	if err != nil || stepCtx == nil || len(stepCtx.Fields) != 1 || stepCtx.Fields[0].Value != "eu-west-1" {
		t.Fatalf("a detached ticket's Activity must keep its form answers, got %+v, %v", stepCtx, err)
	}

	mustExec(t, s, `UPDATE ticket_workflow_runs SET workflow_version_id = NULL WHERE ticket_id = ?`, ticket.ID)
	snap, err = s.WorkflowRunStore().GetDetachedWorkflow(ctx, ticket.ID)
	if err != nil || snap == nil || snap.Run == nil || len(snap.Workflow) != 0 {
		t.Fatalf("a run detached before 0051 reads as a run without steps, got %+v, %v", snap, err)
	}

	manual := seedTicket(t, s, domain.Ticket{Number: 2, Title: "manual", CategoryID: category, Priority: domain.PriorityMedium,
		State: domain.StateNew, CreatedAt: testClock, UpdatedAt: testClock})
	if snap, err := s.WorkflowRunStore().GetDetachedWorkflow(ctx, manual.ID); err != nil || snap != nil {
		t.Fatalf("a ticket that never ran a workflow has no history, got %+v, %v", snap, err)
	}
}
