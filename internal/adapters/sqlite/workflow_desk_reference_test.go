package sqlite

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// TestWorkflowSaveDeskReferences proves the saved-steps desk guard: a save names
// desks that must exist AND have somebody who can act, and the check shares the
// writer reservation with the insert, so a concurrent desk deletion cannot slip
// between them.
func TestWorkflowSaveDeskReferences(t *testing.T) {
	for _, order := range []string{"deleted", "saved", "concurrent"} {
		t.Run(order, func(t *testing.T) {
			s := newTestDB(t)
			ctx := context.Background()
			cat := seedCategory(t, s, "References")
			actor := seedUserRole(t, s, "Editor", "editor@test", true, domain.RoleAdmin)
			desk := seedDeskWithMemberNamed(t, s, actor, "Target")
			ws := newWorkflowStore(s.db)
			draft := mustCanon(t, claimDef(desk))
			var writeErr, deleteErr error
			var issues []domain.WorkflowValidationIssue
			var versionNo int64
			write := func() {
				versionNo, issues, writeErr = ws.SaveVersion(ctx, cat, draft, domain.OnFinishLeaveOpen, 0, &actor)
			}
			remove := func() { deleteErr = s.DeskStore().Delete(ctx, desk) }
			switch order {
			case "deleted":
				remove()
				write()
			case "saved":
				write()
				remove()
			default:
				start := make(chan struct{})
				var wg sync.WaitGroup
				wg.Add(2)
				go func() { defer wg.Done(); <-start; write() }()
				go func() { defer wg.Done(); <-start; remove() }()
				close(start)
				wg.Wait()
			}
			if deleteErr == nil {
				// The deletion won: the save wrote nothing and named the desk.
				if writeErr != nil || len(issues) != 1 || issues[0].Key != "error.workflow.choose_desk" ||
					issues[0].Message != "Step 1: choose a desk" || versionNo != 0 {
					t.Fatalf("save after deletion = version %d, issues %+v, err %v; want one choose-desk issue", versionNo, issues, writeErr)
				}
				assertNoWorkflowVersion(t, s, cat)
				if published, err := ws.GetCurrentVersion(ctx, cat); err != nil || published != nil {
					t.Fatalf("rejected save published a version: %+v %v", published, err)
				}
			} else {
				// The save won: the desk is referenced and cannot be deleted.
				if !errors.Is(deleteErr, domain.ErrReferenced) || writeErr != nil || len(issues) != 0 || versionNo != 1 {
					t.Fatalf("save winner: delete=%v save=%v issues=%v version=%d", deleteErr, writeErr, issues, versionNo)
				}
				if _, err := s.DeskStore().GetByID(ctx, desk); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// TestWorkflowSaveRefusesUnrunnableDesk pins S7 at the store: a desk with no
// active member blocks the save, the issue is the domain's, and NOTHING is
// written — no version, no current pointer.
func TestWorkflowSaveRefusesUnrunnableDesk(t *testing.T) {
	s := newTestDB(t)
	ctx := context.Background()
	cat := seedCategory(t, s, "Unstaffed")
	actor := seedUserRole(t, s, "Editor", "editor@test", true, domain.RoleAdmin)
	desk := seedDesk(t, s, "Empty")
	ws := newWorkflowStore(s.db)
	versionNo, issues, err := ws.SaveVersion(ctx, cat, mustCanon(t, claimDef(desk)), domain.OnFinishLeaveOpen, 0, &actor)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if versionNo != 0 || len(issues) != 1 || issues[0].Key != "error.workflow.no_members" ||
		issues[0].Reason != "Empty has no active members" {
		t.Fatalf("save = version %d, issues %+v; want one no-members issue", versionNo, issues)
	}
	assertNoWorkflowVersion(t, s, cat)
}

// assertNoWorkflowVersion proves a refused save left no version and no current
// pointer behind.
func assertNoWorkflowVersion(t *testing.T, s *Store, catID int64) {
	t.Helper()
	if n := countRows(t, s, `SELECT COUNT(*) FROM workflow_versions WHERE category_id=?`, catID); n != 0 {
		t.Fatalf("workflow versions = %d, want none", n)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM category_workflows WHERE category_id=?`, catID); n != 0 {
		t.Fatalf("category workflow rows = %d, want none", n)
	}
}

// The store must expose exactly the ports the application asks for; a draft or
// attribution capability coming back would mean the model regressed.
var (
	_ application.WorkflowStore        = (*workflowStore)(nil)
	_ application.WorkflowVersionStore = (*workflowStore)(nil)
)
