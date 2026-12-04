package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// personStep builds the ONE person step the model has (S4): a form step for the
// current assignee that carries instructions and no fields. It is what the
// fixtures use wherever the old manual task step was used, and an
// instructions-only step completes with no answers.
func personStep(instructions string) domain.WorkflowStep {
	return domain.WorkflowStep{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorAssignee, Instructions: instructions}}
}

// personDef is a pinned single person step.
func personDef(instructions string) domain.WorkflowDefinition {
	return domain.WorkflowDefinition{personStep(instructions)}
}

// publishFixture saves canon as the category's next version through the guarded
// save (saving IS publishing) and returns the new version id.
func publishFixture(t *testing.T, s *Store, catID int64, canon []byte) int64 {
	t.Helper()
	current, err := currentVersionNo(context.Background(), s, catID)
	if err != nil {
		t.Fatalf("current version number: %v", err)
	}
	if _, issues, err := s.WorkflowStore().SaveVersion(context.Background(), catID, canon, domain.OnFinishLeaveOpen, current, nil); err != nil {
		t.Fatalf("save workflow version: %v", err)
	} else if len(issues) > 0 {
		t.Fatalf("save workflow version issues: %+v", issues)
	}
	vid, err := currentVersionID(context.Background(), s, catID)
	if err != nil {
		t.Fatalf("current version id: %v", err)
	}
	return vid
}

// waitingFormDef is the authored definition the finish fixtures use: one
// requester form step with nothing to ask, so completing it reaches the
// version's on-finish step. The finish is never authored (S5).
func waitingFormDef() domain.WorkflowDefinition {
	return domain.WorkflowDefinition{{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorRequester, Instructions: "Describe what you need"}}}
}

// waitingFormOps is the coherent completing group for waitingFormDef at step 0:
// the empty answer array plus the requester-form completion audit.
func waitingFormOps(now time.Time, tk domain.Ticket, actor int64, actorName string) []application.WorkflowOperation {
	ws := domain.AuditEvent{TicketID: tk.ID, Actor: actorName, ActorUserID: &actor, Action: domain.ActionWorkflowRequesterForm, CreatedAt: now}
	return []application.WorkflowOperation{
		application.FormAnswerOperation{StepIndex: 0, AnswersJSON: []byte(`[]`), SubmittedByUserID: actor, SubmittedAt: now},
		application.WorkflowStepOperation{StepIndex: 0, Audit: ws},
	}
}

// finishOp is one automatic lifecycle transition planned by the runtime finish
// step at step index idx. A create plan carries the ZERO ticket-id placeholder.
func finishOp(ticketID int64, idx int, from, to domain.State, at time.Time) application.WorkflowOperation {
	f, t := string(from), string(to)
	field := "state"
	return application.TransitionOperation{StepIndex: idx, Audit: domain.AuditEvent{
		TicketID: ticketID, Actor: "workflow", Action: domain.ActionTransition,
		Field: &field, FromValue: &f, ToValue: &t, CreatedAt: at,
	}}
}

// autoFinishFixture seeds a category whose version is ONE automatic routing step
// (least_loaded to a staffed desk) and finishes with resolve, so the finish step
// is index 1 of the walked definition. It returns the category, the desk, the
// version id, and the AUTHORED definition; a create plan for it is
// leastLoadedCreateOps followed by the in_progress->resolved finish transition.
func autoFinishFixture(t *testing.T, s *Store) (catID, deskID, versionID int64, authored domain.WorkflowDefinition) {
	t.Helper()
	agent := seedUser(t, s, "Finish Agent", "finish@tkt.test", true)
	catID = seedCategory(t, s, "Finish")
	deskID = seedDeskWithMember(t, s, agent)
	authored = leastLoadedDef(deskID)
	versionID = seedPublishedFinishing(t, s, catID, authored, domain.OnFinishResolve)
	return catID, deskID, versionID, authored
}

// seedSaved saves def as a NEW version of catID through the production store, so
// the fixture's rows are the ones a save writes (version number, on_finish and
// the current pointer). It returns the version id.
func seedSaved(t *testing.T, s *Store, catID int64, def domain.WorkflowDefinition, onFinish domain.OnFinish) int64 {
	t.Helper()
	canon, err := def.MarshalCanonical()
	if err != nil {
		t.Fatalf("canonicalize def: %v", err)
	}
	current, err := currentVersionNo(context.Background(), s, catID)
	if err != nil {
		t.Fatalf("current version number: %v", err)
	}
	if _, issues, err := s.WorkflowStore().SaveVersion(context.Background(), catID, canon, onFinish, current, nil); err != nil {
		t.Fatalf("save workflow version: %v", err)
	} else if len(issues) > 0 {
		t.Fatalf("save workflow version issues: %+v", issues)
	}
	vid, err := currentVersionID(context.Background(), s, catID)
	if err != nil {
		t.Fatalf("current version id: %v", err)
	}
	return vid
}

// currentVersionNo answers the category's current version number (0 when it has
// none) straight from the store's own read path.
func currentVersionNo(ctx context.Context, s *Store, catID int64) (int64, error) {
	current, err := s.WorkflowVersionStore().GetCurrentVersion(ctx, catID)
	if err != nil || current == nil {
		return 0, err
	}
	return current.VersionNo, nil
}

// currentVersionID answers the category's current version id (0 when it has
// none).
func currentVersionID(ctx context.Context, s *Store, catID int64) (int64, error) {
	current, err := s.WorkflowVersionStore().GetCurrentVersion(ctx, catID)
	if err != nil || current == nil {
		return 0, err
	}
	return current.VersionID, nil
}
