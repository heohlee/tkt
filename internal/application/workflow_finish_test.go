package application_test

import (
	"context"
	"errors"
	"testing"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// TestWorkflowRunner_FinishRunsAfterTheLastHumanStep pins S5 at the runner: the
// version's on-finish setting runs as the final automatic step of the SAME
// request that completes the last authored step. The authored steps are the only
// ones a definition holds, so the finish step's index is len(authored).
func TestWorkflowRunner_FinishRunsAfterTheLastHumanStep(t *testing.T) {
	for _, tc := range []struct {
		name      string
		onFinish  domain.OnFinish
		wantState domain.State
		wantOps   []string
	}{
		{"leave open changes nothing", domain.OnFinishLeaveOpen, domain.StateNew, []string{"FormAnswerOperation", "WorkflowStepOperation"}},
		{"resolve resolves", domain.OnFinishResolve, domain.StateResolved, []string{"FormAnswerOperation", "WorkflowStepOperation", "TransitionOperation"}},
		{"close resolves then closes", domain.OnFinishClose, domain.StateClosed, []string{"FormAnswerOperation", "WorkflowStepOperation", "TransitionOperation", "TransitionOperation"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := application.NewWorkflowRunner(fixedClock())
			authored := wf(fm(domain.FormActorRequester, domain.FormField{Key: "reason", Label: "Reason", Kind: domain.FieldShortText}))
			s := snap(domain.StateNew, 0, authored)
			s.OnFinish = tc.onFinish
			pl, err := r.PlanComplete(context.Background(), s, application.CompleteWorkflowCommand{
				TicketID: 1, ActorUserID: 1, ActorName: "Rita", ExpectedPosition: 1,
				RawAnswers: application.RawPositionalValues{{Position: 0, Values: []string{"printer"}}},
			})
			if err != nil {
				t.Fatalf("PlanComplete: %v", err)
			}
			wantOps(t, pl, tc.wantOps...)
			if pl.NextCursor != len(authored)+boolToInt(tc.onFinish != domain.OnFinishLeaveOpen) {
				t.Fatalf("next cursor = %d, want %d (the run ends after the finish step)", pl.NextCursor, len(authored)+boolToInt(tc.onFinish != domain.OnFinishLeaveOpen))
			}
			if pl.NextRunStatus != "completed" || pl.Result.Run.CompletedAt == nil {
				t.Fatalf("run = status %q completed %v, want a completed run with its instant", pl.NextRunStatus, pl.Result.Run.CompletedAt)
			}
			if pl.NextTicketState != tc.wantState || pl.Result.Ticket.State != tc.wantState {
				t.Fatalf("state = %q (result %q), want %q", pl.NextTicketState, pl.Result.Ticket.State, tc.wantState)
			}
		})
	}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// TestWorkflowRunner_InstructionsOnlyPersonStep pins the merged person step (S4):
// a step with instructions and no fields completes with an EMPTY answer array,
// and it is still restricted to the current assignee — no role bypass.
func TestWorkflowRunner_InstructionsOnlyPersonStep(t *testing.T) {
	r := application.NewWorkflowRunner(fixedClock())
	assignee := int64(9)
	authored := wf(personStep("Rack the server"))
	t.Run("the assignee completes it with no answers", func(t *testing.T) {
		s := snap(domain.StateInProgress, 0, authored)
		s.Ticket.UserID = &assignee
		pl, err := r.PlanComplete(context.Background(), s, application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: assignee, ActorName: "Ana", ExpectedPosition: 1})
		if err != nil {
			t.Fatalf("PlanComplete: %v", err)
		}
		wantOps(t, pl, "FormAnswerOperation", "WorkflowStepOperation")
		fa := pl.Operations[0].(application.FormAnswerOperation)
		if string(fa.AnswersJSON) != "[]" {
			t.Fatalf("answers = %s, want the empty array", fa.AnswersJSON)
		}
		ws := pl.Operations[1].(application.WorkflowStepOperation)
		if ws.Audit.Action != domain.ActionWorkflowAssigneeForm {
			t.Fatalf("completion audit = %q, want the assignee form action", ws.Audit.Action)
		}
	})
	t.Run("a non-assignee is refused", func(t *testing.T) {
		s := snap(domain.StateInProgress, 0, authored)
		other := int64(11)
		s.Ticket.UserID = &other
		pl, err := r.PlanComplete(context.Background(), s, application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: assignee, ActorName: "Ana", ExpectedPosition: 1})
		var forbidden *domain.ForbiddenError
		if !errors.As(err, &forbidden) {
			t.Fatalf("err = %v, want a ForbiddenError", err)
		}
		if len(pl.Operations) != 0 {
			t.Fatalf("a refused completion planned %d operations", len(pl.Operations))
		}
	})
}
