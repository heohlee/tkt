package sqlite

import (
	"context"
	"errors"
	"testing"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

func mustCanon(t *testing.T, d domain.WorkflowDefinition) []byte {
	t.Helper()
	b, err := d.MarshalCanonical()
	if err != nil {
		t.Fatalf("canon: %v", err)
	}
	return b
}
func seedDesk(t *testing.T, s *Store, n string) int64 {
	t.Helper()
	d := &domain.Desk{Name: n, CreatedAt: testClock}
	if err := newDeskStore(s.db).Create(context.Background(), d); err != nil {
		t.Fatalf("seed desk: %v", err)
	}
	return d.ID
}

// TestWorkflowStore_SaveVersionIsPublishing pins S3 at the store boundary: one
// save creates the NEXT immutable version, keeps every earlier one, moves the
// current pointer, and records the on-finish setting and the saver.
func TestWorkflowStore_SaveVersionIsPublishing(t *testing.T) {
	s := newTestDB(t)
	ctx := context.Background()
	c := seedCategory(t, s, "cat-save")
	desk := seedDeskWithMemberNamed(t, s, seedUserRaw(t, s, "Pub Agent", "pub@tkt.test", "agent"), "DeskPub")
	editor := seedUserRole(t, s, "Editor", "editor@tkt.test", true, domain.RoleAdmin)
	ws := newWorkflowStore(s.db)
	claim := mustCanon(t, domain.WorkflowDefinition{{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: desk, Strategy: domain.StrategyClaim}}})

	// Nothing saved yet: the builder reads an empty definition at version 0.
	if current, err := ws.GetCurrentVersion(ctx, c); err != nil || current != nil {
		t.Fatalf("no saved version = %+v, %v; want (nil, nil)", current, err)
	}
	versionNo, issues, err := ws.SaveVersion(ctx, c, claim, domain.OnFinishResolve, 0, &editor)
	if err != nil || len(issues) != 0 || versionNo != 1 {
		t.Fatalf("first save = version %d issues %+v err %v", versionNo, issues, err)
	}
	current, err := ws.GetCurrentVersion(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if current.VersionNo != 1 || current.OnFinish != domain.OnFinishResolve {
		t.Fatalf("saved version = number %d on-finish %q", current.VersionNo, current.OnFinish)
	}
	if current.PublishedByUserID == nil || *current.PublishedByUserID != editor || current.PublishedByName != "Editor" || current.PublishedAt.IsZero() {
		t.Fatalf("saved version attribution = %+v", current)
	}
	firstID := current.VersionID

	// A second save keeps the first version and creates the next one.
	second := mustCanon(t, domain.WorkflowDefinition{personStep("do")})
	versionNo, issues, err = ws.SaveVersion(ctx, c, second, domain.OnFinishClose, 1, &editor)
	if err != nil || len(issues) != 0 || versionNo != 2 {
		t.Fatalf("second save = version %d issues %+v err %v", versionNo, issues, err)
	}
	current, err = ws.GetCurrentVersion(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if current.VersionNo != 2 || current.OnFinish != domain.OnFinishClose || current.VersionID == firstID {
		t.Fatalf("current after second save = %+v", current)
	}
	var firstNo int
	var firstOnFinish string
	if err := s.db.QueryRow(`SELECT version_no, on_finish FROM workflow_versions WHERE id=?`, firstID).Scan(&firstNo, &firstOnFinish); err != nil {
		t.Fatal(err)
	}
	if firstNo != 1 || firstOnFinish != string(domain.OnFinishResolve) {
		t.Fatalf("the first version changed: number %d on-finish %q", firstNo, firstOnFinish)
	}
}

// TestWorkflowStore_SaveVersionStaleExpectationRefuses proves the guard: a save
// whose expected version is not the stored one writes NOTHING — no version, no
// pointer move — and reports the typed conflict.
func TestWorkflowStore_SaveVersionStaleExpectationRefuses(t *testing.T) {
	s := newTestDB(t)
	ctx := context.Background()
	c := seedCategory(t, s, "cat-stale")
	editor := seedUserRole(t, s, "Editor", "editor@tkt.test", true, domain.RoleAdmin)
	ws := newWorkflowStore(s.db)
	first := mustCanon(t, domain.WorkflowDefinition{personStep("one")})
	if _, issues, err := ws.SaveVersion(ctx, c, first, domain.OnFinishLeaveOpen, 0, &editor); err != nil || len(issues) != 0 {
		t.Fatalf("first save: %+v %v", issues, err)
	}
	stale := mustCanon(t, domain.WorkflowDefinition{personStep("stale tab")})
	versionNo, issues, err := ws.SaveVersion(ctx, c, stale, domain.OnFinishResolve, 0, &editor)
	if !errors.Is(err, application.ErrVersionConflict) {
		t.Fatalf("stale save err = %v, want ErrVersionConflict", err)
	}
	if versionNo != 0 || issues != nil {
		t.Fatalf("stale save reported version %d issues %+v", versionNo, issues)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM workflow_versions WHERE category_id=?`, c); n != 1 {
		t.Fatalf("version count after refused save = %d, want 1", n)
	}
	current, err := ws.GetCurrentVersion(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if current.VersionNo != 1 || current.OnFinish != domain.OnFinishLeaveOpen {
		t.Fatalf("refused save changed the current version: %+v", current)
	}
	if steps, _ := current.Workflow.MarshalCanonical(); string(steps) != string(first) {
		t.Fatalf("refused save changed the stored steps: %s", steps)
	}
}

// TestWorkflowStore_SaveVersionRefusesInvalidDefinition proves every finding
// blocks the save (S7): shape problems and desk facts alike, with zero writes.
func TestWorkflowStore_SaveVersionRefusesInvalidDefinition(t *testing.T) {
	s := newTestDB(t)
	ctx := context.Background()
	c := seedCategory(t, s, "cat-invalid")
	editor := seedUserRole(t, s, "Editor", "editor@tkt.test", true, domain.RoleAdmin)
	desk := seedDesk(t, s, "Empty")
	ws := newWorkflowStore(s.db)
	for _, tc := range []struct {
		name  string
		steps []byte
		key   string
	}{
		{"empty definition", []byte(`[]`), "error.workflow_min_steps"},
		{"unknown step type", []byte(`[{"type":"manual_task"}]`), "error.workflow.unknown_step_type"},
		{"missing desk", mustCanon(t, domain.WorkflowDefinition{{Type: domain.StepAssignToDesk,
			AssignToDesk: &domain.AssignToDeskStep{DeskID: 999999, Strategy: domain.StrategyClaim}}}), "error.workflow.choose_desk"},
		{"desk without members", mustCanon(t, domain.WorkflowDefinition{{Type: domain.StepAssignToDesk,
			AssignToDesk: &domain.AssignToDeskStep{DeskID: desk, Strategy: domain.StrategyClaim}}}), "error.workflow.no_members"},
		{"form with nothing to ask", mustCanon(t, domain.WorkflowDefinition{{Type: domain.StepForm,
			Form: &domain.FormStep{Actor: domain.FormActorRequester}}}), "error.workflow.form_empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			versionNo, issues, err := ws.SaveVersion(ctx, c, tc.steps, domain.OnFinishLeaveOpen, 0, &editor)
			if err != nil {
				t.Fatalf("save: %v", err)
			}
			if versionNo != 0 || len(issues) == 0 || issues[0].Key != tc.key {
				t.Fatalf("save = version %d issues %+v, want a %q issue", versionNo, issues, tc.key)
			}
			assertNoWorkflowVersion(t, s, c)
		})
	}
}

// TestWorkflowStore_Summaries pins the facts each row reports now that saving is
// publishing: a category with no version, one with a version, and one whose desk
// was emptied AFTER a healthy save (the only way to reach the state the badge
// must state).
func TestWorkflowStore_Summaries(t *testing.T) {
	s := newTestDB(t)
	ctx := context.Background()
	cNone := seedCategory(t, s, "none")
	cSaved := seedCategory(t, s, "saved")
	desk := seedDeskWithMemberNamed(t, s, seedUserRaw(t, s, "Sum Agent", "sum@tkt.test", "agent"), "DeskS")
	ws := s.WorkflowStore()
	seedSaved(t, s, cSaved, domain.WorkflowDefinition{{Type: domain.StepAssignToDesk,
		AssignToDesk: &domain.AssignToDeskStep{DeskID: desk, Strategy: domain.StrategyClaim}}}, domain.OnFinishLeaveOpen)
	sums, err := ws.ListSummaries(ctx)
	if err != nil {
		t.Fatalf("summaries: %v", err)
	}
	m := map[int64]application.WorkflowSummary{}
	for _, v := range sums {
		m[v.CategoryID] = v
	}
	if got := m[cNone]; got.Version != 0 || !got.CannotRun.Empty() {
		t.Fatalf("not configured: %+v", got)
	}
	if got := m[cSaved]; got.Version != 1 || !got.CannotRun.Empty() {
		t.Fatalf("saved and runnable: %+v", got)
	}

	// A saved version whose desk loses its last member must say why it cannot
	// run: the save was valid, the world changed after it.
	if _, err := s.db.Exec(`DELETE FROM desk_members WHERE desk_id=?`, desk); err != nil {
		t.Fatalf("empty the desk: %v", err)
	}
	sums, err = ws.ListSummaries(ctx)
	if err != nil {
		t.Fatalf("summaries: %v", err)
	}
	for _, v := range sums {
		if v.CategoryID == cSaved && v.CannotRun.Empty() {
			t.Fatalf("a saved category whose desk has no member must say why it cannot run: %+v", v)
		}
	}

	avail, err := ws.ListAvailableCategories(ctx)
	if err != nil {
		t.Fatalf("available: %v", err)
	}
	ids := map[int64]bool{}
	for _, c := range avail {
		ids[c.ID] = true
	}
	if ids[cNone] || !ids[cSaved] {
		t.Fatalf("available %v", ids)
	}
}

// TestWorkflowStore_SummariesCountsOpenTickets pins what "Open" means: not closed
// and not cancelled. Resolved COUNTS, because an unconfirmed resolution is still
// work somebody owes. Nothing else in the app reported this number, so the row
// could say a category was broken without saying whether anything was waiting.
func TestWorkflowStore_SummariesCountsOpenTickets(t *testing.T) {
	s := newTestDB(t)
	c := seedCategory(t, s, "opens")
	other := seedCategory(t, s, "quiet")
	ws := s.WorkflowStore()
	insert := `INSERT INTO tickets (number,title,description,requester_name,requester_email,category_id,priority,state,created_at,updated_at,workflow_version_id)
	                     VALUES (?, 't', '', 'r', 'e', ?, 'medium', ?, '2026-08-06T10:00:00Z', '2026-08-06T10:00:00Z', NULL)`
	for i, st := range []string{"new", "in_progress", "resolved", "closed", "cancelled"} {
		if _, err := s.db.Exec(insert, i+1, c, st); err != nil {
			t.Fatalf("insert %s: %v", st, err)
		}
	}
	sums, err := ws.ListSummaries(context.Background())
	if err != nil {
		t.Fatalf("summaries: %v", err)
	}
	seen := map[int64]int{}
	for _, v := range sums {
		seen[v.CategoryID] = v.OpenTickets
	}
	if seen[c] != 3 {
		t.Fatalf("open tickets = %d, want 3 (new, in_progress, resolved)", seen[c])
	}
	if _, ok := seen[other]; !ok {
		t.Fatal("a category with no tickets must still appear, reporting 0")
	}
	if seen[other] != 0 {
		t.Fatalf("a category with no tickets must report 0, got %d", seen[other])
	}
}

func TestWorkflowStore_CascadeNullPin(t *testing.T) {
	s := newTestDB(t)
	c := seedCategory(t, s, "cascade")
	desk := seedDeskWithMemberNamed(t, s, seedUserRaw(t, s, "Cascade Agent", "cascade@tkt.test", "agent"), "DeskC")
	def := mustCanon(t, domain.WorkflowDefinition{{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: desk, Strategy: domain.StrategyClaim}}})
	// The saver requires a runnable desk: a desk with no member cannot be saved,
	// so this fixture staffs it and then removes the member, proving the cascade
	// on a real save.
	publishFixture(t, s, c, def)
	var vid int64
	s.db.QueryRow(`SELECT current_version_id FROM category_workflows WHERE category_id=?`, c).Scan(&vid)
	s.db.ExecContext(context.Background(), `INSERT INTO tickets (number,title,description,requester_name,requester_email,category_id,priority,state,created_at,updated_at,workflow_version_id) VALUES (1,'t','', 'r','e',?,'medium','new','2026-08-06T10:00:00Z','2026-08-06T10:00:00Z',NULL)`, c)
	s.db.ExecContext(context.Background(), `INSERT INTO tickets (number,title,description,requester_name,requester_email,category_id,priority,state,created_at,updated_at,workflow_version_id) VALUES (2,'t2','', 'r','e',?,'medium','new','2026-08-06T10:00:00Z','2026-08-06T10:00:00Z',?)`, c, vid)
	if _, err := s.db.ExecContext(context.Background(), `INSERT INTO tickets (number,title,description,requester_name,requester_email,category_id,priority,state,created_at,updated_at,workflow_version_id) VALUES (3,'t3','', 'r','e',?,'medium','new','2026-08-06T10:00:00Z','2026-08-06T10:00:00Z',99999)`, c); err == nil {
		t.Fatal("bad pin must fail")
	}
	if _, err := s.db.ExecContext(context.Background(), `DELETE FROM categories WHERE id=?`, c); err == nil {
		t.Fatal("delete with tickets must fail")
	}
	s.db.ExecContext(context.Background(), `DELETE FROM tickets WHERE category_id=?`, c)
	if _, err := s.db.ExecContext(context.Background(), `DELETE FROM categories WHERE id=?`, c); err != nil {
		t.Fatal(err)
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM category_workflows WHERE category_id=?`, c).Scan(&n)
	if n != 0 {
		t.Fatalf("cw %d", n)
	}
	s.db.QueryRow(`SELECT COUNT(*) FROM workflow_versions WHERE category_id=?`, c).Scan(&n)
	if n != 0 {
		t.Fatalf("wv %d", n)
	}
	c2 := seedCategory(t, s, "cascade2")
	publishFixture(t, s, c2, def)
	s.db.ExecContext(context.Background(), `DELETE FROM categories WHERE id=?`, c2)
	s.db.QueryRow(`SELECT COUNT(*) FROM category_workflows WHERE category_id=?`, c2).Scan(&n)
	if n != 0 {
		t.Fatalf("cw2 %d", n)
	}
}
