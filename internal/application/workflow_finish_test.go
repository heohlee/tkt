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

// TestWorkflowRunner_ClosingNote pins issue #541 at the runner: completing the
// step whose finish resolves the ticket may carry an optional closing note,
// which the plan turns into ONE public comment by the completing person, marked
// as the closing note and stamped with the plan's instant. A blank note adds
// nothing, and a note on a completion that does not resolve the ticket is refused
// with nothing planned.
func TestWorkflowRunner_ClosingNote(t *testing.T) {
	assignee := int64(9)
	complete := func(t *testing.T, onFinish domain.OnFinish, steps domain.WorkflowDefinition, note string) (application.WorkflowMutationPlan, error) {
		t.Helper()
		s := snap(domain.StateInProgress, 0, steps)
		s.OnFinish = onFinish
		s.Ticket.UserID = &assignee
		return application.NewWorkflowRunner(fixedClock()).PlanComplete(context.Background(), s, application.CompleteWorkflowCommand{
			TicketID: 1, ActorUserID: assignee, ActorName: "Ana", ActorRole: domain.RoleAgent, ExpectedPosition: 1, ClosingNote: note,
		})
	}
	t.Run("a note on the resolving step becomes the closing comment", func(t *testing.T) {
		pl, err := complete(t, domain.OnFinishResolve, wf(personStep("Handle the ticket")), "  Restarted the ERP service.  ")
		if err != nil {
			t.Fatalf("PlanComplete: %v", err)
		}
		c := pl.ClosingComment
		if c == nil {
			t.Fatal("the plan carries no closing comment")
		}
		if c.TicketID != 1 || c.Author != "Ana" || c.AuthorUserID == nil || *c.AuthorUserID != assignee || c.AuthorRole != domain.RoleAgent ||
			c.Body != "Restarted the ERP service." || c.Visibility != domain.CommentPublic || !c.ClosingNote || !c.CreatedAt.Equal(fixedClock().Now()) {
			t.Fatalf("closing comment = %+v", c)
		}
		if pl.NextTicketState != domain.StateResolved {
			t.Fatalf("state = %q, want resolved", pl.NextTicketState)
		}
	})
	t.Run("a blank note adds no comment", func(t *testing.T) {
		pl, err := complete(t, domain.OnFinishResolve, wf(personStep("Handle the ticket")), "   ")
		if err != nil {
			t.Fatalf("PlanComplete: %v", err)
		}
		if pl.ClosingComment != nil {
			t.Fatalf("closing comment = %+v, want none", pl.ClosingComment)
		}
	})
	for _, tc := range []struct {
		name     string
		onFinish domain.OnFinish
		steps    domain.WorkflowDefinition
	}{
		{"leave open", domain.OnFinishLeaveOpen, wf(personStep("Handle the ticket"))},
		{"close", domain.OnFinishClose, wf(personStep("Handle the ticket"))},
		{"a step before the last", domain.OnFinishResolve, wf(personStep("Diagnose"), personStep("Fix"))},
	} {
		t.Run("a note is refused when the completion does not resolve: "+tc.name, func(t *testing.T) {
			pl, err := complete(t, tc.onFinish, tc.steps, "note")
			var ve *domain.ValidationError
			if !errors.As(err, &ve) || ve.Field != "closing_note" || ve.Key != "error.closing_note_without_resolution" {
				t.Fatalf("err = %v, want the closing_note validation error", err)
			}
			if len(pl.Operations) != 0 || pl.ClosingComment != nil {
				t.Fatalf("a refused completion planned %+v", pl)
			}
		})
	}
}
