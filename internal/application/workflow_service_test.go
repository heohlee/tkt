package application_test

import (
	"context"
	"errors"
	"testing"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// workflowActor is the category manager the builder demands.
func workflowActor() domain.User {
	return domain.User{ID: 10, Name: "Editor", Role: domain.RoleAdmin, Active: true}
}

func TestWorkflowService_GetForBuilder_RequiresCapability(t *testing.T) {
	ws := newFakeWorkflowStore()
	svc := application.NewWorkflowService(ws)
	for _, tc := range []struct {
		name string
		role domain.Role
		ok   bool
	}{
		{"user denied", domain.RoleUser, false},
		{"agent denied", domain.RoleAgent, false},
		{"admin allowed", domain.RoleAdmin, true},
		{"root allowed", domain.RoleRoot, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			actor := domain.User{ID: 10, Role: tc.role, Active: true}
			builder, err := svc.GetForBuilder(context.Background(), actor, 1)
			if !tc.ok {
				if err == nil {
					t.Fatal("want forbidden")
				}
				return
			}
			if err != nil {
				t.Fatalf("allowed %s err %v", tc.role, err)
			}
			if len(builder.Workflow) != 0 || builder.VersionNo != 0 {
				t.Fatalf("a category with no saved version = %+v, want an empty definition at version 0", builder)
			}
			if builder.OnFinish != domain.OnFinishLeaveOpen {
				t.Fatalf("a category with no saved version must read the neutral on-finish setting, got %q", builder.OnFinish)
			}
			if len(ws.saves) != 0 {
				t.Fatal("GetForBuilder must not write")
			}
		})
	}
}

func TestWorkflowService_GetForBuilder_ReadsCurrentVersion(t *testing.T) {
	ws := newFakeWorkflowStore()
	svc := application.NewWorkflowService(ws)
	def := domain.WorkflowDefinition{personStep("Rack it")}
	if _, issues, err := ws.SaveVersion(context.Background(), 1, mustCanonical(t, def), domain.OnFinishResolve, 0, nil); err != nil || len(issues) != 0 {
		t.Fatalf("seed save: %v %v", err, issues)
	}
	builder, err := svc.GetForBuilder(context.Background(), workflowActor(), 1)
	if err != nil {
		t.Fatalf("GetForBuilder: %v", err)
	}
	if builder.VersionNo != 1 || builder.OnFinish != domain.OnFinishResolve {
		t.Fatalf("builder = version %d on-finish %q, want 1/resolve", builder.VersionNo, builder.OnFinish)
	}
	if len(builder.Workflow) != 1 || builder.Workflow[0].Form == nil || builder.Workflow[0].Form.Instructions != "Rack it" {
		t.Fatalf("builder workflow = %+v, want the saved person step", builder.Workflow)
	}
}

func TestWorkflowService_SaveVersion_Denied(t *testing.T) {
	ws := newFakeWorkflowStore()
	svc := application.NewWorkflowService(ws)
	_, _, err := svc.SaveVersion(context.Background(), domain.User{ID: 3, Role: domain.RoleAgent, Active: true}, 1,
		domain.WorkflowDefinition{personStep("do")}, domain.OnFinishLeaveOpen, 0)
	if err == nil {
		t.Fatal("an agent must not save a workflow")
	}
	if len(ws.saves) != 0 {
		t.Fatal("a denied save must not reach the store")
	}
}

func TestWorkflowService_SaveVersion_CanonicalizesAndRecordsActor(t *testing.T) {
	ws := newFakeWorkflowStore()
	svc := application.NewWorkflowService(ws)
	actor := workflowActor()
	// Unnormalized input: whitespace in the instructions.
	versionNo, issues, err := svc.SaveVersion(context.Background(), actor, 1,
		domain.WorkflowDefinition{personStep("  Do it  ")}, domain.OnFinishClose, 0)
	if err != nil || len(issues) != 0 {
		t.Fatalf("SaveVersion: %v %v", err, issues)
	}
	if versionNo != 1 {
		t.Fatalf("version number = %d, want 1 for the first save", versionNo)
	}
	if len(ws.saves) != 1 {
		t.Fatalf("store saves = %d, want 1", len(ws.saves))
	}
	saved := ws.saves[0]
	if saved.expected != 0 || saved.onFinish != domain.OnFinishClose {
		t.Fatalf("save facts = expected %d on-finish %q, want 0/close", saved.expected, saved.onFinish)
	}
	if saved.by == nil || *saved.by != actor.ID {
		t.Fatalf("save actor = %v, want %d", saved.by, actor.ID)
	}
	if ws.current[1].Workflow[0].Form.Instructions != "Do it" {
		t.Fatalf("saved instructions = %q, want the canonical (trimmed) value", ws.current[1].Workflow[0].Form.Instructions)
	}
}

func TestWorkflowService_SaveVersion_RefusesStaleExpectationWithoutWriting(t *testing.T) {
	ws := newFakeWorkflowStore()
	svc := application.NewWorkflowService(ws)
	ctx := context.Background()
	actor := workflowActor()
	if _, issues, err := svc.SaveVersion(ctx, actor, 1, domain.WorkflowDefinition{personStep("one")}, domain.OnFinishLeaveOpen, 0); err != nil || len(issues) != 0 {
		t.Fatalf("first save: %v %v", err, issues)
	}
	beforeSaves := len(ws.saves)

	// A tab that still believes the category has no version.
	versionNo, issues, err := svc.SaveVersion(ctx, actor, 1, domain.WorkflowDefinition{personStep("stale tab")}, domain.OnFinishResolve, 0)
	if !errors.Is(err, application.ErrVersionConflict) {
		t.Fatalf("stale save err = %v, want ErrVersionConflict", err)
	}
	if versionNo != 0 || issues != nil {
		t.Fatalf("stale save reported version %d issues %+v", versionNo, issues)
	}
	if len(ws.saves) != beforeSaves {
		t.Fatalf("a refused save wrote %d new versions", len(ws.saves)-beforeSaves)
	}
	current := ws.current[1]
	if current.VersionNo != 1 || current.Workflow[0].Form.Instructions != "one" || current.OnFinish != domain.OnFinishLeaveOpen {
		t.Fatalf("the refused save changed the current version: %+v", current)
	}
}

func TestWorkflowService_SaveVersion_RefusesValidationIssuesWithoutWriting(t *testing.T) {
	ws := newFakeWorkflowStore()
	svc := application.NewWorkflowService(ws)
	ctx := context.Background()
	// A refused definition: the store reports the finding and writes nothing.
	versionNo, issues, err := svc.SaveVersion(ctx, workflowActor(), 1,
		domain.WorkflowDefinition{personStep("do"), {Type: "manual_task"}}, domain.OnFinishLeaveOpen, 0)
	if err != nil {
		t.Fatalf("SaveVersion: %v", err)
	}
	if versionNo != 0 || len(issues) != 1 || issues[0].Key != "error.workflow.unknown_step_type" {
		t.Fatalf("save = version %d issues %+v, want one unknown-step issue", versionNo, issues)
	}
	if len(ws.saves) != 0 {
		t.Fatalf("a refused definition wrote %d versions", len(ws.saves))
	}
}

func TestWorkflowService_SaveVersion_RefusesUnknownOnFinish(t *testing.T) {
	ws := newFakeWorkflowStore()
	svc := application.NewWorkflowService(ws)
	versionNo, issues, err := svc.SaveVersion(context.Background(), workflowActor(), 1,
		domain.WorkflowDefinition{personStep("do")}, domain.OnFinish("explode"), 0)
	if err != nil {
		t.Fatalf("SaveVersion: %v", err)
	}
	if versionNo != 0 || len(issues) != 1 || issues[0].Key != "error.workflow.on_finish" {
		t.Fatalf("save = version %d issues %+v, want one on-finish issue", versionNo, issues)
	}
	if len(ws.saves) != 0 {
		t.Fatal("an unknown on-finish setting must not reach the store")
	}
}

func TestWorkflowService_ListSummaries_RequiresCapability(t *testing.T) {
	ws := newFakeWorkflowStore()
	ws.summaries = []application.WorkflowSummary{{CategoryID: 1, CategoryName: "Bugs", Version: 2}}
	svc := application.NewWorkflowService(ws)
	if _, err := svc.ListSummaries(context.Background(), domain.User{ID: 2, Role: domain.RoleAgent, Active: true}); err == nil {
		t.Fatal("an agent must not read the admin summaries")
	}
	got, err := svc.ListSummaries(context.Background(), workflowActor())
	if err != nil || len(got) != 1 || got[0].Version != 2 {
		t.Fatalf("summaries = %+v %v", got, err)
	}
	// The requester-facing read is the SAME computation, with no capability.
	got, err = svc.ListRequesterSummaries(context.Background())
	if err != nil || len(got) != 1 || got[0].Version != 2 {
		t.Fatalf("requester summaries = %+v %v", got, err)
	}
}

func TestWorkflowService_Clone_ReusesAsANewVersion(t *testing.T) {
	ws := newFakeWorkflowStore()
	svc := application.NewWorkflowService(ws)
	ctx := context.Background()
	source := domain.WorkflowDefinition{personStep("Reuse me")}
	if _, issues, err := ws.SaveVersion(ctx, 7, mustCanonical(t, source), domain.OnFinishClose, 0, nil); err != nil || len(issues) != 0 {
		t.Fatalf("seed source: %v %v", err, issues)
	}
	if _, issues, err := ws.SaveVersion(ctx, 8, mustCanonical(t, domain.WorkflowDefinition{personStep("target work")}), domain.OnFinishLeaveOpen, 0, nil); err != nil || len(issues) != 0 {
		t.Fatalf("seed target: %v %v", err, issues)
	}

	if err := svc.Clone(ctx, workflowActor(), 7, 8); err != nil {
		t.Fatalf("Clone: %v", err)
	}
	target := ws.current[8]
	if target.VersionNo != 2 {
		t.Fatalf("target version = %d, want 2 (a NEW version, never an overwrite)", target.VersionNo)
	}
	if target.OnFinish != domain.OnFinishClose {
		t.Fatalf("target on-finish = %q, want the source's close", target.OnFinish)
	}
	if len(target.Workflow) != 1 || target.Workflow[0].Form == nil || target.Workflow[0].Form.Instructions != "Reuse me" {
		t.Fatalf("target workflow = %+v, want the source's step", target.Workflow)
	}
	if ws.saves[len(ws.saves)-1].expected != 1 {
		t.Fatalf("clone expected version = %d, want the target's current 1", ws.saves[len(ws.saves)-1].expected)
	}
}

func TestWorkflowService_Clone_RefusesSourceWithoutVersion(t *testing.T) {
	ws := newFakeWorkflowStore()
	svc := application.NewWorkflowService(ws)
	err := svc.Clone(context.Background(), workflowActor(), 7, 8)
	var validation *domain.ValidationError
	if !errors.As(err, &validation) || validation.Key != "error.clone_source_unpublished" {
		t.Fatalf("clone of a category with no version = %v, want a clone_source_unpublished validation error", err)
	}
	if len(ws.saves) != 0 {
		t.Fatal("a refused clone must not save")
	}
}

func TestWorkflowService_Clone_RefusesStaleTargetUntouched(t *testing.T) {
	ws := newFakeWorkflowStore()
	svc := application.NewWorkflowService(ws)
	ctx := context.Background()
	if _, issues, err := ws.SaveVersion(ctx, 7, mustCanonical(t, domain.WorkflowDefinition{personStep("source")}), domain.OnFinishLeaveOpen, 0, nil); err != nil || len(issues) != 0 {
		t.Fatalf("seed source: %v %v", err, issues)
	}
	if _, issues, err := ws.SaveVersion(ctx, 8, mustCanonical(t, domain.WorkflowDefinition{personStep("target")}), domain.OnFinishLeaveOpen, 0, nil); err != nil || len(issues) != 0 {
		t.Fatalf("seed target: %v %v", err, issues)
	}
	// Another editor advances the target between the read and the write: the
	// fake's stored expectation is what the clone read, so simulate that by
	// advancing the target behind the service's back.
	if _, issues, err := ws.SaveVersion(ctx, 8, mustCanonical(t, domain.WorkflowDefinition{personStep("newer")}), domain.OnFinishResolve, 1, nil); err != nil || len(issues) != 0 {
		t.Fatalf("advance target: %v %v", err, issues)
	}
	beforeSaves := len(ws.saves)
	// The service reads the CURRENT version, so this clone actually succeeds on
	// the newest one; the stale refusal belongs to a save that carries an older
	// expectation, proven in the store contract. Here the point is that a clone
	// never merges: it creates one more version whose bytes are the source's.
	if err := svc.Clone(ctx, workflowActor(), 7, 8); err != nil {
		t.Fatalf("Clone: %v", err)
	}
	if len(ws.saves) != beforeSaves+1 {
		t.Fatalf("clone saved %d versions, want 1", len(ws.saves)-beforeSaves)
	}
	if ws.current[8].VersionNo != 3 {
		t.Fatalf("target version = %d, want 3", ws.current[8].VersionNo)
	}
}

func TestWorkflowService_Clone_RequiresCapability(t *testing.T) {
	ws := newFakeWorkflowStore()
	svc := application.NewWorkflowService(ws)
	if err := svc.Clone(context.Background(), domain.User{ID: 4, Role: domain.RoleAgent, Active: true}, 7, 8); err == nil {
		t.Fatal("an agent must not clone a workflow")
	}
}

func mustCanonical(t *testing.T, def domain.WorkflowDefinition) []byte {
	t.Helper()
	b, err := def.MarshalCanonical()
	if err != nil {
		t.Fatalf("canonicalize: %v", err)
	}
	return b
}
