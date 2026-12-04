package httpadapter

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// PR9 task 9.1 RED contract — ticket HTTP runtime + published-only options.
//
// Every test named TestTicketWorkflowRuntime_* drives the mux as a browser over
// HTTP and is RED on the current tree: the published-only create filter, the
// honest /workflow/steps/{position}/complete route, and the Pending Actions
// card are absent, so these assertions fail with a 404 or a missing-control
// behavior mismatch rather than a compile error. Nothing here references a
// production symbol that does not exist yet.

// mustHaveCompletionRoute proves the completion route is REGISTERED (not a
// 404) and answered with the design status. Until PR9 lands the route is
// unregistered, so reporting 404 is the exact RED signal: absent handler, not
// a compile error and not a wrong-status branch.
func mustHaveCompletionRoute(t *testing.T, rec *httptest.ResponseRecorder, want int, what string) {
	t.Helper()
	// An unregistered PR9 route surfaces as 404 (no path) or 405 (path matched by
	// a different-method pattern, e.g. the GET ticket-detail wildcard) on the
	// current tree. Either way the completion handler is absent: report it as the
	// RED signal rather than a wrong-status branch.
	if rec.Code == http.StatusNotFound || rec.Code == http.StatusMethodNotAllowed {
		t.Errorf("%s: completion route is NOT registered (%d) — PR9 handler absent (got %d, want %d)", what, rec.Code, rec.Code, want)
		return
	}
	if rec.Code != want {
		t.Errorf("%s: status = %d, want %d", what, rec.Code, want)
	}
}

// TestTicketWorkflowRuntime_CreateOptionsPublishedOnly proves GET /tickets/new
// filters category options through the ONE requester-safe rule
// (offerRunnableCategories over WorkflowService.ListRequesterSummaries): an
// existing category without a published workflow is absent for the acting role
// while a published category remains listable. RED: collectOptions lists every
// category, so the unpublished option leaks.
func TestTicketWorkflowRuntime_CreateOptionsPublishedOnly(t *testing.T) {
	h := newHarness(t)
	noWf, err := h.categories.Create(t.Context(), "UnpublishedCat")
	if err != nil {
		t.Fatalf("create unpublished category: %v", err)
	}

	rec := h.get(t, "/tickets/new", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	// Match on the option VALUE (category option elements can carry template
	// whitespace before the closing >), which is unambiguous to the category id.
	publishedValue := `value="` + strconv.FormatInt(h.bugCategory.ID, 10) + `"`
	if !strings.Contains(body, publishedValue) {
		t.Errorf("published category option must remain listable, missing %q", publishedValue)
	}
	unpublishedValue := `value="` + strconv.FormatInt(noWf.ID, 10) + `"`
	if strings.Contains(body, unpublishedValue) {
		t.Errorf("unpublished category must be filtered out of create options, found %q", unpublishedValue)
	}
}

// TestTicketWorkflowRuntime_CreateUnavailableCategory422Exact locks the exact
// 422 category contract for POST /tickets with an unavailable category and
// proves no ticket/audit/run rows are written. This assertion already holds
// from the workflow-aware create path; it pins the message for PR9.
func TestTicketWorkflowRuntime_CreateUnavailableCategory422Exact(t *testing.T) {
	h := newHarness(t)
	noWf, err := h.categories.Create(t.Context(), "NoWorkflow")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	form := ticketForm(func(f url.Values) { f.Set("category_id", strconv.FormatInt(noWf.ID, 10)) })
	rec := h.postForm(t, "/tickets", form, false)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), domain.ErrMsgCategoryWorkflowUnavailable) {
		t.Errorf("re-render must carry %q, got: %s", domain.ErrMsgCategoryWorkflowUnavailable, rec.Body.String())
	}
	db := h.rawDB(t)
	if n := scanOneInt(t, db, "SELECT COUNT(*) FROM tickets"); n != 0 {
		t.Errorf("tickets rows = %d, want 0", n)
	}
	if n := scanOneInt(t, db, "SELECT COUNT(*) FROM ticket_workflow_runs"); n != 0 {
		t.Errorf("ticket_workflow_runs rows = %d, want 0", n)
	}
}

// TestTicketWorkflowRuntime_CompletionPositionConflict422 proves the ONLY
// completion route POST /tickets/{id}/workflow/steps/{position}/complete maps
// stale/missing/non-positive/mismatched one-based positions to a typed
// ErrWorkflowPositionConflict → 422 with no writes. RED: the route is not
// registered yet, so every sub-case 404s.
func TestTicketWorkflowRuntime_CompletionPositionConflict422(t *testing.T) {
	h := newHarness(t)
	// Bugs has a published person-step run: active at cursor 0, one step.
	tkt := h.seedTicket(t, "position conflict", nil)
	id := strconv.FormatInt(tkt.ID, 10)

	cases := []struct {
		name string
		pos  string
	}{
		{"nonpositive position", "0"},            // one-based; 0 is not a valid position
		{"mismatched later position", "2"},       // beyond the single pinned step
		{"missing (out-of-range) position", "9"}, // a step that does not exist
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := h.postForm(t, "/tickets/"+id+"/workflow/steps/"+tc.pos+"/complete", url.Values{}, false)
			mustHaveCompletionRoute(t, rec, http.StatusUnprocessableEntity, tc.name)
		})
	}
}

// TestTicketWorkflowRuntime_CompletionClaimHasNoCallerFields proves a claim
// completion posts no assignee or reason; the authenticated actor is the sole
// claimant for the pinned step.
func TestTicketWorkflowRuntime_CompletionClaimHasNoCallerFields(t *testing.T) {
	h := newHarness(t)
	desk, err := h.desks.Create(t.Context(), *h.admin, "Network")
	if err != nil {
		t.Fatalf("create desk: %v", err)
	}
	cat, err := h.categories.Create(t.Context(), "Claims")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.publishWorkflow(t, cat.ID, domain.WorkflowDefinition{{
		Type:         domain.StepAssignToDesk,
		AssignToDesk: &domain.AssignToDeskStep{DeskID: desk.ID, Strategy: domain.StrategyClaim},
	}})
	tkt := h.seedTicket(t, "claim me", func(in *application.CreateTicketInput) { in.CategoryID = cat.ID })
	id := strconv.FormatInt(tkt.ID, 10)

	// The actor (harness admin) must be a positioned claimant: add them as a
	// member of the claim desk so the persisted actor predicate passes.
	h.staff(t, desk.ID)
	rec := h.postForm(t, "/tickets/"+id+"/workflow/steps/1/complete", url.Values{}, false)
	mustHaveCompletionRoute(t, rec, http.StatusOK, "claim posts no caller fields")
}

// TestTicketWorkflowRuntime_CompletionFormPositionalAnswers proves a requester
// form completion posts raw answer_<zeroPosition> values decoded against the
// pinned field definitions; unknown/duplicate/extra/ambiguous positions are
// rejected before any write. RED: no completion route exists, so the valid form
// submission 404s.
func TestTicketWorkflowRuntime_CompletionFormPositionalAnswers(t *testing.T) {
	h := newHarness(t)
	cat, err := h.categories.Create(t.Context(), "Forms")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	fdef := domain.WorkflowDefinition{{
		Type: domain.StepForm,
		Form: &domain.FormStep{
			Actor:  domain.FormActorRequester,
			Fields: []domain.FormField{{Key: "host", Label: "Host", Kind: domain.FieldShortText, Required: true}},
		},
	}}
	h.publishWorkflow(t, cat.ID, fdef)
	tkt := h.seedTicket(t, "form ticket", func(in *application.CreateTicketInput) { in.CategoryID = cat.ID })
	id := strconv.FormatInt(tkt.ID, 10)

	// Zero-based answer position 0 carries the raw submitted value.
	rec := h.postForm(t, "/tickets/"+id+"/workflow/steps/1/complete", url.Values{"answer_0": {"api-01"}}, false)
	mustHaveCompletionRoute(t, rec, http.StatusOK, "requester form completes with answer_0")

	// Unknown/extra answer positions must be a plain 422 before any write.
	bad := h.postForm(t, "/tickets/"+id+"/workflow/steps/1/complete", url.Values{"answer_5": {"x"}}, false)
	mustHaveCompletionRoute(t, bad, http.StatusUnprocessableEntity, "unknown position rejected before write")
}

// TestTicketWorkflowRuntime_CompletionPersonStepNoMetadata proves a person step
// with no fields posts no completion metadata (no answers, no assignee) — the
// current assignee simply marks the step done. RED: no route, so it 404s.
func TestTicketWorkflowRuntime_CompletionPersonStepNoMetadata(t *testing.T) {
	h := newHarness(t)
	// Bugs is simplePersonStepDef: a person step is the pinned current step. The
	// actor must be the current assignee to complete it (persisted actor
	// predicate); seed the ticket assigned to the harness admin through the
	// audited Assign service path (Amendment 2: creation is unassigned-only).
	adminID := h.admin.ID
	tkt := h.seedTicket(t, "person step", nil)
	h.assignTicket(t, tkt.ID, adminID)
	id := strconv.FormatInt(tkt.ID, 10)

	// Empty form: a field-less person step intentionally posts no metadata.
	rec := h.postForm(t, "/tickets/"+id+"/workflow/steps/1/complete", url.Values{}, false)
	mustHaveCompletionRoute(t, rec, http.StatusOK, "a field-less person step posts no metadata")

	// A forged answer must never be accepted as metadata of a field-less step.
	forged := h.postForm(t, "/tickets/"+id+"/workflow/steps/1/complete", url.Values{"answer_0": {"nope"}}, false)
	mustHaveCompletionRoute(t, forged, http.StatusUnprocessableEntity, "a field-less person step ignores forged metadata")
}

// TestCompleteWorkflow_CarriesNoSaveFeedback pins issue #234's placement rule
// for the ticket-detail completion path (the step completion and the
// sidebar claim): the response re-renders #ticket-detail in place, so the
// re-rendered fragment is the confirmation and the response must carry neither
// the HTMX save-feedback header nor the native in-response toast. Each case
// also asserts the completed step in place, so the test fails if the
// completion is dropped rather than only if the toast disappears.
func TestCompleteWorkflow_CarriesNoSaveFeedback(t *testing.T) {
	seedCompletable := func(t *testing.T, h *harness) string {
		t.Helper()
		ticket := h.seedTicket(t, "completion feedback", nil)
		h.assignTicket(t, ticket.ID, h.admin.ID)
		return "/tickets/" + strconv.FormatInt(ticket.ID, 10) + "/workflow/steps/1/complete"
	}

	t.Run("HTMX 200 renders the completed detail without the feedback header", func(t *testing.T) {
		h := newHarness(t)
		path := seedCompletable(t, h)

		completion := h.postForm(t, path, url.Values{}, true)
		mustHaveCompletionRoute(t, completion, http.StatusOK, "HTMX completion")
		if got := completion.Header().Get("X-Save-Feedback"); got != "" {
			t.Errorf("completion must not carry the save-feedback header, got %q", got)
		}
		assertCompletedInPlace(t, completion.Body.String())
	})

	t.Run("native 200 renders the completed detail without a toast", func(t *testing.T) {
		h := newHarness(t)
		path := seedCompletable(t, h)

		completion := h.postForm(t, path, url.Values{}, false)
		mustHaveCompletionRoute(t, completion, http.StatusOK, "native completion")
		if strings.Contains(completion.Body.String(), `data-feedback-message="Saved"`) {
			t.Errorf("native completion must not render a save-feedback toast, got: %.500s", completion.Body.String())
		}
		if got := completion.Header().Get("Set-Cookie"); strings.Contains(got, saveFeedbackCookie+"=") {
			t.Errorf("native completion must not issue a feedback cookie, got %q", got)
		}
		assertCompletedInPlace(t, completion.Body.String())

		// The native 200 must not leave a flash a later unrelated GET inherits.
		unrelated := h.get(t, "/tickets", false)
		if unrelated.Code != http.StatusOK {
			t.Fatalf("unrelated GET status = %d, want 200", unrelated.Code)
		}
		if strings.Contains(unrelated.Body.String(), `data-feedback-message="Saved"`) {
			t.Errorf("unrelated GET must not inherit completion feedback, got: %.500s", unrelated.Body.String())
		}
	})
}

// assertCompletedInPlace proves the completed step is visible in the
// re-rendered detail: the checklist stays in place as the read-only summary of
// the finished run (T7, S8) with no control left on it, and the timeline
// carries the completion entry.
func assertCompletedInPlace(t *testing.T, body string) {
	t.Helper()
	if !strings.Contains(body, `id="workflow-pending"`) {
		t.Errorf("completed response must keep the steps summary in place, got: %.500s", body)
	}
	if !strings.Contains(body, "workflow-pending-finished") {
		t.Errorf("completed response must render the finished steps summary, got: %.500s", body)
	}
	if strings.Contains(body, `/workflow/steps/`) {
		t.Errorf("the finished summary must carry no completion control, got: %.700s", body)
	}
	if !strings.Contains(body, "submitted work details") {
		t.Errorf("completed response must show the completion entry in place, got: %.500s", body)
	}
}

// TestTicketWorkflowRuntime_ChecklistLeavesTimelineForActiveRun proves an
// active run renders the step checklist as its own Steps card above Activity
// when the persisted actor predicate passes (issue #438, S9): the reader-facing
// step name, the honest "N of M done" count, the thin progress bar, and the
// current step's control. The single "Current task" card is gone.
func TestTicketWorkflowRuntime_ChecklistInsideTimelineForActiveRun(t *testing.T) {
	h := newHarness(t)
	tkt := h.seedTicket(t, "active run", nil)
	h.assignTicket(t, tkt.ID, h.admin.ID)
	id := strconv.FormatInt(tkt.ID, 10)

	rec := h.get(t, "/tickets/"+id, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	timeline := strings.Index(body, `<div id="timeline">`)
	checklist := strings.Index(body, `id="workflow-pending"`)
	if timeline < 0 || checklist < 0 {
		t.Fatalf("active run must render its Steps card and its Activity: %.400s", body)
	}
	// Issue #438, S9: Steps left Activity. It renders before the feed and never
	// inside it.
	if checklist > timeline {
		t.Errorf("step checklist must render above Activity: %.500s", body)
	}
	if strings.Contains(body[timeline:], `id="workflow-pending"`) {
		t.Errorf("step checklist must leave Activity: %.500s", body)
	}
	for _, want := range []string{
		`class="timeline-entry workflow-pending workflow-pending-action"`,
		`<h3 id="workflow-steps-title">Steps</h3>`,
		`<span class="workflow-checklist-count">0 of 1 done</span>`,
		`role="progressbar" aria-valuemin="0" aria-valuemax="1" aria-valuenow="0"`,
		`style="width:0%"`,
		`class="workflow-checklist-step is-current"`,
		`class="workflow-checklist-name">handle</span>`,
		`action="/tickets/` + id + `/workflow/steps/1/complete"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("checklist missing %q: %.700s", want, body)
		}
	}
	if strings.Contains(body, "Current task") {
		t.Errorf("the single Current task card must be replaced by the checklist: %.500s", body)
	}
	// Amendment 2 (WB.5): ordered-list numbering stays out of the ticket
	// surface; the checklist is an unnumbered list.
	if strings.Contains(body, "workflow-pending-list") || strings.Contains(body, `<ol`) {
		t.Errorf("pending timeline item must NOT use ordered-list numbering: %.500s", body)
	}
}

// TestTicketWorkflowRuntime_ChecklistDoneCurrentAndPendingRows triangulates the
// checklist over a multi-step run: a done row attributes the human completion
// (name and timestamp) from the sealed step index, the current row carries its
// control, and the pending rows use the two honest labels. It also locks the
// no-leakage contract on the new surface.
func TestTicketWorkflowRuntime_ChecklistDoneCurrentAndPendingRows(t *testing.T) {
	h := newHarness(t)
	cat, err := h.categories.Create(t.Context(), "ChecklistProgress")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	// The checklist renders the AUTHORED steps: the ending is a version setting
	// (S5), not a step, so it has no row.
	h.saveWorkflow(t, cat.ID, domain.WorkflowDefinition{
		personStep("Do the work"),
		personStep("Call the requester"),
		personStep("File the report"),
	}, domain.OnFinishResolve)
	tkt := h.seedTicket(t, "checklist progress", func(in *application.CreateTicketInput) { in.CategoryID = cat.ID })
	h.assignTicket(t, tkt.ID, h.admin.ID)
	id := strconv.FormatInt(tkt.ID, 10)

	body := h.get(t, "/tickets/"+id, false).Body.String()
	for _, want := range []string{
		`<span class="workflow-checklist-count">0 of 3 done</span>`,
		`aria-valuenow="0"`,
		`<span class="workflow-checklist-name">Do the work</span>`,
		`<span class="workflow-checklist-name">Call the requester</span>`,
		`<span class="workflow-checklist-name">File the report</span>`,
		`>Waiting on the step before it</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("fresh checklist missing %q: %.800s", want, body)
		}
	}

	rec := h.postForm(t, "/tickets/"+id+"/workflow/steps/1/complete", url.Values{}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("complete step 1 = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body = rec.Body.String()
	for _, want := range []string{
		`<span class="workflow-checklist-count">1 of 3 done</span>`,
		`aria-valuenow="1"`,
		`class="workflow-checklist-step is-done"`,
		`<span class="workflow-checklist-glyph" aria-hidden="true">✓</span>`,
		`class="workflow-checklist-meta">Admin · <time`,
		`class="workflow-checklist-step is-current"`,
		`<span class="workflow-checklist-name">Call the requester</span>`,
		`action="/tickets/` + id + `/workflow/steps/2/complete"`,
		`class="workflow-checklist-step is-next"`,
		`>Waiting on the step before it</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("post-completion checklist missing %q: %.900s", want, body)
		}
	}
	for _, leak := range []string{"Workflow v", "workflow_version", "version browser", "current_step"} {
		if strings.Contains(body, leak) {
			t.Errorf("checklist must not expose internal workflow %q: %.500s", leak, body)
		}
	}
	if text := stripTags(body); strings.Contains(text, "workflow") {
		t.Errorf("checklist copy must not contain workflow terminology: %s", text)
	}
}

// TestTicketWorkflowRuntime_ChecklistAutomaticCompletionOmitsActor triangulates
// the automatic sentinel: a system-completed step renders "Completed
// automatically" and its timestamp, never the internal actor word.
func TestTicketWorkflowRuntime_ChecklistAutomaticCompletionOmitsActor(t *testing.T) {
	h := newHarness(t)
	desk, err := h.desks.Create(t.Context(), *h.admin, "Network")
	if err != nil {
		t.Fatalf("create desk: %v", err)
	}
	h.staff(t, desk.ID)
	cat, err := h.categories.Create(t.Context(), "ChecklistAutomatic")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.publishWorkflow(t, cat.ID, domain.WorkflowDefinition{
		{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: desk.ID, Strategy: domain.StrategyLeastLoaded}},
		personStep("Handle the ticket"),
	})
	tkt := h.seedTicket(t, "checklist automatic", func(in *application.CreateTicketInput) { in.CategoryID = cat.ID })

	body := h.get(t, "/tickets/"+strconv.FormatInt(tkt.ID, 10), false).Body.String()
	for _, want := range []string{
		`<span class="workflow-checklist-count">1 of 2 done</span>`,
		`<span class="workflow-checklist-name">The least busy member of Network is assigned</span>`,
		`class="workflow-checklist-meta">Completed automatically · <time`,
		`<span class="workflow-checklist-name">Handle the ticket</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("automatic checklist missing %q: %.800s", want, body)
		}
	}
	if text := stripTags(body); strings.Contains(text, "workflow") {
		t.Errorf("automatic checklist copy must not contain workflow terminology: %s", text)
	}
}

// TestTicketWorkflowRuntime_PersonStepShowsItsInstructions locks L48 item 1
// (S4): a person step's instructions ARE the task, so the Steps card names the
// step by them (first line, trimmed) even when the step also asks for fields,
// and the form that asks for those fields shows the whole text above them. The
// canned "answers the form" label survives only for a step with no
// instructions. It covers the requester's view, the assignee's view and the
// finished summary.
func TestTicketWorkflowRuntime_PersonStepShowsItsInstructions(t *testing.T) {
	h := newHarness(t)
	cat, err := h.categories.Create(t.Context(), "InstructionsOnTheTicket")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	// Two person steps, each with instructions AND a field: the case the canned
	// label used to hide.
	h.saveWorkflow(t, cat.ID, domain.WorkflowDefinition{
		{Type: domain.StepForm, Form: &domain.FormStep{
			Actor:        domain.FormActorRequester,
			Instructions: "Upload the signed contract\nand the annex",
			Fields:       []domain.FormField{{Key: "contract", Label: "Contract file", Kind: domain.FieldShortText, Required: true}},
		}},
		{Type: domain.StepForm, Form: &domain.FormStep{
			Actor:        domain.FormActorAssignee,
			Instructions: "Verify the signature",
			Fields:       []domain.FormField{{Key: "notes", Label: "Notes", Kind: domain.FieldLongText}},
		}},
	}, domain.OnFinishResolve)

	// The harness admin creates the ticket, so they are its requester: the first
	// step is theirs and its form renders for them.
	tkt := h.seedTicket(t, "instructions on the ticket", func(in *application.CreateTicketInput) { in.CategoryID = cat.ID })
	path := "/tickets/" + itoa(tkt.ID)

	requester := h.get(t, path, false).Body.String()
	for _, want := range []string{
		`<span class="workflow-checklist-name">Upload the signed contract</span>`,
		`<p class="workflow-pending-instructions">Upload the signed contract
and the annex</p>`,
		`<label for="answer_0">Contract file</label>`,
		`<span class="workflow-checklist-name">Verify the signature</span>`,
	} {
		if !strings.Contains(requester, want) {
			t.Errorf("requester view missing %q: %.900s", want, requester)
		}
	}
	for _, canned := range []string{"The requester answers the form", "The agent answers the form"} {
		if strings.Contains(requester, canned) {
			t.Errorf("a step with instructions must not read the canned %q: %.600s", canned, requester)
		}
	}
	if strings.Index(requester, "workflow-pending-instructions") > strings.Index(requester, `for="answer_0"`) {
		t.Error("the instructions must render ABOVE the fields they introduce")
	}

	// The requester answers, then the run asks the assignee: the same naming and
	// the same instructions above that step's field.
	if rec := h.postForm(t, path+"/workflow/steps/1/complete", url.Values{"answer_0": {"signed.pdf"}}, false); rec.Code != http.StatusOK {
		t.Fatalf("requester completion = %d, want 200 (body %.400s)", rec.Code, rec.Body.String())
	}
	assignee := h.createUser(t, "Step Owner", "step-owner@tkt.test", "s3cret-pass-12")
	h.assignTicket(t, tkt.ID, assignee.ID)
	assigneeView := h.getAs(t, path, h.sessionFor(t, assignee.ID)).Body.String()
	for _, want := range []string{
		`<span class="workflow-checklist-name">Verify the signature</span>`,
		`<p class="workflow-pending-instructions">Verify the signature</p>`,
		`<label for="answer_0">Notes</label>`,
	} {
		if !strings.Contains(assigneeView, want) {
			t.Errorf("assignee view missing %q: %.900s", want, assigneeView)
		}
	}
	for _, canned := range []string{"The requester answers the form", "The agent answers the form"} {
		if strings.Contains(assigneeView, canned) {
			t.Errorf("the assignee's step must not read the canned %q: %.600s", canned, assigneeView)
		}
	}

	// The last step ends the run: the finished summary keeps the same names, so
	// the record on the ticket still says what each step was called.
	if rec := h.postFormAs(t, path+"/workflow/steps/2/complete", url.Values{"answer_0": {"looks right"}}, h.sessionFor(t, assignee.ID)); rec.Code != http.StatusOK {
		t.Fatalf("assignee completion = %d, want 200 (body %.400s)", rec.Code, rec.Body.String())
	}
	finished := h.get(t, path, false).Body.String()
	if !strings.Contains(finished, "workflow-pending-finished") {
		t.Fatalf("the finished run must keep its summary: %.600s", finished)
	}
	for _, want := range []string{
		`<span class="workflow-checklist-name">Upload the signed contract</span>`,
		`<span class="workflow-checklist-name">Verify the signature</span>`,
	} {
		if !strings.Contains(finished, want) {
			t.Errorf("finished summary missing %q: %.900s", want, finished)
		}
	}
}

// TestTicketWorkflowRuntime_LegacyUnpinnedReadableNoVersionExposure proves an
// unpinned legacy ticket (no run, no pin) stays readable, renders no Pending
// Actions card, and exposes no internal workflow version/pin/technical cursor
// or version browser to the requester. This guard holds today; it locks PR9's
// no-leakage contract.
func TestTicketWorkflowRuntime_LegacyUnpinnedReadableNoVersionExposure(t *testing.T) {
	h := newHarness(t)
	legacy := &domain.Ticket{
		Title:           "Legacy unpinned",
		Description:     "Created before workflow support",
		RequesterName:   h.admin.Name,
		RequesterEmail:  h.admin.Email,
		RequesterUserID: &h.admin.ID,
		CategoryID:      h.bugCategory.ID,
		Priority:        domain.PriorityMedium,
		State:           domain.StateNew,
		CreatedAt:       fixedNow,
		UpdatedAt:       fixedNow,
	}
	if err := h.store.TicketStore().Create(t.Context(), legacy); err != nil {
		t.Fatalf("seed legacy unpinned ticket: %v", err)
	}
	pin, ok := scanOneNullableInt(t, h.rawDB(t), "SELECT workflow_version_id FROM tickets WHERE id=?", legacy.ID)
	if ok || pin != 0 {
		t.Fatalf("legacy fixture must be unpinned, got pin=(%d, %v)", pin, ok)
	}

	rec := h.get(t, "/tickets/"+strconv.FormatInt(legacy.ID, 10), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy unpinned ticket must stay readable, status = %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "Pending Actions") {
		t.Errorf("legacy ticket without a run must show no Pending Actions card: %.300s", body)
	}
	for _, leak := range []string{"Workflow v", "workflow_version", "version browser", "current_step"} {
		if strings.Contains(body, leak) {
			t.Errorf("detail must not expose internal workflow %q to the requester: %.300s", leak, body)
		}
	}
}

// pendingPersonStepFixture seeds a requester's ticket sitting on a person step
// with the given pinned instruction, assigned to the harness admin so the step
// is the admin's to complete.
func pendingPersonStepFixture(t *testing.T, h *harness, instruction string) (*domain.Ticket, *domain.User) {
	t.Helper()
	cat, err := h.categories.Create(t.Context(), "PendingPersonStep")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.publishWorkflow(t, cat.ID, domain.WorkflowDefinition{personStep(instruction)})
	requester := seedUserRole(t, h.store, "Pending Rita", "pending-rita@tkt.test", domain.RoleUser)
	tkt, err := h.tickets.Create(t.Context(), *requester, application.CreateTicketInput{
		Title: "pending person-step presentation", Description: "d", CategoryID: cat.ID, Priority: domain.PriorityMedium,
	})
	if err != nil {
		t.Fatalf("seed pending person-step ticket: %v", err)
	}
	h.assignTicket(t, tkt.ID, h.admin.ID)
	return tkt, requester
}

// TestWorkflowChecklist_Presentation locks the checklist contract (issue #245):
// each current row leads with the step's PINNED instruction verbatim and
// escaped, uses no ordered-list numbering, never renders the generic `Mark the
// current task as complete.` copy, offers no answer input on a field-less person
// step, and keeps GET rendering strictly read-only.
func TestWorkflowChecklist_Presentation(t *testing.T) {
	const pinnedInstruction = `Rack & stack <b>carefully</b> — check cables`
	const genericCopy = "Mark the current task as complete."

	t.Run("person step leads with its escaped pinned instruction", func(t *testing.T) {
		h := newHarness(t)
		tkt, _ := pendingPersonStepFixture(t, h, pinnedInstruction)

		before := auditCount(t, h, tkt.ID)
		rec := h.get(t, "/tickets/"+strconv.FormatInt(tkt.ID, 10), false)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()

		// The instruction leads VERBATIM and ESCAPED — markup stays literal — as
		// the current row's reader-facing name.
		if !strings.Contains(body, `<span class="workflow-checklist-name">Rack &amp; stack &lt;b&gt;carefully&lt;/b&gt; — check cables</span>`) {
			t.Errorf("current row must lead with the escaped pinned instruction: %.600s", body)
		}
		if strings.Contains(body, "<b>carefully</b>") {
			t.Errorf("pinned instruction must not render as raw HTML: %.600s", body)
		}

		// No ordered-list numbering in the pending card.
		if strings.Contains(body, `<ol`) || strings.Contains(body, "workflow-pending-list") {
			t.Errorf("pending card must not use ordered-list numbering: %.600s", body)
		}

		// The generic completion copy is gone from every ticket-facing page.
		if strings.Contains(body, genericCopy) {
			t.Errorf("generic copy %q must never render: %.600s", genericCopy, body)
		}

		// An instructions-only person step asks for nothing: the card renders the
		// role-gated submit control and NO answer inputs at all (S4: the person
		// step is one step type, and the legacy solution field is gone).
		if !strings.Contains(body, `>Complete</button>`) {
			t.Errorf("person pending card must render the submit control, got: %.600s", body)
		}
		for _, unwanted := range []string{`name="solution"`, `Solution (optional)`, `name="answer_0"`} {
			if strings.Contains(body, unwanted) {
				t.Errorf("instructions-only card must not render %q, got: %.600s", unwanted, body)
			}
		}

		// GET rendering is strictly read-only: no cursor movement, no new
		// audits, no solutions.
		if after := auditCount(t, h, tkt.ID); after != before {
			t.Errorf("GET appended audit rows: before=%d after=%d", before, after)
		}
		if cur := scanOneInt(t, h.rawDB(t), "SELECT current_step_index FROM ticket_workflow_runs WHERE ticket_id=?", tkt.ID); cur != 0 {
			t.Errorf("GET moved the run cursor to %d, want 0", cur)
		}
	})

	t.Run("no assignee sends each audience its own true copy", func(t *testing.T) {
		h := newHarness(t)
		cat, err := h.categories.Create(t.Context(), "PendingUnassigned")
		if err != nil {
			t.Fatalf("create category: %v", err)
		}
		h.publishWorkflow(t, cat.ID, domain.WorkflowDefinition{personStep("Rack & stack")})
		requester := seedUserRole(t, h.store, "Pending Nora", "pending-nora@tkt.test", domain.RoleUser)
		tkt, err := h.tickets.Create(t.Context(), *requester, application.CreateTicketInput{
			Title: "pending unassigned presentation", Description: "d", CategoryID: cat.ID, Priority: domain.PriorityMedium,
		})
		if err != nil {
			t.Fatalf("seed pending unassigned ticket: %v", err)
		}
		// Creation is unassigned-only and this workflow's first step is a person
		// step, so no step ever assigns anyone.
		sess := seedSession(t, h.store, requester.ID)

		// The requester (issue #334 S1) reads their own true state — the
		// request is received and queued — never the support-internal blocker
		// or its amber treatment.
		req := httptest.NewRequest(http.MethodGet, "/tickets/"+strconv.FormatInt(tkt.ID, 10), nil)
		req.Header.Set("Cookie", sessionCookie+"="+sess.ID)
		rec := httptest.NewRecorder()
		h.mw.Wrap(h.mux).ServeHTTP(rec, req)
		reqBody := rec.Body.String()

		if rec.Code != http.StatusOK {
			t.Fatalf("requester status = %d, want 200", rec.Code)
		}
		if !strings.Contains(reqBody, "Your request has been received and is queued for support.") {
			t.Errorf("requester checklist must state its own true state: %.600s", reqBody)
		}
		for _, internal := range []string{
			"Nobody is assigned yet.",
			"No one can complete this step until an agent is assigned to this ticket.",
			`class="workflow-checklist-meta workflow-checklist-meta-nobody"`,
			`class="workflow-checklist-blocked"`,
			"The assigned agent",
		} {
			if strings.Contains(reqBody, internal) {
				t.Errorf("requester checklist must not render the support-internal %q: %.600s", internal, reqBody)
			}
		}

		// Staff keep today's honest blocker copy (issue #334 S4).
		staff := h.get(t, "/tickets/"+strconv.FormatInt(tkt.ID, 10), false)
		staffBody := staff.Body.String()
		if staff.Code != http.StatusOK {
			t.Fatalf("staff status = %d, want 200", staff.Code)
		}
		if !strings.Contains(staffBody, "Nobody is assigned yet.") {
			t.Errorf("staff checklist must keep the honest copy: %.600s", staffBody)
		}
		if !strings.Contains(staffBody, "No one can complete this step until an agent is assigned to this ticket.") {
			t.Errorf("staff checklist must keep the blocking condition: %.600s", staffBody)
		}
		if strings.Contains(staffBody, "The assigned agent") {
			t.Errorf("staff checklist must not claim an assigned agent: %.600s", staffBody)
		}
	})

	t.Run("instruction comes from the pinned snapshot not the live draft", func(t *testing.T) {
		h := newHarness(t)
		tkt, _ := pendingPersonStepFixture(t, h, pinnedInstruction)

		// Publish a NEWER version with different instructions while the run
		// stays pinned to the original; the pending card must keep showing
		// the pinned text it already loaded from the execution snapshot.
		cat, err := h.categories.List(t.Context())
		if err != nil {
			t.Fatalf("list categories: %v", err)
		}
		var catID int64
		for _, c := range cat {
			if c.ID != h.bugCategory.ID {
				catID = c.ID
			}
		}
		h.publishWorkflow(t, catID, domain.WorkflowDefinition{personStep("NEW DRAFT INSTRUCTIONS")})

		body := h.get(t, "/tickets/"+strconv.FormatInt(tkt.ID, 10), false).Body.String()
		if !strings.Contains(body, "Rack &amp; stack") {
			t.Errorf("pending card must lead with the PINNED instruction, got: %.600s", body)
		}
		if strings.Contains(body, "NEW DRAFT INSTRUCTIONS") {
			t.Errorf("pending card must never read the live draft: %.600s", body)
		}
	})

	t.Run("non-assignee sees no actionable control or solution textarea", func(t *testing.T) {
		h := newHarness(t)
		tkt, requester := pendingPersonStepFixture(t, h, pinnedInstruction)
		// The REQUESTER can read the ticket (ScopeOwned) but is not the
		// current assignee, so no completion control may render.
		sess := seedSession(t, h.store, requester.ID)

		req := httptest.NewRequest(http.MethodGet, "/tickets/"+strconv.FormatInt(tkt.ID, 10), nil)
		req.Header.Set("Cookie", sessionCookie+"="+sess.ID)
		rec := httptest.NewRecorder()
		h.mw.Wrap(h.mux).ServeHTTP(rec, req)
		body := rec.Body.String()

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if strings.Contains(body, genericCopy) || strings.Contains(body, `<ol`) {
			t.Errorf("unauthorized view must stay free of generic copy and numbering: %.600s", body)
		}
		if strings.Contains(body, `name="solution"`) {
			t.Errorf("non-assignee must see no solution textarea: %.600s", body)
		}
		if strings.Contains(body, `/workflow/steps/1/complete`) {
			t.Errorf("non-assignee must see no completion control: %.600s", body)
		}
		// The task itself is the reader-facing row name and stays visible to
		// every reader; only the actionable control is withheld.
		if !strings.Contains(body, "Rack &amp; stack &lt;b&gt;carefully&lt;/b&gt; — check cables") {
			t.Errorf("non-assignee must still read the step name: %.600s", body)
		}
		for _, want := range []string{
			`class="timeline-entry workflow-pending workflow-pending-info"`,
			`<span class="workflow-checklist-count">0 of 1 done</span>`,
			"Assigned to Admin",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("non-assignee checklist must render %q: %.600s", want, body)
			}
		}
		for _, forbidden := range []string{
			"Current task",
			"Updates will appear here when complete.",
			"Complete this task",
			"Awaiting another participant to complete the current step.",
			`name="solution"`,
			`/workflow/steps/1/complete`,
		} {
			if strings.Contains(body, forbidden) {
				t.Errorf("non-assignee view must not render %q: %.600s", forbidden, body)
			}
		}
	})

	t.Run("form step keeps contextual pinned fields without numbering", func(t *testing.T) {
		h := newHarness(t)
		cat, err := h.categories.Create(t.Context(), "PendingForm")
		if err != nil {
			t.Fatalf("create category: %v", err)
		}
		h.publishFormWorkflow(t, cat.ID, domain.FormActorRequester,
			domain.FormField{Key: "host", Label: "Host", Kind: domain.FieldShortText, Required: true})
		req2 := seedUserRole(t, h.store, "Requester Rita", "rita@tkt.test", domain.RoleUser)
		sess := seedSession(t, h.store, req2.ID)
		tkt, err := h.tickets.Create(t.Context(), *req2, application.CreateTicketInput{
			Title: "form pending", Description: "d", CategoryID: cat.ID, Priority: domain.PriorityMedium,
		})
		if err != nil {
			t.Fatalf("seed form ticket: %v", err)
		}

		req3 := httptest.NewRequest(http.MethodGet, "/tickets/"+strconv.FormatInt(tkt.ID, 10), nil)
		req3.Header.Set("Cookie", sessionCookie+"="+sess.ID)
		rec := httptest.NewRecorder()
		h.mw.Wrap(h.mux).ServeHTTP(rec, req3)
		body := rec.Body.String()

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if !strings.Contains(body, `name="answer_0"`) || !strings.Contains(body, "Host") {
			t.Errorf("form step must keep its contextual pinned field: %.600s", body)
		}
		if strings.Contains(body, `<ol`) || strings.Contains(body, genericCopy) {
			t.Errorf("form pending card must not use numbering or generic copy: %.600s", body)
		}
	})
}

// auditCount returns the total audit_events row count for a ticket.
func auditCount(t *testing.T, h *harness, ticketID int64) int64 {
	t.Helper()
	return scanOneInt(t, h.rawDB(t), "SELECT COUNT(*) FROM audit_events WHERE ticket_id=?", ticketID)
}

// TestTicketWorkflow_RequiredAnswerErrorNamesTheLabel proves the 422 body of a
// completion that leaves a required answer empty names the operator's field by
// its LABEL and the STEP they are on (L24). The field sits at position 0 inside
// the SECOND step, so the old field-indexed sentence ("Step 1: field_0 is
// required") is not confusable with the expected one, and the internal key never
// reaches the operator.
func TestTicketWorkflow_RequiredAnswerErrorNamesTheLabel(t *testing.T) {
	h := newHarness(t)
	category, err := h.categories.Create(t.Context(), "Required label detail")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.publishWorkflow(t, category.ID, domain.WorkflowDefinition{
		{Type: domain.StepForm, Form: &domain.FormStep{
			Actor:  domain.FormActorRequester,
			Fields: []domain.FormField{{Key: "topic", Label: "Topic", Kind: domain.FieldShortText}},
		}},
		{Type: domain.StepForm, Form: &domain.FormStep{
			Actor:  domain.FormActorRequester,
			Fields: []domain.FormField{{Key: "field_0", Label: "Short summary", Kind: domain.FieldShortText, Required: true}},
		}},
	})
	requester := seedUserRole(t, h.store, "Requester Lía", "lia@tkt.test", domain.RoleUser)
	ticket, err := h.tickets.Create(t.Context(), *requester, application.CreateTicketInput{
		Title: "required label", Description: "d", CategoryID: category.ID, Priority: domain.PriorityMedium,
	})
	if err != nil {
		t.Fatalf("create ticket: %v", err)
	}
	id := strconv.FormatInt(ticket.ID, 10)
	session := h.sessionFor(t, requester.ID)

	first := h.postFormAs(t, "/tickets/"+id+"/workflow/steps/1/complete", url.Values{"answer_0": {"printer"}}, session)
	if first.Code != http.StatusOK {
		t.Fatalf("step 1 completion = %d, want 200 (body %.300s)", first.Code, first.Body.String())
	}

	rec := h.postFormAs(t, "/tickets/"+id+"/workflow/steps/2/complete", url.Values{}, session)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing required answer = %d, want 422 (body %.300s)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Step 2: Short summary is required") {
		t.Errorf("the 422 must name the field label and the step, got: %.1200s", body)
	}
	for _, gone := range []string{"field_0 is required", "Step 1: Short summary"} {
		if strings.Contains(body, gone) {
			t.Errorf("the 422 must not render %q, got: %.1200s", gone, body)
		}
	}
}

// TestTicketWorkflow_CompletedRunKeepsStepSummaryAndLastDesk (T7, S8): when the
// run ends, the Steps card must not vanish with it. The ticket keeps a compact,
// read-only record of the steps that ran — what each step was, who completed it
// and when, with the answers already in the timeline — and the Desk property
// keeps the desk that handled the ticket instead of falling back to "—".
func TestTicketWorkflow_CompletedRunKeepsStepSummaryAndLastDesk(t *testing.T) {
	h := newHarness(t)
	desk, err := h.desks.Create(t.Context(), *h.admin, "Network")
	if err != nil {
		t.Fatalf("create desk: %v", err)
	}
	cat, err := h.categories.Create(t.Context(), "Completed summary")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.saveWorkflow(t, cat.ID, domain.WorkflowDefinition{
		{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: desk.ID, Strategy: domain.StrategyClaim}},
		personStep("Rack the switch"),
	}, domain.OnFinishResolve)
	tkt := h.seedTicket(t, "completed summary", func(in *application.CreateTicketInput) { in.CategoryID = cat.ID })
	path := "/tickets/" + itoa(tkt.ID) + "/workflow/steps/"

	// The claim moves the ticket to the acting administrator, who then completes
	// the person step: the last authored step ends the run and resolves it.
	if rec := h.postForm(t, path+"1/complete", url.Values{}, false); rec.Code != http.StatusOK {
		t.Fatalf("claim completion = %d, want 200 (body %.400s)", rec.Code, rec.Body.String())
	}
	if rec := h.postForm(t, path+"2/complete", url.Values{}, false); rec.Code != http.StatusOK {
		t.Fatalf("person completion = %d, want 200 (body %.400s)", rec.Code, rec.Body.String())
	}

	rec := h.get(t, "/tickets/"+itoa(tkt.ID), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("detail status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()

	// The summary renders as its own compact, read-only state of the same card.
	if !strings.Contains(body, `class="timeline-entry workflow-pending workflow-pending-finished"`) {
		t.Errorf("the completed run must keep a read-only steps summary, got: %.2000s", body)
	}
	for _, want := range []string{
		`workflow-checklist-count">2 of 2 done</span>`,
		`<span class="workflow-checklist-name">A member of Network takes it</span>`,
		`<span class="workflow-checklist-name">Rack the switch</span>`,
		// Who completed each step, from the sealed audit trail.
		`<span class="workflow-checklist-meta">Admin · <time datetime=`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the completed summary must contain %q, got: %.3000s", want, body)
		}
	}
	// Read-only: no completion control survives the end of the run.
	if strings.Contains(body, `action="`+path) || strings.Contains(body, `hx-post="`+path) {
		t.Errorf("the completed summary must carry no completion control: %.3000s", body)
	}

	// The Desk property keeps the desk that handled the ticket.
	if !strings.Contains(body, `<span class="prop-value">Network</span>`) {
		t.Errorf("the Desk property must keep the last handling desk, got: %.1200s", body)
	}
	if strings.Contains(body, `prop-value-empty">—`) {
		t.Errorf("a ticket that reached a desk must not render the empty Desk value: %.1200s", body)
	}
}

// TestTicketWorkflow_CompletedRunWithoutRoutingKeepsEmptyDesk (T7, S8): a
// workflow that never routes to a desk leaves no desk fact behind, and the Desk
// property keeps saying "—" rather than inventing one.
func TestTicketWorkflow_CompletedRunWithoutRoutingKeepsEmptyDesk(t *testing.T) {
	h := newHarness(t)
	cat, err := h.categories.Create(t.Context(), "No routing")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.saveWorkflow(t, cat.ID, domain.WorkflowDefinition{personStep("Sort the paperwork")}, domain.OnFinishResolve)
	tkt := h.seedTicket(t, "no routing", func(in *application.CreateTicketInput) { in.CategoryID = cat.ID })
	// The person step belongs to the assignee, so the ticket needs one.
	h.assignTicket(t, tkt.ID, h.admin.ID)
	if rec := h.postForm(t, "/tickets/"+itoa(tkt.ID)+"/workflow/steps/1/complete", url.Values{}, false); rec.Code != http.StatusOK {
		t.Fatalf("person completion = %d, want 200 (body %.400s)", rec.Code, rec.Body.String())
	}

	body := h.get(t, "/tickets/"+itoa(tkt.ID), false).Body.String()
	if !strings.Contains(body, `workflow-checklist-count">1 of 1 done</span>`) {
		t.Errorf("the completed summary must state the finished count, got: %.2000s", body)
	}
	if !strings.Contains(body, `prop-value-empty">—`) {
		t.Errorf("a workflow with no routing step must keep the empty Desk value: %.1200s", body)
	}
}

// TestTicketWorkflow_CompletedLeastLoadedRunKeepsDeskAndAutomaticStep (T7b
// follow-up, T7 item 3): a run that ROUTES by least-loaded load and then ends
// keeps the same two records a claim route does. The Desk property names the
// routed desk, and the finished Steps summary shows the automatic step as
// completed automatically — the routing row is the audit fact both read.
func TestTicketWorkflow_CompletedLeastLoadedRunKeepsDeskAndAutomaticStep(t *testing.T) {
	h := newHarness(t)
	desk, err := h.desks.Create(t.Context(), *h.admin, "Network")
	if err != nil {
		t.Fatalf("create desk: %v", err)
	}
	cat, err := h.categories.Create(t.Context(), "Least loaded completion")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	// saveWorkflow staffs every routed desk first, so the automatic step finds
	// the administrator and the person step belongs to them.
	h.saveWorkflow(t, cat.ID, domain.WorkflowDefinition{
		{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: desk.ID, Strategy: domain.StrategyLeastLoaded}},
		personStep("Rack the switch"),
	}, domain.OnFinishResolve)
	tkt := h.seedTicket(t, "least loaded summary", func(in *application.CreateTicketInput) { in.CategoryID = cat.ID })

	if rec := h.postForm(t, "/tickets/"+itoa(tkt.ID)+"/workflow/steps/2/complete", url.Values{}, false); rec.Code != http.StatusOK {
		t.Fatalf("person completion = %d, want 200 (body %.400s)", rec.Code, rec.Body.String())
	}

	body := h.get(t, "/tickets/"+itoa(tkt.ID), false).Body.String()
	for _, want := range []string{
		`class="timeline-entry workflow-pending workflow-pending-finished"`,
		`workflow-checklist-count">2 of 2 done</span>`,
		`<span class="workflow-checklist-name">The least busy member of Network is assigned</span>`,
		`class="workflow-checklist-meta">Completed automatically · <time`,
		`<span class="workflow-checklist-name">Rack the switch</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the finished summary must contain %q, got: %.3000s", want, body)
		}
	}
	if !strings.Contains(body, `<span class="prop-value">Network</span>`) {
		t.Errorf("the Desk property must name the routed desk, got: %.1200s", body)
	}
	if strings.Contains(body, `prop-value-empty">—`) {
		t.Errorf("a ticket routed by least-loaded must not render the empty Desk value: %.1200s", body)
	}
}

// TestTicketWorkflow_PendingClaimKeepsDeskProperty pins the Desk property the
// change must preserve: while a claim is still pending, every reader keeps
// seeing the desk that is holding the ticket, with no empty value anywhere.
func TestTicketWorkflow_PendingClaimKeepsDeskProperty(t *testing.T) {
	h := newHarness(t)
	desk, err := h.desks.Create(t.Context(), *h.admin, "Network")
	if err != nil {
		t.Fatalf("create desk: %v", err)
	}
	cat, err := h.categories.Create(t.Context(), "Pending claim")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.saveWorkflow(t, cat.ID, domain.WorkflowDefinition{
		{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: desk.ID, Strategy: domain.StrategyClaim}},
		personStep("Rack the switch"),
	}, domain.OnFinishResolve)
	tkt := h.seedTicket(t, "pending claim desk", func(in *application.CreateTicketInput) { in.CategoryID = cat.ID })

	body := h.get(t, "/tickets/"+itoa(tkt.ID), false).Body.String()
	if !strings.Contains(body, `<span class="prop-value">Network</span>`) {
		t.Errorf("a pending claim must keep the Desk property on its desk, got: %.1200s", body)
	}
	if strings.Contains(body, `prop-value-empty">—`) {
		t.Errorf("a ticket held by a desk must not render the empty Desk value: %.1200s", body)
	}
}

// TestTicketFormAnswerErrorsNameLabelAndStep proves every person-step answer
// refusal on the browser route names the STEP the operator is on and the field's
// visible LABEL, never the field's index or its internal key (L24, L25): the four
// refusals sit on the second step, whose fields are a short text, a single
// select and a required checkbox, so a wrong step number or a wrong field
// identity is visible in the sentence.
func TestTicketFormAnswerErrorsNameLabelAndStep(t *testing.T) {
	h := newHarness(t)
	category, err := h.categories.Create(t.Context(), "Answer labels")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.publishWorkflow(t, category.ID, domain.WorkflowDefinition{
		{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorRequester, Instructions: "Read the request"}},
		{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorRequester, Fields: []domain.FormField{
			{Key: "full_name", Label: "Full name", Kind: domain.FieldShortText, Required: true},
			{Key: "kind", Label: "Kind", Kind: domain.FieldSingleSelect, Options: []string{"Bug", "Feature"}},
			{Key: "terms", Label: "I accept the terms", Kind: domain.FieldCheckbox, Required: true},
		}}},
	})
	requester := seedUserRole(t, h.store, "Requester Rosa", "rosa-answers@tkt.test", domain.RoleUser)
	ticket, err := h.tickets.Create(t.Context(), *requester, application.CreateTicketInput{
		Title: "answer labels", Description: "d", CategoryID: category.ID, Priority: domain.PriorityMedium,
	})
	if err != nil {
		t.Fatalf("create ticket: %v", err)
	}
	id := itoa(ticket.ID)
	session := h.sessionFor(t, requester.ID)
	if first := h.postFormAs(t, "/tickets/"+id+"/workflow/steps/1/complete", url.Values{}, session); first.Code != http.StatusOK {
		t.Fatalf("step 1 completion = %d, want 200 (body %.300s)", first.Code, first.Body.String())
	}

	for _, tc := range []struct {
		name string
		form url.Values
		want string
	}{
		{"missing required", url.Values{}, "Step 2: Full name is required"},
		{"invalid option", url.Values{"answer_0": {"Ana Ruiz"}, "answer_1": {"Nope"}}, `Step 2: Kind has an invalid option &#34;Nope&#34;`},
		{"invalid checkbox value", url.Values{"answer_0": {"Ana Ruiz"}, "answer_1": {"Bug"}, "answer_2": {"yes please"}}, "Step 2: I accept the terms has an invalid checkbox value"},
		{"unticked", url.Values{"answer_0": {"Ana Ruiz"}, "answer_1": {"Bug"}}, "Step 2: I accept the terms must be ticked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := h.postFormAs(t, "/tickets/"+id+"/workflow/steps/2/complete", tc.form, session)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422 (body %.400s)", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			if !strings.Contains(body, tc.want) {
				t.Errorf("the 422 must carry %q, got: %.1200s", tc.want, body)
			}
			// The operator sees the label and the step, never the internal key or
			// the field's position inside the step.
			for _, gone := range []string{"full_name", "Step 1: "} {
				if strings.Contains(body, gone) {
					t.Errorf("the 422 must not render %q, got: %.1200s", gone, body)
				}
			}
		})
	}

	// Every refusal wrote nothing: the run still waits on the second step.
	if cur := scanOneInt(t, h.rawDB(t), "SELECT current_step_index FROM ticket_workflow_runs WHERE ticket_id=?", ticket.ID); cur != 1 {
		t.Errorf("refused answers moved the run cursor to %d, want 1", cur)
	}
}
