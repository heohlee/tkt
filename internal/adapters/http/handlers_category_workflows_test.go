package httpadapter

import (
	"context"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
	"github.com/heohlee/tkt/internal/i18n"
)

// The builder is ONE native form over one wire format (S8): the page carries the
// whole definition as JSON and saves it in a single POST, and saving IS
// publishing (S3). These tests drive the real routes through the SQLite-backed
// HTTP harness: what the browser posts, what the server stores, and what the
// operator sees when a save is refused. Layout and copy contracts live in
// workflow_builder_render_test.go.

func TestCategoryWorkflowBuilder_UsesUsersHeaderFoundationAndCategoryIdentity(t *testing.T) {
	h := newHarness(t)
	category, err := h.categories.Create(t.Context(), "Hardware")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}

	rec := h.get(t, "/categories/"+strconv.FormatInt(category.ID, 10)+"/workflow", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`class="page-foundation category-workflow-page"`,
		`<nav class="page-breadcrumb" aria-label="Breadcrumb"><a href="/categories">Catalog</a><span aria-hidden="true"> / </span><span>Hardware</span></nav>`,
		`class="page-title">Configure workflow</h1>`,
		`<form method="post" action="/categories/` + strconv.FormatInt(category.ID, 10) + `/workflow" id="workflow-form"`,
		`name="definition"`,
		`name="expected_version"`,
		`name="on_finish" value="leave_open" checked`,
		`data-workflow-save disabled>Save</button>`,
		`/static/users.css`,
		// The elevation ladder is defined once in the inline token block; the
		// external users.css resolves the same custom properties on this page.
		`--elevation-raised:`,
		`--elevation-drawer:`,
		`--elevation-modal:`,
		`--scrim:`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("workflow header must contain %q, got: %s", want, body)
		}
	}
	// The retired draft/publish pair has no place on a save-is-publish screen.
	for _, gone := range []string{`name="action" value="publish"`, `>Publish</button>`, "Build one ordered path for this category."} {
		if strings.Contains(body, gone) {
			t.Errorf("the workflow header must not carry %q, got: %s", gone, body)
		}
	}

	usersBody := h.get(t, "/users", false).Body.String()
	for _, want := range []string{
		`class="users-root"`,
		`class="users-header"`,
		`id="users-list-title"`,
		`class="users-primary-action`,
		`id="users-new-launcher"`,
		`class="users-list"`,
	} {
		if !strings.Contains(usersBody, want) {
			t.Errorf("Users page must contain %q, got: %s", want, usersBody)
		}
	}

	cssRec := h.get(t, "/static/users.css", false)
	if cssRec.Code != http.StatusOK {
		t.Fatalf("users.css status = %d, want 200", cssRec.Code)
	}
	css := cssRec.Body.String()
	for _, tc := range []struct {
		name         string
		selectors    []string
		declarations []string
	}{
		{"header geometry", []string{".users-root .users-header", ".page-foundation .page-header"}, []string{"display:flex", "align-items:flex-start", "justify-content:space-between", "gap:24px"}},
		{"title geometry", []string{".users-root h1", ".page-foundation .page-title"}, []string{"font-size:24px", "line-height:1.15"}},
		{"subtitle styling", []string{".users-root .users-header p", ".page-foundation .page-subtitle"}, []string{"margin:8px 0 0", "color:var(--muted)"}},
		{"primary action geometry", []string{".users-root .users-primary-action", ".page-foundation .page-action-primary"}, []string{"display:inline-flex", "align-items:center", "justify-content:center", "padding:0 14px"}},
		{"panel surface", []string{".users-root .users-list", ".page-foundation .page-panel"}, []string{"border:1px solid var(--line)", "border-radius:12px", "background:var(--surface)"}},
	} {
		assertCSSRuleContains(t, css, tc.name, tc.selectors, tc.declarations)
	}
	// The elevation ladder is shared: users.css spends the same custom properties
	// the inline token block defines, and no hardcoded alpha-black shadow remains
	// in this file (the definitions live once in the inline block).
	for _, want := range []string{
		"background:var(--surface);box-shadow:var(--elevation-drawer)",
		"color:var(--ink);box-shadow:var(--elevation-modal)",
		"background:var(--scrim)",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("users.css must spend the shared elevation tokens, missing %q", want)
		}
	}
	for _, gone := range []string{"rgb(0 0 0 / 9%)", "rgb(0 0 0 / 12%)", "rgb(0 0 0 / 13%)", "rgb(0 0 0 / 20%)"} {
		if strings.Contains(css, gone) {
			t.Errorf("users.css must not hardcode %q; the elevation tokens own it", gone)
		}
	}
}

func assertCSSRuleContains(t *testing.T, css, name string, selectors, declarations []string) {
	t.Helper()
	rule := cssRuleForSelectors(css, selectors...)
	if rule == "" {
		t.Errorf("%s must bind selectors %q in one shared rule", name, selectors)
		return
	}
	for _, declaration := range declarations {
		if !strings.Contains(rule, declaration) {
			t.Errorf("%s rule must contain %q, got: %s", name, declaration, rule)
		}
	}
}

func cssRuleForSelectors(css string, selectors ...string) string {
	for _, rawRule := range strings.Split(css, "}") {
		open := strings.LastIndex(rawRule, "{")
		if open < 0 {
			continue
		}
		selectorText := rawRule[:open]
		matches := true
		for _, selector := range selectors {
			if !strings.Contains(selectorText, selector) {
				matches = false
				break
			}
		}
		if matches {
			return rawRule[open+1:]
		}
	}
	return ""
}

// builderDefinitionJSON is the exact wire payload the page posts: the domain's
// own JSON encoding of the definition array.
func builderDefinitionJSON(t *testing.T, def domain.WorkflowDefinition) string {
	t.Helper()
	raw, err := json.Marshal(def)
	if err != nil {
		t.Fatalf("marshal definition: %v", err)
	}
	return string(raw)
}

func builderSaveForm(t *testing.T, def domain.WorkflowDefinition, onFinish domain.OnFinish, expected int64) url.Values {
	t.Helper()
	return url.Values{
		"definition":       {builderDefinitionJSON(t, def)},
		"on_finish":        {string(onFinish)},
		"expected_version": {strconv.FormatInt(expected, 10)},
	}
}

func workflowVersionCount(t *testing.T, h *harness, categoryID int64) int64 {
	t.Helper()
	return scanOneInt(t, h.rawDB(t), "SELECT COUNT(*) FROM workflow_versions WHERE category_id=?", categoryID)
}

func currentWorkflowVersion(t *testing.T, h *harness, categoryID int64) (int64, domain.WorkflowDefinition, domain.OnFinish) {
	t.Helper()
	current, err := h.store.WorkflowVersionStore().GetCurrentVersion(t.Context(), categoryID)
	if err != nil {
		t.Fatalf("read current version: %v", err)
	}
	if current == nil {
		return 0, nil, ""
	}
	return current.VersionNo, current.Workflow, current.OnFinish
}

func builderPath(categoryID int64) string {
	return "/categories/" + strconv.FormatInt(categoryID, 10) + "/workflow"
}

// personStep builds the ONE person step the model has (S4): a form step for the
// current assignee carrying instructions and no fields.
func personStep(instructions string) domain.WorkflowStep {
	return domain.WorkflowStep{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorAssignee, Instructions: instructions}}
}

// TestCategoryWorkflowBuilder_GetRendersVersionFactsOnFinishAndSteps proves the
// server renders the CURRENT version: its number and author, the ending setting,
// every step as a card with its one-line summary, and the definition the browser
// edits, plus the version a save must carry back.
func TestCategoryWorkflowBuilder_GetRendersVersionFactsOnFinishAndSteps(t *testing.T) {
	h := newHarness(t)
	deskID := h.seededDesk(t)
	desks, err := h.store.DeskStore().List(t.Context())
	if err != nil {
		t.Fatalf("list desks: %v", err)
	}
	deskName := ""
	for _, desk := range desks {
		if desk.ID == deskID {
			deskName = desk.Name
		}
	}
	if deskName == "" {
		t.Fatalf("seeded desk %d not in the list", deskID)
	}
	category, err := h.categories.Create(t.Context(), "Laptop request")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	definition := domain.WorkflowDefinition{
		{Type: domain.StepForm, Form: &domain.FormStep{
			Actor:        domain.FormActorAssignee,
			Instructions: "Check the model is in stock",
			Fields: []domain.FormField{
				{Key: "asset", Label: "Asset tag", Kind: domain.FieldShortText, Required: true},
				{Key: "dock", Label: "Needs a dock", Kind: domain.FieldCheckbox},
			},
		}},
		{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: deskID, Strategy: domain.StrategyClaim}},
	}
	h.staff(t, deskID)

	rec := h.postForm(t, builderPath(category.ID), builderSaveForm(t, definition, domain.OnFinishResolve, 0), false)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("arrange save status = %d, want 303 (body %.400s)", rec.Code, rec.Body.String())
	}

	body := h.get(t, builderPath(category.ID), false).Body.String()
	for _, want := range []string{
		`data-workflow-saved-by>Saved by Admin · `,
		`name="on_finish" value="resolve" checked`,
		// The page renders the version that just landed, so the editor is clean and
		// Save is disabled until the operator edits again (L21).
		`data-workflow-save disabled>Save</button>`,
		`name="expected_version" value="1"`,
		// One card per step, each with its one-line collapsed summary.
		"Assignee · 2 fields, 1 required",
		deskName + " · Claim",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("builder GET must contain %q, got: %.3000s", want, body)
		}
	}
	listStart := strings.Index(body, `class="workflow-step-list"`)
	listEnd := strings.Index(body[listStart:], "</ol>") + listStart
	if got := strings.Count(body[listStart:listEnd], `data-workflow-card data-step-type=`); got != 2 {
		t.Errorf("builder must render one card per step in the list, got %d cards", got)
	}
	// The page edits the DEFINITION the stored version holds: the posted array is
	// exactly what the hidden field carries, so a no-script save republishes it.
	posted := builderPostedDefinition(t, body)
	postedCanonical, err := posted.MarshalCanonical()
	if err != nil {
		t.Fatalf("canonical posted definition: %v", err)
	}
	wantCanonical, err := definition.MarshalCanonical()
	if err != nil {
		t.Fatalf("canonical stored definition: %v", err)
	}
	if string(postedCanonical) != string(wantCanonical) {
		t.Errorf("definition field = %s, want %s", postedCanonical, wantCanonical)
	}
}

// builderPostedDefinition reads the hidden definition field back out of a
// rendered page, exactly as the browser would submit it.
func builderPostedDefinition(t *testing.T, body string) domain.WorkflowDefinition {
	t.Helper()
	marker := `data-workflow-definition>`
	idx := strings.Index(body, marker)
	if idx < 0 {
		t.Fatalf("builder must render the hidden definition field, got: %.1000s", body)
	}
	start := strings.LastIndex(body[:idx], "<input")
	close := strings.Index(body[idx:], ">")
	if start < 0 || close < 0 {
		t.Fatalf("hidden definition field is unterminated: %.400s", body[idx-200:])
	}
	tag := body[start : idx+close]
	value := regexp.MustCompile(`value="([^"]*)"`).FindStringSubmatch(tag)
	if value == nil {
		t.Fatalf("hidden definition field carries no value: %s", tag)
	}
	definition, err := domain.ParseWorkflowDefinition([]byte(html.UnescapeString(value[1])))
	if err != nil {
		t.Fatalf("definition field is not a workflow definition (%v): %s", err, value[1])
	}
	return definition
}

// TestCategoryWorkflowBuilder_SaveCreatesTheNextVersionAndRedirects is the S3
// contract on the wire: a valid save creates version N+1 with the posted
// definition and ending setting, and answers a native form POST with a redirect.
func TestCategoryWorkflowBuilder_SaveCreatesTheNextVersionAndRedirects(t *testing.T) {
	h := newHarness(t)
	category, err := h.categories.Create(t.Context(), "Access request")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	first := domain.WorkflowDefinition{personStep("Ask for the laptop model")}
	rec := h.postForm(t, builderPath(category.ID), builderSaveForm(t, first, domain.OnFinishLeaveOpen, 0), false)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("first save status = %d, want 303 (body %.400s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Location"); got != builderPath(category.ID) {
		t.Errorf("first save Location = %q, want %q", got, builderPath(category.ID))
	}
	if got := workflowVersionCount(t, h, category.ID); got != 1 {
		t.Fatalf("versions after first save = %d, want 1", got)
	}

	second := domain.WorkflowDefinition{
		{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorRequester, Instructions: "Describe the access you need"}},
	}
	rec = h.postForm(t, builderPath(category.ID), builderSaveForm(t, second, domain.OnFinishClose, 1), false)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("second save status = %d, want 303 (body %.400s)", rec.Code, rec.Body.String())
	}
	versionNo, stored, onFinish := currentWorkflowVersion(t, h, category.ID)
	if versionNo != 2 {
		t.Errorf("current version = %d, want 2", versionNo)
	}
	if onFinish != domain.OnFinishClose {
		t.Errorf("stored on_finish = %q, want close", onFinish)
	}
	storedCanonical, err := stored.MarshalCanonical()
	if err != nil {
		t.Fatalf("canonical stored: %v", err)
	}
	wantCanonical, err := second.MarshalCanonical()
	if err != nil {
		t.Fatalf("canonical posted: %v", err)
	}
	if string(storedCanonical) != string(wantCanonical) {
		t.Errorf("stored definition = %s, want %s", storedCanonical, wantCanonical)
	}
	// Saving is publishing, and the earlier version stays immutable.
	if got := workflowVersionCount(t, h, category.ID); got != 2 {
		t.Errorf("versions after second save = %d, want 2", got)
	}
}

// TestCategoryWorkflowBuilder_IssuesWriteNothingAndKeepThePostedDefinition is
// the S7 contract: every finding blocks the save, the stored version is
// untouched, and the refused edit comes back on the page with the finding on the
// step that caused it.
func TestCategoryWorkflowBuilder_IssuesWriteNothingAndKeepThePostedDefinition(t *testing.T) {
	h := newHarness(t)
	category, err := h.categories.Create(t.Context(), "Hardware repair")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.publishWorkflow(t, category.ID, domain.WorkflowDefinition{personStep("Triage")})

	posted := domain.WorkflowDefinition{
		{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: 999999, Strategy: domain.StrategyClaim}},
		personStep("Distinctive refused instruction"),
	}
	rec := h.postForm(t, builderPath(category.ID), builderSaveForm(t, posted, domain.OnFinishClose, 1), false)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("refused save status = %d, want 422 (body %.400s)", rec.Code, rec.Body.String())
	}
	if got := workflowVersionCount(t, h, category.ID); got != 1 {
		t.Errorf("a refused save must write nothing, versions = %d, want 1", got)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Step 1: choose a desk",
		// The posted step survives the refusal, so the operator keeps the edit.
		"Distinctive refused instruction",
		`class="workflow-step-card is-open has-error"`,
		`data-workflow-card-error`,
		// The posted ending setting is what the page keeps showing.
		`name="on_finish" value="close" checked`,
		// The page holds the operator's own refused submission, which the server did
		// NOT store: it is an unsaved edit from the first paint, so the page says so
		// instead of looking like a clean page. Save is offered but DISABLED while
		// the finding the page already shows is on it (L48): pressing it there only
		// re-renders this same page. The browser re-enables it on the first edit of
		// the offending step.
		`data-workflow-unsaved="1"`,
		`data-workflow-save disabled>Save</button>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("422 response must contain %q, got: %.3000s", want, body)
		}
	}
	// The stored version is still the one the next save must carry.
	if !strings.Contains(body, `name="expected_version" value="1"`) {
		t.Errorf("the refused page must still carry the stored version, got: %.3000s", body)
	}
}

// TestCategoryWorkflowBuilder_StaleVersionIsRefused proves the concurrency guard
// (S3): a save based on an older version writes nothing, answers 409, and shows
// the CURRENT version instead of the submitted one.
func TestCategoryWorkflowBuilder_StaleVersionIsRefused(t *testing.T) {
	h := newHarness(t)
	category, err := h.categories.Create(t.Context(), "Phone request")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.publishWorkflow(t, category.ID, domain.WorkflowDefinition{personStep("Answer the phone")})

	stale := domain.WorkflowDefinition{personStep("Stale tab instruction")}
	rec := h.postForm(t, builderPath(category.ID), builderSaveForm(t, stale, domain.OnFinishLeaveOpen, 0), false)
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale save status = %d, want 409 (body %.400s)", rec.Code, rec.Body.String())
	}
	if got := workflowVersionCount(t, h, category.ID); got != 1 {
		t.Errorf("a stale save must write nothing, versions = %d, want 1", got)
	}
	body := rec.Body.String()
	for _, want := range []string{versionConflictMessage, "Answer the phone"} {
		if !strings.Contains(body, want) {
			t.Errorf("409 response must contain %q, got: %.2000s", want, body)
		}
	}
	for _, gone := range []string{"Stale tab instruction", `class="workflow-step-card has-error"`} {
		if strings.Contains(body, gone) {
			t.Errorf("409 must render the CURRENT version, not %q, got: %.2000s", gone, body)
		}
	}
	// The conflict page shows the stored version with nothing changed since it was
	// saved, so it is clean: Save stays disabled, because pressing it would publish
	// a version identical to the live one (L21).
	for _, want := range []string{
		`data-workflow-unsaved="0"`,
		`data-workflow-save disabled>Save</button>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the 409 page must render the clean state %q, got: %.2000s", want, body)
		}
	}
	// The refusal is a CONFLICT notice about what this submission did not do, not
	// a validation finding: the stored version is valid and its next save does
	// succeed, so nothing is counted as blocking and the bar says the page is
	// clean until the operator edits it again.
	for _, want := range []string{
		`data-workflow-conflict`,
		versionConflictMessage,
		`data-workflow-issues="0"`,
		`data-workflow-page-issues="0"`,
		`data-workflow-save-text>Saved</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the 409 page must show the conflict as a notice that blocks nothing: missing %q, got: %.2000s", want, body)
		}
	}
	for _, gone := range []string{"problem blocks saving</span>", "problems block saving</span>", `class="workflow-card-error"`} {
		if strings.Contains(body, gone) {
			t.Errorf("a conflict must not count as a blocking issue, got %q in: %.2000s", gone, body)
		}
	}
}

// TestCategoryWorkflowBuilder_StaleAndInvalidSaveKeepsTheSubmittedVersion pins
// finding (d) of the save contract: the 422 that re-renders an invalid submission
// must carry back the version the edit was BASED ON. Re-rendering the current
// version number would silently re-base a stale edit, so the operator's next save
// would overwrite the version that landed meanwhile without ever seeing a
// conflict.
func TestCategoryWorkflowBuilder_StaleAndInvalidSaveKeepsTheSubmittedVersion(t *testing.T) {
	h := newHarness(t)
	category, err := h.categories.Create(t.Context(), "Stale invalid request")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.saveWorkflow(t, category.ID, domain.WorkflowDefinition{personStep("First session")}, domain.OnFinishLeaveOpen)
	h.saveWorkflow(t, category.ID, domain.WorkflowDefinition{personStep("Second session")}, domain.OnFinishLeaveOpen)

	// A person step with no instructions and no fields is invalid, so this save is
	// refused for its shape while its expected version (1) is already stale.
	invalid := domain.WorkflowDefinition{personStep("")}
	rec := h.postForm(t, builderPath(category.ID), builderSaveForm(t, invalid, domain.OnFinishLeaveOpen, 1), false)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("refused save status = %d, want 422 (body %.400s)", rec.Code, rec.Body.String())
	}
	if got := workflowVersionCount(t, h, category.ID); got != 2 {
		t.Errorf("a refused save must write nothing, versions = %d, want 2", got)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `name="expected_version" value="1"`) {
		t.Errorf("the 422 page must carry the SUBMITTED expected version, got: %.2000s", body)
	}
	// The next save carries exactly what the page just presented, so it is refused
	// as stale instead of overwriting the version that landed meanwhile.
	carried := builderExpectedVersion(t, body)
	late := domain.WorkflowDefinition{personStep("Late edit")}
	rec = h.postForm(t, builderPath(category.ID), builderSaveForm(t, late, domain.OnFinishLeaveOpen, carried), false)
	if rec.Code != http.StatusConflict {
		t.Fatalf("re-save with the carried version = %d, want 409 (body %.400s)", rec.Code, rec.Body.String())
	}
	if got := workflowVersionCount(t, h, category.ID); got != 2 {
		t.Errorf("the stale re-save must write nothing, versions = %d, want 2", got)
	}
	versionNo, current, _ := currentWorkflowVersion(t, h, category.ID)
	if versionNo != 2 || len(current) != 1 || current[0].Form == nil || current[0].Form.Instructions != "Second session" {
		t.Errorf("current version = %d %+v, want version 2 holding the second session's save", versionNo, current)
	}
}

// builderExpectedVersion reads the version the rendered page says the save is
// based on: exactly what the browser would post back.
func builderExpectedVersion(t *testing.T, body string) int64 {
	t.Helper()
	match := regexp.MustCompile(`name="expected_version" value="([0-9]+)"`).FindStringSubmatch(body)
	if match == nil {
		t.Fatalf("the page must render the expected version, got: %.1000s", body)
	}
	value, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil {
		t.Fatalf("expected version %q is not a number: %v", match[1], err)
	}
	return value
}

// TestCategoryWorkflowBuilder_RequiredVersionIsEnforced closes the bypass where
// a submission without the version it is based on could be applied unguarded.
func TestCategoryWorkflowBuilder_RequiredVersionIsEnforced(t *testing.T) {
	h := newHarness(t)
	category, err := h.categories.Create(t.Context(), "Badge request")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.publishWorkflow(t, category.ID, domain.WorkflowDefinition{personStep("Print the badge")})

	for _, tc := range []struct {
		name  string
		value *string
	}{
		{"missing", nil},
		{"malformed", builderStrPtr("not-a-number")},
		{"negative", builderStrPtr("-1")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			form := url.Values{
				"definition": {builderDefinitionJSON(t, domain.WorkflowDefinition{personStep("Unguarded save")})},
				"on_finish":  {"leave_open"},
			}
			if tc.value != nil {
				form.Set("expected_version", *tc.value)
			}
			rec := h.postForm(t, builderPath(category.ID), form, false)
			if rec.Code != http.StatusConflict {
				t.Fatalf("status = %d, want 409 (body %.400s)", rec.Code, rec.Body.String())
			}
			if got := workflowVersionCount(t, h, category.ID); got != 1 {
				t.Errorf("versions = %d, want 1: an unguarded save must write nothing", got)
			}
		})
	}
}

// TestCategoryWorkflowBuilder_UnreadableDefinitionIsRefused proves a payload the
// server cannot parse is a blocking, page-level finding: nothing is written and
// the page states why.
func TestCategoryWorkflowBuilder_UnreadableDefinitionIsRefused(t *testing.T) {
	h := newHarness(t)
	category, err := h.categories.Create(t.Context(), "Unreadable request")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.publishWorkflow(t, category.ID, domain.WorkflowDefinition{personStep("Do the thing")})

	form := url.Values{
		"definition":       {`{"not":"a workflow definition"}`},
		"on_finish":        {"resolve"},
		"expected_version": {"1"},
	}
	rec := h.postForm(t, builderPath(category.ID), form, false)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422 (body %.400s)", rec.Code, rec.Body.String())
	}
	if got := workflowVersionCount(t, h, category.ID); got != 1 {
		t.Errorf("versions = %d, want 1: an unreadable definition must write nothing", got)
	}
	body := rec.Body.String()
	for _, want := range []string{`data-workflow-page-issues`, "the workflow definition cannot be read"} {
		if !strings.Contains(body, want) {
			t.Errorf("unreadable definition response must contain %q, got: %.2000s", want, body)
		}
	}
}

// TestCategoryWorkflowBuilder_UnknownOnFinishKeepsPostedDefinition pins finding
// (b) of the save contract: an unknown ending is a blocking page-level finding,
// but it is a finding ABOUT a submission, not a reason to throw the submission
// away. The refused page must still carry the posted definition, so the operator
// fixes the ending instead of rebuilding the steps.
func TestCategoryWorkflowBuilder_UnknownOnFinishKeepsPostedDefinition(t *testing.T) {
	h := newHarness(t)
	category, err := h.categories.Create(t.Context(), "Laptop request")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	form := url.Values{
		"definition":       {`[{"type":"form","form":{"actor":"requester","instructions":"keep","fields":null}}]`},
		"on_finish":        {"bogus"},
		"expected_version": {"0"},
	}
	rec := h.postForm(t, builderPath(category.ID), form, false)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422 (body %.400s)", rec.Code, rec.Body.String())
	}
	if got := workflowVersionCount(t, h, category.ID); got != 0 {
		t.Errorf("an unknown ending must write nothing, versions = %d, want 0", got)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "unknown on-finish setting") {
		t.Errorf("the page must state why the save was refused, got: %.2000s", body)
	}
	posted := builderPostedDefinition(t, body)
	if len(posted) != 1 {
		t.Fatalf("the posted definition must survive the refusal, got %+v", posted)
	}
	if posted[0].Form == nil || posted[0].Form.Instructions != "keep" {
		t.Errorf("the posted step must survive the refusal, got %+v", posted[0])
	}
	listStart := strings.Index(body, `class="workflow-step-list"`)
	listEnd := strings.Index(body[listStart:], "</ol>") + listStart
	if got := strings.Count(body[listStart:listEnd], `data-workflow-card data-step-type=`); got != 1 {
		t.Errorf("the refused page must render exactly one step card, got %d", got)
	}
}

// TestCategoryWorkflowBuilder_SaveOnMissingCategoryIsNotFound pins finding (c)
// of the save contract: a category that does not exist is NOT FOUND, exactly as
// the GET of the same route answers, never an internal failure the operator
// cannot act on.
func TestCategoryWorkflowBuilder_SaveOnMissingCategoryIsNotFound(t *testing.T) {
	h := newHarness(t)
	const missingID = int64(9999)
	if rec := h.get(t, builderPath(missingID), false); rec.Code != http.StatusNotFound {
		t.Fatalf("GET status = %d, want 404 (body %.400s)", rec.Code, rec.Body.String())
	}
	form := builderSaveForm(t, domain.WorkflowDefinition{personStep("Nowhere")}, domain.OnFinishLeaveOpen, 0)
	rec := h.postForm(t, builderPath(missingID), form, false)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST status = %d, want 404 (body %.400s)", rec.Code, rec.Body.String())
	}
	if got := scanOneInt(t, h.rawDB(t), "SELECT COUNT(*) FROM workflow_versions WHERE category_id=?", missingID); got != 0 {
		t.Errorf("a save for a missing category must write nothing, versions = %d", got)
	}
}

func builderStrPtr(value string) *string { return &value }

// TestCategoryWorkflowBuilder_AuthorizationAndSafeGet proves the route is
// admin-only and that reading the builder alone writes nothing.
func TestCategoryWorkflowBuilder_AuthorizationAndSafeGet(t *testing.T) {
	h := newHarness(t)
	category, err := h.categories.Create(t.Context(), "Unconfigured")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	agent := h.createUser(t, "Agent", "workflow-agent@tkt.test", "s3cret-pass-12")
	agentSession := seedSession(t, h.store, agent.ID)
	path := builderPath(category.ID)

	deniedReq := httptest.NewRequest(http.MethodGet, path, nil).WithContext(context.WithValue(context.Background(), ctxKeyUser{}, agent))
	denied := httptest.NewRecorder()
	h.mux.ServeHTTP(denied, deniedReq)
	if denied.Code != http.StatusForbidden {
		t.Errorf("agent GET status = %d, want 403", denied.Code)
	}
	postDenied := h.postFormAs(t, path, builderSaveForm(t, domain.WorkflowDefinition{personStep("forged")}, domain.OnFinishLeaveOpen, 0), agentSession.ID)
	if postDenied.Code != http.StatusForbidden {
		t.Errorf("agent POST status = %d, want 403", postDenied.Code)
	}
	if got := workflowVersionCount(t, h, category.ID); got != 0 {
		t.Errorf("denied requests must write nothing, versions = %d", got)
	}

	rec := h.get(t, path, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin GET status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `id="workflow-builder"`) {
		t.Errorf("safe GET must render the builder, got: %s", rec.Body.String())
	}
	db := h.rawDB(t)
	if n := scanOneInt(t, db, "SELECT COUNT(*) FROM category_workflows WHERE category_id=?", category.ID); n != 0 {
		t.Errorf("safe GET workflow rows = %d, want 0", n)
	}

	index := h.get(t, "/categories", false)
	if index.Code != http.StatusOK {
		t.Fatalf("category index status = %d, want 200", index.Code)
	}
	body := index.Body.String()
	if !strings.Contains(body, "Configure workflow") {
		t.Errorf("category index must offer workflow configuration, got: %s", body)
	}
	if got := categoryStatusBadge(t, body, category.Name); got != "No workflow" {
		t.Errorf("category %q status = %q, want No workflow", category.Name, got)
	}
}

// TestCategoryBadge_States pins the states a category row must distinguish now
// that saving IS publishing (S3): there is no draft to report, so the only
// question about a saved version is whether it can still move a ticket.
func TestCategoryBadge_States(t *testing.T) {
	cs := []struct {
		name string
		in   application.WorkflowSummary
		want string
	}{
		{"not configured", application.WorkflowSummary{}, "No workflow"},
		{"saved, first save", application.WorkflowSummary{Version: 1}, "Workflow ready"},
		{"saved, later save", application.WorkflowSummary{Version: 3}, "Workflow ready"},
		{
			"cannot run outranks the saved state", application.WorkflowSummary{
				Version: 1, CannotRun: application.MsgRef("error.workflow_reason.no_members", application.Text("Infra")),
			},
			"Can't run · Infra has no active members",
		},
	}
	for _, c := range cs {
		t.Run(c.name, func(t *testing.T) {
			if got := resolveMsg(i18n.New(i18n.English), categoryBadge(c.in)); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestCategoryWorkflowStatusBadge_UsesExactCategoryRow(t *testing.T) {
	// The fixture mirrors the rendered table row: the name is a link in the first
	// cell and the status is its own cell.
	const body = `<li class="catalog-tree-node catalog-tree-category" data-catalog-id="1"><a class="catalog-node-name catalog-category-link" href="/categories/1/workflow">Target category</a><span class="catalog-badge catalog-badge-neutral">Draft</span></li><li class="catalog-tree-node catalog-tree-category" data-catalog-id="2"><a class="catalog-node-name catalog-category-link" href="/categories/2/workflow">Other category</a><span class="catalog-badge catalog-badge-ok">Workflow ready</span></li>`

	// The point of the test is that a broad substring must not be able to satisfy
	// it: "Workflow ready" occurs elsewhere in the body, and the extraction must
	// still return THIS category's own status.
	if !strings.Contains(body, "Workflow ready") {
		t.Fatal("fixture must contain a Workflow ready substring a broad assertion could be fooled by")
	}
	if got := categoryStatusBadge(t, body, "Target category"); got != "Draft" {
		t.Errorf("Target category status = %q, want Draft", got)
	}
}

func categoryStatusBadge(t *testing.T, body, categoryName string) string {
	t.Helper()
	// Bind the badge to the named tree row, never to another category.
	rows := regexp.MustCompile(`(?s)<li class="catalog-tree-node catalog-tree-category"[^>]*>.*?</li>`).FindAllString(body, -1)
	pattern := regexp.MustCompile(`<span class="catalog-badge catalog-badge-[a-z]+">([^<]+)</span>`)
	var matches [][]string
	for _, row := range rows {
		if strings.Contains(row, `>`+categoryName+`</a>`) {
			matches = append(matches, pattern.FindAllStringSubmatch(row, -1)...)
		}
	}
	if len(matches) != 1 {
		t.Fatalf("category %q must have exactly one status badge row, found %d in: %.2000s", categoryName, len(matches), body)
	}
	return matches[0][1]
}

// controlTag extracts the opening tag of the control named name. It is shared
// with the amendment-4 whitespace scan.
func controlTag(t *testing.T, body, name string) string {
	t.Helper()
	marker := `name="` + name + `"`
	idx := strings.Index(body, marker)
	if idx < 0 {
		t.Fatalf("builder must render control %s, got: %s", name, body)
	}
	start := -1
	for _, open := range []string{"<input", "<select", "<textarea"} {
		if p := strings.LastIndex(body[:idx], open); p > start {
			start = p
		}
	}
	if start < 0 {
		t.Fatalf("control %s must be an input/select/textarea, got: %s", name, body[idx-200:idx])
	}
	end := strings.Index(body[idx:], ">")
	if end < 0 {
		t.Fatalf("control %s opening tag unterminated", name)
	}
	return body[start : idx+end+1]
}

// TestWorkflowStepSummaryLines pins the one-line summary a collapsed card shows
// for each of the two step kinds the model still has (S4, S5).
func TestWorkflowStepSummaryLines(t *testing.T) {
	// The summary states the desk, never its staff: the option text (which carries
	// the member count) must not leak into the collapsed card.
	desks := []deskOption{{Desk: domain.Desk{ID: 7, Name: "Billing"}, OptionText: "Billing · no members"}}
	tr := i18n.New(i18n.English)
	cs := []struct {
		name string
		step domain.WorkflowStep
		want string
	}{
		{"form for the requester", domain.WorkflowStep{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorRequester, Fields: []domain.FormField{{Key: "k", Label: "L", Kind: domain.FieldShortText}}}}, "Requester · 1 field"},
		{"form for the assignee with two fields", domain.WorkflowStep{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorAssignee, Fields: []domain.FormField{{Key: "a", Label: "A", Kind: domain.FieldShortText}, {Key: "b", Label: "B", Kind: domain.FieldCheckbox}}}}, "Assignee · 2 fields"},
		{"instructions only", personStep("Verify connectivity"), "Assignee · Verify connectivity"},
		{"empty task", domain.WorkflowStep{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorRequester}}, "Requester · Task with no fields"},
		{"routing names the desk and the strategy", domain.WorkflowStep{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: 7, Strategy: domain.StrategyLeastLoaded}}, "Billing · Least loaded"},
		{"routing without a desk", domain.WorkflowStep{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{Strategy: domain.StrategyClaim}}, "Choose a desk"},
	}
	for _, tc := range cs {
		t.Run(tc.name, func(t *testing.T) {
			if got := workflowStepSummary(tr, tc.step, desks); got != tc.want {
				t.Fatalf("summary = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestCategoryWorkflowBuilder_DragAndKeyboardControlsCSS freezes the stylesheet
// contract the browser needs for the card list: a grip column that never clips
// the head, disabled move controls, and the error/open card states. Layout
// itself is measured in the browser, not here.
func TestCategoryWorkflowBuilder_DragAndKeyboardControlsCSS(t *testing.T) {
	body := renderGolden(t, "category_workflow", "", mobileBuilderPageData(), false)
	style := extractStyleBlock(t, body)
	for _, tc := range []struct {
		name, sel, decl string
	}{
		{"cards are one vertical list", ".workflow-step-list{", "flex-direction:column"},
		{"the grip inherits the vendored family", ".workflow-card-drag{", "font-family:inherit"},
		{"the grip owns the left edge", ".workflow-card-drag{", "position:absolute"},
		{"the head clears the grip", ".workflow-card-head{", "padding:5px 12px 5px 34px"},
		{"a disabled move control is neutral", ".workflow-icon[disabled]{", "cursor:not-allowed"},
		{"an invalid step is marked", ".workflow-step-card.has-error{", "border-color:color-mix(in srgb, var(--red) 45%, transparent)"},
		{"the open card is marked", ".workflow-step-card.is-open{", "box-shadow:0 0 0 3px var(--accent-soft)"},
		{"the summary wraps rather than clips", ".workflow-step-summary{", "overflow-wrap:anywhere"},
		{"the save bar stays in reach", ".workflow-save-bar{", "position:sticky"},
		// The empty (clean, never saved) bar has no version to call saved, so it
		// shows no saved dot beside its empty status text.
		{"the empty save bar shows no dot", ".workflow-save-bar[data-state=empty] .workflow-save-dot{", "display:none"},
	} {
		if !cssRuleDeclares(style, tc.sel, tc.decl) {
			t.Errorf("%s: %s must declare %s", tc.name, tc.sel, tc.decl)
		}
	}
	grip := cssRuleForSelectors(style, ".workflow-card-drag")
	if strings.Contains(grip, "sans-serif") {
		t.Errorf("the grip must not declare a non-vendored generic family, got: %s", grip)
	}
	summary := cssRuleForSelectors(style, ".workflow-step-summary")
	for _, gone := range []string{"text-overflow:ellipsis", "white-space:nowrap", "overflow:hidden"} {
		if strings.Contains(summary, gone) {
			t.Errorf("the summary must not clip its text, found %q in: %s", gone, summary)
		}
	}
}

// TestCategoryWorkflowBuilder_MobileStyles_WrapNarrow is the rendered-style
// regression for the narrow builder: the card body stacks, the field row keeps
// its remove control reachable, the save bar wraps, and no control is hidden.
func TestCategoryWorkflowBuilder_MobileStyles_WrapNarrow(t *testing.T) {
	body := renderGolden(t, "category_workflow", "", mobileBuilderPageData(), false)
	style := extractStyleBlock(t, body)
	mobile := extractMediaBlock(t, style, "max-width:640px")
	if mobile == "" {
		t.Fatal("shared styles must define the max-width:640 mobile block")
	}
	for _, tc := range []struct {
		name, sel, decl string
	}{
		{"the two halves of a card stack", ".workflow-card-row{", "grid-template-columns:1fr"},
		{"the field row keeps its remove control beside the label", ".workflow-field-row{", "grid-template-columns:minmax(0,1fr) 30px"},
		{"the save bar wraps", ".workflow-save-bar{", "flex-wrap:wrap"},
	} {
		if !cssRuleDeclares(mobile, tc.sel, tc.decl) {
			t.Errorf("max-width:640 block must declare %s on %s", tc.decl, tc.name)
		}
	}
	// Keyboard accessibility: wrapping keeps controls visible and focusable.
	controls := mobile
	for _, content := range []string{".auth-entry__steps,.auth-entry__highlights,.auth-entry__foot{display:none}", ".sla-duration-grid .sla-grid-head{display:none}"} {
		controls = strings.ReplaceAll(controls, content, "")
	}
	for _, hidden := range []string{"display:none", "visibility:hidden", "pointer-events:none"} {
		if strings.Contains(controls, hidden) {
			t.Errorf("max-width:640 block must not hide controls (%s present)", hidden)
		}
	}
	if !strings.Contains(style, ":focus-visible{outline:3px solid var(--accent)") {
		t.Error("global :focus-visible outline contract must remain for keyboard users")
	}
	// The shell (issue #377) owns its own narrow block: the sidebar leaves the
	// flow as a drawer and the tab bar takes over.
	shell := extractMediaBlock(t, style, "width <= 640px")
	if !cssRuleDeclares(shell, ".sidebar,.sidebar-collapsed .sidebar{", "position:fixed") {
		t.Error("the narrow shell block must take the sidebar out of the flow as a drawer")
	}
}

// extractStyleBlock returns the content of the page's single embedded <style>.
func extractStyleBlock(t *testing.T, body string) string {
	t.Helper()
	start := strings.Index(body, "<style>")
	if start < 0 {
		t.Fatalf("page must embed the shared <style> block")
	}
	start += len("<style>")
	end := strings.Index(body[start:], "</style>")
	if end < 0 {
		t.Fatalf("page must close the shared <style> block")
	}
	return body[start : start+end]
}

// extractMediaBlock returns the body of the first @media (query){...} block.
func extractMediaBlock(t *testing.T, css, query string) string {
	t.Helper()
	marker := "@media (" + query + "){"
	idx := strings.Index(css, marker)
	if idx < 0 {
		return ""
	}
	start := idx + len(marker)
	depth := 1
	for i := start; i < len(css); i++ {
		switch css[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return css[start:i]
			}
		}
	}
	t.Fatalf("unterminated @media (%s) block", query)
	return ""
}

// cssRuleDeclares reports whether css contains a rule whose selector exactly
// matches sel (selector text plus the opening brace) with decl inside its
// declaration block.
func cssRuleDeclares(css, sel, decl string) bool {
	pos := 0
	for {
		idx := strings.Index(css[pos:], sel)
		if idx < 0 {
			return false
		}
		bodyStart := pos + idx + len(sel)
		bodyEnd := matchBrace(css, bodyStart)
		if bodyEnd < 0 {
			return false
		}
		if strings.Contains(css[bodyStart:bodyEnd], decl) {
			return true
		}
		pos = bodyStart
	}
}

// matchBrace returns the index of the closing brace matching the opening
// brace at open, or -1 when the block is unterminated.
func matchBrace(css string, open int) int {
	depth := 1
	for i := open; i < len(css); i++ {
		switch css[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func TestWorkflowKindVocabulary(t *testing.T) {
	for _, tc := range []struct {
		typ   domain.StepType
		label string
	}{
		{domain.StepAssignToDesk, "Send to a desk"},
		{domain.StepForm, "Ask a person"},
	} {
		if got := workflowTypeLabel(tc.typ); got != tc.label {
			t.Errorf("workflowTypeLabel(%s) = %q, want %q", tc.typ, got, tc.label)
		}
	}
}

func TestWorkflowFieldRequiredLabel(t *testing.T) {
	if got := workflowFieldRequiredLabel(domain.FieldCheckbox); got != "Must be ticked" {
		t.Errorf("checkbox required label = %q, want %q", got, "Must be ticked")
	}
	for _, kind := range []domain.FieldKind{domain.FieldShortText, domain.FieldLongText, domain.FieldSingleSelect} {
		if got := workflowFieldRequiredLabel(kind); got != "Required" {
			t.Errorf("required label for %s = %q, want %q", kind, got, "Required")
		}
	}
}

// Checkbox semantics (#317): a Checkbox field CAN be Required, and Required on
// a checkbox means "must be ticked" — the only answer it can carry. The Required
// control is rendered for a checkbox field too, labelled with that meaning,
// while every other kind keeps the bare "Required". Saving a checked control
// persists Required = true; an unchecked one persists Required = false.
func TestWorkflowCompletion_RequiredCheckboxMatrix(t *testing.T) {
	h := newHarness(t)
	errBanner := regexp.MustCompile(`class="error-banner"[^>]*>([^<]*)</div>`)
	for _, tc := range []struct {
		name       string
		required   bool
		ticked     bool
		wantStatus int
		wantMsg    string
	}{
		{"required ticked", true, true, http.StatusOK, ""},
		{"required unticked", true, false, http.StatusUnprocessableEntity, "Step 1: Agree must be ticked"},
		{"optional ticked", false, true, http.StatusOK, ""},
		{"optional unticked", false, false, http.StatusOK, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cat, err := h.categories.Create(t.Context(), "Checkbox matrix "+tc.name)
			if err != nil {
				t.Fatalf("create category: %v", err)
			}
			h.publishWorkflow(t, cat.ID, domain.WorkflowDefinition{{
				Type: domain.StepForm,
				Form: &domain.FormStep{Actor: domain.FormActorRequester, Fields: []domain.FormField{
					{Key: "agree", Label: "Agree", Kind: domain.FieldCheckbox, Required: tc.required},
				}},
			}})
			ticket := h.seedTicket(t, "checkbox matrix "+tc.name, func(in *application.CreateTicketInput) { in.CategoryID = cat.ID })
			form := url.Values{}
			if tc.ticked {
				form.Set("answer_0", "on")
			}
			rec := h.postForm(t, "/tickets/"+strconv.FormatInt(ticket.ID, 10)+"/workflow/steps/1/complete", form, false)
			body := rec.Body.String()
			msg := ""
			if m := errBanner.FindStringSubmatch(body); m != nil {
				msg = m[1]
			}
			t.Logf("[audit] required=%v ticked=%v status=%d err=%q", tc.required, tc.ticked, rec.Code, msg)
			if rec.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d (body %.300s)", rec.Code, tc.wantStatus, body)
			}
			if tc.wantMsg != "" && !strings.Contains(body, tc.wantMsg) {
				t.Errorf("body missing %q, got %.300s", tc.wantMsg, body)
			}
		})
	}
}

// Timeline boolean rendering: submitted checkbox values render as ✓ (true) and
// × (false) with an accessible Yes/No description, while every other field keeps
// its literal value.
func TestTimelineRendersCheckboxBooleanGlyphs(t *testing.T) {
	r := newTestRenderer(t, nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tickets/1", nil)
	req.Header.Set("HX-Request", "true")
	data := detailData{View: &application.TicketView{Timeline: []application.TimelineItem{{
		Event: &domain.AuditEvent{},
		StepFields: []application.WorkflowResponseField{
			{Label: "Opt in", Kind: "checkbox", Value: "true"},
			{Label: "Opt out", Kind: "checkbox", Value: "false"},
			{Label: "Note", Kind: "short_text", Value: "plain text"},
		},
	}}}}
	r.Render(rec, req, "tickets_show", "timeline", data, http.StatusOK)
	body := rec.Body.String()
	for _, want := range []string{`role="img" aria-label="Yes">✓`, `role="img" aria-label="No">×`, "plain text"} {
		if !strings.Contains(body, want) {
			t.Errorf("timeline checkbox rendering missing %q, got: %s", want, body)
		}
	}
}

// getWithSaveFeedback replays a GET carrying the feedback flash cookie issued
// by a prior native (no-JS) mutation response, so the server-rendered toast
// can be asserted exactly as a real browser follow-up request receives it.
func (h *harness) getWithSaveFeedback(t *testing.T, path string, prior *httptest.ResponseRecorder) string {
	t.Helper()
	value := ""
	for _, c := range prior.Result().Cookies() {
		if c.Name == saveFeedbackCookie {
			value = c.Value
		}
	}
	if value == "" {
		t.Fatalf("prior response issued no %s cookie", saveFeedbackCookie)
	}
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Cookie", sessionCookie+"="+h.adminSession.ID+"; "+saveFeedbackCookie+"="+value)
	rec := httptest.NewRecorder()
	h.mw.Wrap(h.mux).ServeHTTP(rec, req)
	return rec.Body.String()
}

// ==== Reuse a workflow by cloning it into another category ====
//
// The route copies the SOURCE category's current version into a NEW version of
// the TARGET through the same guarded save, so a clone is a save like any other
// (S3) and the target's earlier versions stay intact.
func TestCategoryWorkflowClone_ControlRendersPublishedSources(t *testing.T) {
	h := newHarness(t)
	source, err := h.categories.Create(t.Context(), "Reusable source")
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	h.publishWorkflow(t, source.ID, simplePersonStepDef())
	// A category nobody saved has no version, so it is no clone source (S3).
	if _, err := h.categories.Create(t.Context(), "Unsaved source"); err != nil {
		t.Fatalf("create unsaved source: %v", err)
	}
	target, err := h.categories.Create(t.Context(), "Clone target")
	if err != nil {
		t.Fatalf("create target: %v", err)
	}

	body := h.get(t, builderPath(target.ID), false).Body.String()
	for _, want := range []string{
		`action="/categories/` + strconv.FormatInt(target.ID, 10) + `/workflow/clone"`,
		`name="source_category_id"`,
		`<option value="` + strconv.FormatInt(source.ID, 10) + `">Reusable source</option>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("clone control must contain %q, got: %s", want, body)
		}
	}
	if strings.Contains(body, `>Unsaved source</option>`) {
		t.Error("a category without a saved workflow must not be offered as a clone source")
	}
	if strings.Contains(body, `>`+target.Name+`</option>`) {
		t.Error("the page's own category must not be offered as a clone source")
	}
}

func TestCategoryWorkflowClone_SavesANewVersionOfTheTarget(t *testing.T) {
	h := newHarness(t)
	source, err := h.categories.Create(t.Context(), "Reusable source")
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	sourceDef := domain.WorkflowDefinition{personStep("Follow the source instructions")}
	h.saveWorkflow(t, source.ID, sourceDef, domain.OnFinishClose)
	target, err := h.categories.Create(t.Context(), "Clone target")
	if err != nil {
		t.Fatalf("create target: %v", err)
	}

	rec := h.postForm(t, builderPath(target.ID)+"/clone", url.Values{"source_category_id": {strconv.FormatInt(source.ID, 10)}}, false)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("clone status = %d, want 303 (body %.400s)", rec.Code, rec.Body.String())
	}
	versionNo, cloned, onFinish := currentWorkflowVersion(t, h, target.ID)
	if versionNo != 1 {
		t.Errorf("target version = %d, want 1", versionNo)
	}
	if onFinish != domain.OnFinishClose {
		t.Errorf("cloned on_finish = %q, want close", onFinish)
	}
	clonedCanonical, err := cloned.MarshalCanonical()
	if err != nil {
		t.Fatalf("canonical cloned: %v", err)
	}
	sourceCanonical, err := sourceDef.MarshalCanonical()
	if err != nil {
		t.Fatalf("canonical source: %v", err)
	}
	if string(clonedCanonical) != string(sourceCanonical) {
		t.Errorf("cloned definition = %s, want %s", clonedCanonical, sourceCanonical)
	}
	// Cloning again adds ANOTHER version; the target keeps its first one.
	rec = h.postForm(t, builderPath(target.ID)+"/clone", url.Values{"source_category_id": {strconv.FormatInt(source.ID, 10)}}, false)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("second clone status = %d, want 303 (body %.400s)", rec.Code, rec.Body.String())
	}
	if got := workflowVersionCount(t, h, target.ID); got != 2 {
		t.Errorf("versions after second clone = %d, want 2", got)
	}
	if versionNo, _, _ = currentWorkflowVersion(t, h, target.ID); versionNo != 2 {
		t.Errorf("current version after second clone = %d, want 2", versionNo)
	}
}

func TestCategoryWorkflowClone_RefusesAnUnpublishedSource(t *testing.T) {
	h := newHarness(t)
	source, err := h.categories.Create(t.Context(), "Empty source")
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	target, err := h.categories.Create(t.Context(), "Clone target")
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	rec := h.postForm(t, builderPath(target.ID)+"/clone", url.Values{"source_category_id": {strconv.FormatInt(source.ID, 10)}}, false)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("refused clone status = %d, want 422 (body %.400s)", rec.Code, rec.Body.String())
	}
	if got := workflowVersionCount(t, h, target.ID); got != 0 {
		t.Errorf("a refused clone must write nothing, versions = %d", got)
	}
	if !strings.Contains(rec.Body.String(), `id="clone-source"`) {
		t.Errorf("refused clone must re-render the builder with the clone control, got: %.1000s", rec.Body.String())
	}
}

// staleCloneStore is the store seam of a CONCURRENT editor: the first read of the
// TARGET's current version also saves a new version through the real store, so the
// clone's own expectation is already stale by the time it saves. Everything
// underneath is the real SQLite store with the real migrations; only the timing
// is made deterministic, which is the race the version guard exists for.
type staleCloneStore struct {
	application.WorkflowStore
	versions application.WorkflowVersionStore
	targetID int64
	saved    bool
}

func (s *staleCloneStore) GetCurrentVersion(ctx context.Context, categoryID int64) (*application.PublishedWorkflow, error) {
	current, err := s.versions.GetCurrentVersion(ctx, categoryID)
	if err != nil || s.saved || categoryID != s.targetID {
		return current, err
	}
	s.saved = true
	var expected int64
	if current != nil {
		expected = current.VersionNo
	}
	steps, err := domain.WorkflowDefinition{personStep("Another session saved this")}.MarshalCanonical()
	if err != nil {
		return nil, err
	}
	if _, _, err := s.WorkflowStore.SaveVersion(ctx, s.targetID, steps, domain.OnFinishLeaveOpen, expected, nil); err != nil {
		return nil, err
	}
	return current, nil
}

// TestCategoryWorkflowClone_StaleTargetReportsAConflict pins finding (a) of the
// save contract on the clone route: a clone whose target moved while the request
// was in flight is a CONFLICT (409) with the same feedback the save path gives,
// and it writes nothing.
func TestCategoryWorkflowClone_StaleTargetReportsAConflict(t *testing.T) {
	h := newHarness(t)
	source, err := h.categories.Create(t.Context(), "Reusable source")
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	h.saveWorkflow(t, source.ID, domain.WorkflowDefinition{personStep("Reuse me")}, domain.OnFinishLeaveOpen)
	target, err := h.categories.Create(t.Context(), "Clone target")
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	mux := http.NewServeMux()
	store := &staleCloneStore{
		WorkflowStore: h.store.WorkflowStore(),
		versions:      h.store.WorkflowVersionStore(),
		targetID:      target.ID,
	}
	NewCategoryWorkflowHandlers(h.categories, application.NewWorkflowService(store), h.desks, h.renderer).Register(mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, deskRequest(http.MethodPost, builderPath(target.ID)+"/clone",
		url.Values{"source_category_id": {strconv.FormatInt(source.ID, 10)}}, *h.admin))
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale clone status = %d, want 409 (body %.400s)", rec.Code, rec.Body.String())
	}
	// The concurrent save is the only version the target has: the refused clone
	// wrote nothing.
	if got := workflowVersionCount(t, h, target.ID); got != 1 {
		t.Errorf("a refused clone must write nothing, versions = %d, want 1", got)
	}
	body := rec.Body.String()
	for _, want := range []string{versionConflictMessage, "Someone else saved this"} {
		if !strings.Contains(body, want) {
			t.Errorf("409 response must contain %q, got: %.2000s", want, body)
		}
	}
	if strings.Contains(body, "Reuse me") {
		t.Errorf("409 must render the target's CURRENT version, not the source, got: %.2000s", body)
	}
}

// TestCategoryWorkflowBuilder_NoWhitespaceOnlyLines keeps the builder inside
// amendment 4's machine check: the page ships no whitespace-only line and no
// line ending in a space or tab.
func TestCategoryWorkflowBuilder_NoWhitespaceOnlyLines(t *testing.T) {
	for _, tc := range []struct {
		name string
		page string
		data any
	}{
		{"builder", "category_workflow", mobileBuilderPageData()},
		{"builder with conflict", "category_workflow", builderPageWithConflict()},
		{"builder with issues", "category_workflow", builderPageWithRefusedSubmission()},
	} {
		body := renderGolden(t, tc.page, "", tc.data, false)
		for lineNumber, line := range strings.Split(body, "\n") {
			if (line != "" && strings.TrimSpace(line) == "") || strings.HasSuffix(line, " ") || strings.HasSuffix(line, "\t") {
				t.Errorf("%s page has a whitespace-violating line %d: %q", tc.name, lineNumber+1, line)
			}
		}
	}
}

// TestCategoryWorkflowClone_ConcurrentClonesAnswer303Or409 (S3): N clones fired
// at one target with no saved version. The compare-and-set lets some apply; the
// rest must be 409 with the conflict feedback, never 500, and the versions that
// land are contiguous from 1.
func TestCategoryWorkflowClone_ConcurrentClonesAnswer303Or409(t *testing.T) {
	h := newHarness(t)
	source, err := h.categories.Create(t.Context(), "Reusable source")
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	h.saveWorkflow(t, source.ID, domain.WorkflowDefinition{personStep("Reuse me")}, domain.OnFinishLeaveOpen)
	target, err := h.categories.Create(t.Context(), "Clone target")
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	const workers = 10
	handler := h.mw.Wrap(h.mux)
	codes := make([]int, workers)
	bodies := make([]string, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			form := url.Values{"source_category_id": {strconv.FormatInt(source.ID, 10)}}
			req := httptest.NewRequest(http.MethodPost, builderPath(target.ID)+"/clone", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Cookie", sessionCookie+"="+h.adminSession.ID)
			rec := httptest.NewRecorder()
			<-start
			handler.ServeHTTP(rec, req)
			codes[i], bodies[i] = rec.Code, rec.Body.String()
		}()
	}
	close(start)
	wg.Wait()
	applied := 0
	for i, code := range codes {
		switch code {
		case http.StatusSeeOther:
			applied++
		case http.StatusConflict:
			if !strings.Contains(html.UnescapeString(bodies[i]), versionConflictMessage) {
				t.Errorf("refused clone must carry the conflict feedback, got: %.600s", bodies[i])
			}
		default:
			t.Fatalf("concurrent clone answered %d, want 303 or 409: %.600s", code, bodies[i])
		}
	}
	if applied == 0 {
		t.Fatal("no concurrent clone applied")
	}
	var distinct, minNo, maxNo int64
	if err := h.rawDB(t).QueryRowContext(t.Context(),
		"SELECT COUNT(DISTINCT version_no), MIN(version_no), MAX(version_no) FROM workflow_versions WHERE category_id=?", target.ID,
	).Scan(&distinct, &minNo, &maxNo); err != nil {
		t.Fatalf("version facts: %v", err)
	}
	if int(distinct) != applied || minNo != 1 || maxNo != distinct {
		t.Errorf("version ledger distinct=%d min=%d max=%d, want %d contiguous from 1", distinct, minNo, maxNo, applied)
	}
}

// TestCategoryWorkflowBuilder_DeskPickerShowsActiveMemberCounts (T7, S8): the
// routing picker states, per desk, how many members could actually take the
// step — the SAME eligibility the save gate applies (active agent, admin or
// root) — so an administrator sees an unstaffed desk BEFORE saving instead of
// meeting the refusal afterwards. The count travels beside the option's name,
// never inside it: the collapsed card's summary still reads the desk's name.
func TestCategoryWorkflowBuilder_DeskPickerShowsActiveMemberCounts(t *testing.T) {
	h := newHarness(t)
	empty, err := h.desks.Create(t.Context(), *h.admin, "Facilities")
	if err != nil {
		t.Fatalf("create empty desk: %v", err)
	}
	staffed, err := h.desks.Create(t.Context(), *h.admin, "General Support")
	if err != nil {
		t.Fatalf("create staffed desk: %v", err)
	}
	// The acting administrator is the only member who can take a step.
	h.staff(t, staffed.ID)
	// A membership the gate does not count: the member was deactivated after
	// joining, so the desk has one takeable member and one row in its list. The
	// picker must count the same way the save gate does. (A member cannot be
	// demoted to the user role — SQLite refuses it — but deactivation is real.)
	gone := h.createUser(t, "Gabe Gone", "gabe@tkt.test", "gabe-password")
	if err := h.desks.AddMember(t.Context(), *h.admin, staffed.ID, gone.ID); err != nil {
		t.Fatalf("add deactivated member: %v", err)
	}
	gone.Active = false
	if err := h.store.UserStore().Update(t.Context(), gone); err != nil {
		t.Fatalf("deactivate member: %v", err)
	}
	category, err := h.categories.Create(t.Context(), "Router request")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}

	rec := h.get(t, builderPath(category.ID), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("builder status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`data-desk-name="General Support">General Support · 1 member</option>`,
		`data-desk-name="Facilities">Facilities · no members</option>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the desk picker must state each desk's takeable members, missing %q in: %.2000s", want, body)
		}
	}
	if strings.Contains(body, "General Support · 2 members") {
		t.Errorf("a deactivated member must not be counted: %.2000s", body)
	}

	// The count is information, not a change of the save contract: routing to the
	// unstaffed desk is still refused exactly as before, and writes nothing.
	definition := domain.WorkflowDefinition{{
		Type:         domain.StepAssignToDesk,
		AssignToDesk: &domain.AssignToDeskStep{DeskID: empty.ID, Strategy: domain.StrategyClaim},
	}}
	refused := h.postForm(t, builderPath(category.ID), builderSaveForm(t, definition, domain.OnFinishLeaveOpen, 0), false)
	if refused.Code != http.StatusUnprocessableEntity {
		t.Fatalf("save to an unstaffed desk = %d, want 422 (body %.400s)", refused.Code, refused.Body.String())
	}
	if !strings.Contains(refused.Body.String(), "Facilities has no active members") {
		t.Errorf("the refusal must name the unstaffed desk, got: %.800s", refused.Body.String())
	}
	if versions := workflowVersionCount(t, h, category.ID); versions != 0 {
		t.Errorf("a refused save wrote %d versions, want 0", versions)
	}
}
