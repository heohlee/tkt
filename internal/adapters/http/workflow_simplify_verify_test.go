package httpadapter

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"strconv"
	"testing"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// dumpRows concatenates the rows of one single-column query so a test can
// compare a table byte-for-byte before and after a refused write.
func dumpRows(t *testing.T, db *sql.DB, inner string) string {
	t.Helper()
	var out string
	if err := db.QueryRow("SELECT COALESCE(GROUP_CONCAT(r,';'),'') FROM (" + inner + ")").Scan(&out); err != nil {
		t.Fatalf("dump %q: %v", inner, err)
	}
	return out
}

const dumpVersionsSQL = `SELECT wv.id||'|'||wv.category_id||'|'||wv.version_no||'|'||wv.steps_json||'|'||wv.on_finish||'|'||COALESCE(wv.published_by_user_id,-1)||'|'||wv.published_at AS r FROM workflow_versions wv ORDER BY wv.id`
const dumpPointerSQL = `SELECT category_id||'|'||current_version_id AS r FROM category_workflows ORDER BY category_id`

func instructionsForm(instructions string) domain.WorkflowDefinition {
	return domain.WorkflowDefinition{{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorAssignee, Instructions: instructions}}}
}

// TestSaveVersionRefusalWritesNothing pins S3+S7: a stale expected version and
// every validation finding (shape and desk facts) are refused with zero writes,
// and a stale guard is refused on the HTTP builder transport too.
func TestSaveVersionRefusalWritesNothing(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	db := h.rawDB(t)
	cat, err := h.categories.Create(ctx, "Guard")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	empty, err := h.desks.Create(ctx, *h.admin, "NoMembers")
	if err != nil {
		t.Fatalf("create desk: %v", err)
	}
	if _, iss, err := h.workflows.SaveVersion(ctx, *h.admin, cat.ID, instructionsForm("read"), domain.OnFinishClose, 0); err != nil || len(iss) > 0 {
		t.Fatalf("first save: %v %v", iss, err)
	}
	versions, pointer := dumpRows(t, db, dumpVersionsSQL), dumpRows(t, db, dumpPointerSQL)

	if _, _, err := h.workflows.SaveVersion(ctx, *h.admin, cat.ID, instructionsForm("stale"), domain.OnFinishClose, 0); err == nil {
		t.Error("stale expected version was accepted (S3)")
	}
	bad := []domain.WorkflowDefinition{
		{},
		{{Type: domain.StepResolve}},
		{{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: empty.ID, Strategy: domain.StrategyClaim}}},
		instructionsForm(""),
	}
	for _, def := range bad {
		if _, iss, err := h.workflows.SaveVersion(ctx, *h.admin, cat.ID, def, domain.OnFinishLeaveOpen, 1); err != nil || len(iss) == 0 {
			t.Errorf("definition %+v accepted: issues=%v err=%v (S7)", def, iss, err)
		}
	}
	if dumpRows(t, db, dumpVersionsSQL) != versions || dumpRows(t, db, dumpPointerSQL) != pointer {
		t.Fatal("a refused save wrote rows")
	}
	stale := url.Values{"action": {"save"}, "draft": {string(mustCanonical(t, instructionsForm("read")))}, "on_finish": {"close"}, "draft_revision": {"0"}}
	if rec := h.postForm(t, "/categories/"+strconv.FormatInt(cat.ID, 10)+"/workflow", stale, false); rec.Code != 409 {
		t.Errorf("stale builder save = %d, want 409", rec.Code)
	}
	if dumpRows(t, db, dumpVersionsSQL) != versions || dumpRows(t, db, dumpPointerSQL) != pointer {
		t.Fatal("a stale builder save wrote rows")
	}
}

func mustCanonical(t *testing.T, def domain.WorkflowDefinition) []byte {
	t.Helper()
	b, err := def.MarshalCanonical()
	if err != nil {
		t.Fatalf("canonical: %v", err)
	}
	return b
}

// TestOnFinishAtCreationAndAfterLastStep pins S5 for all three settings at both
// moments, the S3 pin (older tickets keep their definition), and the S4
// instructions-only completion with empty answers.
func TestOnFinishAtCreationAndAfterLastStep(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	db := h.rawDB(t)
	desk, err := h.desks.Create(ctx, *h.admin, "Auto")
	if err != nil {
		t.Fatalf("create desk: %v", err)
	}
	h.staff(t, desk.ID)

	// every step automatic: the finish setting runs at creation.
	for _, tc := range []struct{ onFinish, want, run string }{{"close", "closed", "completed"}, {"resolve", "resolved", "completed"}, {"leave_open", "in_progress", "completed"}} {
		cat, err := h.categories.Create(ctx, "Auto-"+tc.onFinish)
		if err != nil {
			t.Fatalf("create category: %v", err)
		}
		def := domain.WorkflowDefinition{{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: desk.ID, Strategy: domain.StrategyLeastLoaded}}}
		if _, iss, err := h.workflows.SaveVersion(ctx, *h.admin, cat.ID, def, domain.OnFinish(tc.onFinish), 0); err != nil || len(iss) > 0 {
			t.Fatalf("save %s: %v %v", tc.onFinish, iss, err)
		}
		tkt, err := h.tickets.Create(ctx, *h.admin, application.CreateTicketInput{Title: "auto", CategoryID: cat.ID, Priority: domain.PriorityMedium})
		if err != nil {
			t.Fatalf("create ticket: %v", err)
		}
		if string(tkt.State) != tc.want {
			t.Errorf("on_finish=%s at creation: state = %q, want %q", tc.onFinish, tkt.State, tc.want)
		}
		if got := scanOneString(t, db, `SELECT status FROM ticket_workflow_runs WHERE ticket_id=?`, tkt.ID); got != tc.run {
			t.Errorf("on_finish=%s: run = %q, want %q", tc.onFinish, got, tc.run)
		}
	}

	// a human step first: the setting applies when the LAST step completes.
	for _, tc := range []struct{ onFinish, want string }{{"resolve", "resolved"}, {"close", "closed"}, {"leave_open", "new"}} {
		cat, err := h.categories.Create(ctx, "Human-"+tc.onFinish)
		if err != nil {
			t.Fatalf("create category: %v", err)
		}
		if _, iss, err := h.workflows.SaveVersion(ctx, *h.admin, cat.ID, instructionsForm("just read this"), domain.OnFinish(tc.onFinish), 0); err != nil || len(iss) > 0 {
			t.Fatalf("save %s: %v %v", tc.onFinish, iss, err)
		}
		tkt, err := h.tickets.Create(ctx, *h.admin, application.CreateTicketInput{Title: "human", CategoryID: cat.ID, Priority: domain.PriorityMedium})
		if err != nil {
			t.Fatalf("create ticket: %v", err)
		}
		h.assignTicket(t, tkt.ID, h.admin.ID)
		path := "/tickets/" + strconv.FormatInt(tkt.ID, 10) + "/workflow/steps/1/complete"
		// an instructions-only person step posts no answers at all.
		if rec := h.postForm(t, path, url.Values{}, false); rec.Code != http.StatusOK {
			t.Fatalf("on_finish=%s completion = %d, want 200", tc.onFinish, rec.Code)
		}
		if got := scanOneString(t, db, `SELECT state FROM tickets WHERE id=?`, tkt.ID); got != tc.want {
			t.Errorf("on_finish=%s after last step: state = %q, want %q", tc.onFinish, got, tc.want)
		}
		if got := scanOneString(t, db, `SELECT answers_json FROM ticket_form_answers WHERE ticket_id=? AND step_index=0`, tkt.ID); got != "[]" {
			t.Errorf("instructions-only answers = %q, want []", got)
		}
	}

	// S3: a ticket created before a later save keeps the definition it was
	// created with, while new tickets run on the newer version.
	cat, err := h.categories.Create(ctx, "PinKeep")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	if _, iss, err := h.workflows.SaveVersion(ctx, *h.admin, cat.ID, instructionsForm("v1 text"), domain.OnFinishLeaveOpen, 0); err != nil || len(iss) > 0 {
		t.Fatalf("save v1: %v %v", iss, err)
	}
	old, err := h.tickets.Create(ctx, *h.admin, application.CreateTicketInput{Title: "old", CategoryID: cat.ID, Priority: domain.PriorityMedium})
	if err != nil {
		t.Fatalf("create ticket: %v", err)
	}
	if _, iss, err := h.workflows.SaveVersion(ctx, *h.admin, cat.ID, instructionsForm("v2 text"), domain.OnFinishClose, 1); err != nil || len(iss) > 0 {
		t.Fatalf("save v2: %v %v", iss, err)
	}
	snap, err := h.store.WorkflowRunStore().GetWorkflowExecution(ctx, old.ID)
	if err != nil || snap == nil {
		t.Fatalf("pinned snapshot: %v %v", snap, err)
	}
	if len(snap.Workflow) != 1 || snap.Workflow[0].Form == nil || snap.Workflow[0].Form.Instructions != "v1 text" || snap.OnFinish != domain.OnFinishLeaveOpen {
		t.Errorf("old ticket walks %+v on_finish %q, want the pinned v1 definition", snap.Workflow, snap.OnFinish)
	}
}
