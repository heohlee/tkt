package httpadapter

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
	"github.com/heohlee/tkt/internal/i18n"
)

// The builder's per-step HTTP actions were removed together with the draft model
// (S3: saving IS publishing, one POST saves the whole definition). T3 rewrites the
// builder surface — client-side editing, one wire format, one save POST — and
// brings its action tests with it. What stays here is what did NOT move: the
// category badge composition, the step view vocabulary, the completion/runtime
// rendering, and the layout/markup contracts of the unchanged template.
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
		`class="page-title">Category workflow</h1>`,
		`<button class="page-action" type="submit" form="workflow-form" name="action" value="save">Save</button>`,
		`class="page-action page-action-primary" type="submit" form="workflow-form" name="action" value="publish">Publish</button>`,
		`<form method="post" action="/categories/`,
		`id="workflow-form"`,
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
	// Issue #380: the heading and the builder name the job already, so the
	// "one ordered path" subtitle is gone.
	if strings.Contains(body, "Build one ordered path for this category.") {
		t.Errorf("the workflow header must not carry the repeated subtitle, got: %s", body)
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

// These integration contracts intentionally exercise the public builder routes
// through the real SQLite-backed HTTP harness. The form's draft value is the
// complete ordered client draft; no server-side builder state is trusted.
func TestCategoryWorkflowBuilder_SafeGetAuthorizationAndIndex(t *testing.T) {
	h := newHarness(t)
	category, err := h.categories.Create(t.Context(), "Unconfigured")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	agent := h.createUser(t, "Agent", "workflow-agent@tkt.test", "s3cret-pass-12")
	path := "/categories/" + strconv.FormatInt(category.ID, 10) + "/workflow"

	deniedReq := httptest.NewRequest(http.MethodGet, path, nil).WithContext(context.WithValue(context.Background(), ctxKeyUser{}, agent))
	denied := httptest.NewRecorder()
	h.mux.ServeHTTP(denied, deniedReq)
	if denied.Code != http.StatusForbidden && denied.Code != http.StatusSeeOther {
		t.Fatalf("agent GET status = %d, want 403 or existing redirect denial", denied.Code)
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
		{"saved, first version", application.WorkflowSummary{Version: 1}, "Workflow v1"},
		{"saved, later version", application.WorkflowSummary{Version: 3}, "Workflow v3"},
		{
			"cannot run outranks the version", application.WorkflowSummary{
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

// TestStructureLayout_CSSPinned pins the declarations the Catalog screen's OWN
// inline style block must carry. Since issue #387 the surface is one expandable
// tree, so the pins are the tree's contract: indentation per level, a disclosure
// affordance, the health badges, the current-row mark and the mobile rules that
// keep the category's second line readable without horizontal overflow.
//
// TestGoldenStylesheet freezes both the shared and catalog-specific blocks. These
// explicit pins also document the critical layout contracts independently of the
// byte-level snapshot.
func TestStructureLayout_CSSPinned(t *testing.T) {
	h := newHarness(t)
	body := h.get(t, "/categories", false).Body.String()
	for _, want := range []string{
		// The tree is one panel: a card with a hairline, never three columns.
		".catalog-tree{border:1px solid var(--line);border-radius:12px;background:var(--card);",
		// Depth is drawn by nested indentation that stops past level 4, so a deep
		// folder tree stays readable (issue #484).
		".catalog-folder-tree .catalog-tree-list .catalog-tree-list{padding-left:24px}",
		`.catalog-folder-tree [data-depth="4"] .catalog-tree-list{padding-left:0}`,
		// The disclosure is a button with a drawn chevron; its expanded state flips
		// the mark instead of swapping a glyph, so the copy stays in the catalogue.
		".catalog-disclosure[aria-expanded=false] .catalog-disclosure-mark{transform:rotate(-45deg)",
		// Health is a badge pair, and amber is reserved for the two states that need
		// action (no agents, no workflow): neutralising either destroys the signal.
		".catalog-badge-ok{background:var(--green-soft);color:var(--green)}",
		".catalog-badge-warn{background:var(--amber-soft);color:var(--amber)}",
		// A legacy selection marks the row; it never filters the tree.
		".catalog-tree-row[aria-current=true]{background:var(--accent-soft);box-shadow:inset 3px 0 0 var(--accent)",
		// The catalog reuses the `users-root` shell class, and users.css gives the
		// first table cell 46%. The tree's rows are flex rows, so the narrow-viewport
		// rule that matters is the one that lets a category's health wrap to a second
		// line instead of forcing horizontal scroll.
		".catalog-tree-row-folder,.catalog-tree-row-category{flex-wrap:wrap;column-gap:8px;row-gap:5px}",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the catalog screen's inline styles must contain %q", want)
		}
	}
}

func TestCategoryWorkflowStatusBadge_UsesExactCategoryRow(t *testing.T) {
	// The fixture mirrors the rendered table row: the name is a link in the first
	// cell and the status is its own cell.
	const body = `<li class="catalog-tree-node catalog-tree-category" data-catalog-id="1"><a class="catalog-node-name catalog-category-link" href="/categories/1/workflow">Target category</a><span class="catalog-badge catalog-badge-neutral">Draft</span></li><li class="catalog-tree-node catalog-tree-category" data-catalog-id="2"><a class="catalog-node-name catalog-category-link" href="/categories/2/workflow">Other category</a><span class="catalog-badge catalog-badge-ok">Workflow v1</span></li>`

	// The point of the test is that a broad substring must not be able to satisfy
	// it: "Published" occurs elsewhere in the body, and the extraction must still
	// return THIS category's own status.
	if !strings.Contains(body, "Workflow v1") {
		t.Fatal("fixture must contain a Workflow v1 substring a broad assertion could be fooled by")
	}
	if got := categoryStatusBadge(t, body, "Target category"); got != "Draft" {
		t.Errorf("Target category status = %q, want Draft", got)
	}
}

// personStep builds the ONE person step the model has (S4): a form step for the
// current assignee carrying instructions and no fields.
func personStep(instructions string) domain.WorkflowStep {
	return domain.WorkflowStep{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorAssignee, Instructions: instructions}}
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

func TestCategoryWorkflowBuilder_NodeSummaryIsNotClipped(t *testing.T) {
	body := renderGolden(t, "category_workflow", "", mobileBuilderPageData(), false)
	style := extractStyleBlock(t, body)
	rule := cssRuleForSelectors(style, ".workflow-step-summary")
	if rule == "" {
		t.Fatal(".workflow-step-summary must be styled")
	}
	for _, gone := range []string{"text-overflow:ellipsis", "white-space:nowrap", "overflow:hidden"} {
		if strings.Contains(rule, gone) {
			t.Errorf(".workflow-step-summary must not clip its text, found %q in: %s", gone, rule)
		}
	}
	if !strings.Contains(rule, "overflow-wrap:anywhere") {
		t.Errorf(".workflow-step-summary must wrap long words instead of clipping, got: %s", rule)
	}
	// The card no longer pins the summary to a rigid width.
	card := cssRuleForSelectors(style, ".workflow-step-card")
	if strings.Contains(card, "flex:0 0 198px") {
		t.Errorf(".workflow-step-card must not keep the fixed width that forced truncation, got: %s", card)
	}
}

// TestWorkflowStepViewsNodeVocabulary triangulates issue #249 across the
// closed step set from domain/workflow.go: each kind names its actor, and only
// routing and the terminals change the ticket state.
func TestWorkflowStepViewsNodeVocabulary(t *testing.T) {
	desks := []domain.Desk{{ID: 7, Name: "Billing"}}
	for _, tc := range []struct {
		name        string
		step        domain.WorkflowStep
		wantActor   string
		wantOutcome string
	}{
		{"form for the requester", domain.WorkflowStep{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorRequester, Fields: []domain.FormField{{Key: "k", Label: "L", Kind: domain.FieldShortText}}}}, "Requester", ""},
		{"form for the assignee", domain.WorkflowStep{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorAssignee, Fields: []domain.FormField{{Key: "k", Label: "L", Kind: domain.FieldShortText}}}}, "Assignee", ""},
		{"claim routes to the desk members", domain.WorkflowStep{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: 7, Strategy: domain.StrategyClaim}}, "Members of Billing", "In progress"},
		{"least loaded routes automatically", domain.WorkflowStep{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: 7, Strategy: domain.StrategyLeastLoaded}}, "Automatic", "In progress"},
		{"manual task is assignee work", personStep("Do it"), "Assignee", ""},
		{"resolve is automatic", domain.WorkflowStep{Type: domain.StepResolve}, "Automatic", "Resolved"},
		{"close resolves then closes", domain.WorkflowStep{Type: domain.StepClose}, "Automatic", "Resolved, then closed"},
		{"an unknown kind claims no actor", domain.WorkflowStep{Type: domain.StepType("unknown")}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			views := workflowStepViews(domain.WorkflowDefinition{tc.step}, 0, desks)
			tr := i18n.New(i18n.English)
			gotActor, gotOutcome := resolveMsg(tr, views[0].Actor), resolveMsg(tr, views[0].Outcome)
			if gotActor != tc.wantActor || gotOutcome != tc.wantOutcome {
				t.Fatalf("actor/outcome = %q/%q, want %q/%q", gotActor, gotOutcome, tc.wantActor, tc.wantOutcome)
			}
		})
	}
}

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

// formOpenTag extracts the full opening <form ...> tag of the builder form.
func formOpenTag(t *testing.T, body string) string {
	t.Helper()
	idx := strings.Index(body, `<form method="post" action="/categories/`)
	if idx < 0 {
		t.Fatalf("builder must render a form, got: %s", body)
	}
	end := strings.Index(body[idx:], ">")
	if end < 0 {
		t.Fatalf("builder form opening tag unterminated")
	}
	return body[idx : idx+end+1]
}

// ActionsWithIndexes proves each mutable server action applies on the submitted
// draft using explicit numeric step/field indexes and persists the result.
func addOptionButton(t *testing.T, body, stepType string) string {
	t.Helper()
	marker := "?add_step_type=" + stepType + `"`
	i := strings.Index(body, marker)
	if i < 0 {
		return "(marker not found)"
	}
	start := strings.LastIndex(body[:i], "<button")
	end := strings.Index(body[i:], "</button>")
	if start < 0 || end < 0 {
		return body[i:]
	}
	return body[start : i+end+len("</button>")]
}

// TestCategoryWorkflowBuilder_MobileStyles_WrapNarrow is the rendered-style
// regression for the Playwright-proven 390px overflow (document width 418px:
// .workflow-step-head .row-actions ended at x=418 without wrapping and the
// builder form/ol overflowed). Layout cannot be measured in Go, so the
// regression freezes the CSS contract the real browser needs: the shared
// embedded stylesheet must configure a max-width:640 mobile layout where
// builder headers/action rows wrap or stack, the step type control can
// shrink, the mobile rail/nav cannot impose a residual min-content width,
// and buttons stay keyboard-accessible (wrapped, never hidden).
func TestCategoryWorkflowBuilder_MobileStyles_WrapNarrow(t *testing.T) {
	body := renderGolden(t, "category_workflow", "", mobileBuilderPageData(), false)
	style := extractStyleBlock(t, body)
	mobile := extractMediaBlock(t, style, "max-width:640px")
	if mobile == "" {
		t.Fatal("shared styles must define the max-width:640 mobile block")
	}

	// The Playwright evidence named .workflow-step-head .row-actions ending at
	// x=418 without wrapping. Every builder header/action row must wrap or
	// stack under 640px, the type control must be able to shrink, and the
	// mobile rail/nav must not impose a residual min-content width.
	for _, tc := range []struct {
		name string
		sel  string
		decl string
	}{
		{"builder head wraps", ".workflow-builder-head{", "flex-wrap:wrap"},
		{"editor head wraps", ".workflow-editor-head{", "flex-wrap:wrap"},
		{"the sequence stacks above the editor", ".workflow-rail-wrap{", "border-bottom:1px solid var(--line)"},
		{"field rows stack in mobile grid", ".workflow-field-row{", "grid-template-columns:1fr 44px"},
	} {
		if !cssRuleDeclares(mobile, tc.sel, tc.decl) {
			t.Errorf("max-width:640 block must declare %s on %s", tc.decl, tc.name)
		}
	}
	// The shell (issue #377) owns its own narrow block: the sidebar leaves the
	// flow as a drawer and the tab bar takes over, so no chrome imposes a
	// residual min-content width on the builder.
	shell := extractMediaBlock(t, style, "width <= 640px")
	if shell == "" {
		t.Fatal("shared styles must define the shell's width <= 640px block")
	}
	if !cssRuleDeclares(shell, ".sidebar,.sidebar-collapsed .sidebar{", "position:fixed") {
		t.Error("the narrow shell block must take the sidebar out of the flow as a drawer")
	}
	if !cssRuleDeclares(shell, ".shell,.sidebar-collapsed .shell{", "grid-template-columns:1fr") {
		t.Error("the narrow shell block must give the content the whole width")
	}

	// Keyboard accessibility: wrapping keeps controls visible and focusable —
	// nothing in the mobile block may hide controls, and the global
	// :focus-visible outline contract must survive. The sign-in presentation
	// panel is the one exception, and it is content rather than a control: S9
	// (issue #383) requires it to collapse to a strip on a phone, so its steps,
	// highlights and footer are hidden there while every form control stays.
	controls := mobile
	// Category SLA replaces the redundant column headings with visible labels
	// on each stacked mobile field (issue #395); these are content, not controls.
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

	// Desktop is untouched: the base flex rules stay as-is (wrap only under
	// 640px — no redesign).
	if !cssRuleDeclares(style, ".workflow-editor-head{", "display:flex") {
		t.Error("desktop editor flex layout must remain defined")
	}
}

// TestCategoryWorkflowBuilder_AddOptionDisabledConvention pins issue #251's
// disabled-state styling. The add-step option buttons carry no .btn class, so
// the repository's one disabled convention (.btn[disabled]{opacity:.5;
// cursor:not-allowed}) never reached them and they fell back to the browser's
// own greyed look. CSS has no other automated guard here, so the rule is
// pinned literally; the enabled rule must stay byte-for-byte untouched so the
// enabled options do not change.
func TestCategoryWorkflowBuilder_AddOptionDisabledConvention(t *testing.T) {
	body := renderGolden(t, "category_workflow", "", mobileBuilderPageData(), false)
	style := extractStyleBlock(t, body)
	const disabledRule = `.workflow-add-options button[disabled]{opacity:.5;cursor:not-allowed}`
	if !strings.Contains(style, disabledRule) {
		t.Errorf("add-step options must reuse the repository's disabled convention, missing %q", disabledRule)
	}
	const enabledRule = `.workflow-add-options button{justify-content:flex-start;width:100%}`
	if !strings.Contains(style, enabledRule) {
		t.Errorf("the enabled add-step option rule must stay unchanged, missing %q", enabledRule)
	}
}

// mobileBuilderPageData builds a full builder-page fixture exercising the
// manual-task and assign-to-desk step controls so the rendered page carries
// the shared stylesheet and the complete builder markup. The asset flags match
// the real builder render (handlers_category_workflows.go:440), so the golden
// snapshot of this page mirrors what an admin sees.
func mobileBuilderPageData() workflowBuilderData {
	ana := domain.User{ID: 1, Name: "Ana Torres", Email: "ana@example.com", Active: true, Role: domain.RoleAdmin, CreatedAt: goldenT0}
	return workflowBuilderData{
		pageData: pageData{
			NavActive:            "categories",
			CurrentUser:          ana,
			CanManageUsers:       true,
			CanManageCategories:  true,
			CanManageDesks:       true,
			PageFoundationAssets: true,
			WorkflowAssets:       true,
		},
		CategoryID: 1,
		Draft: domain.WorkflowDefinition{
			personStep("Triage and answer the ticket."),
			{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: 1, Strategy: domain.StrategyClaim}},
		},
		Desks:     []domain.Desk{{ID: 1, Name: "Support", CreatedAt: goldenT0}},
		Live:      "Use Up and Down to change a step position.",
		FocusStep: -1,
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
		{domain.StepForm, "Ask for information"},
	} {
		if got := workflowTypeLabel(tc.typ); got != tc.label {
			t.Errorf("workflowTypeLabel(%s) = %q, want %q", tc.typ, got, tc.label)
		}
	}
}

// TestWorkflowEditorHeadCarriesNoTypeHelp proves the editor head is its heading
// alone: no paragraph follows it, and none of the retired explanations renders
// for any kind the picker offers.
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

// TypedAddTerminalProtection freezes scenario protection: a draft that already
// contains a terminal step keeps the two terminal kinds visible but disabled,
// each carrying the reason, and offers no insertion position after the final
// step, and crafted add requests leave the draft unchanged; the terminal keeps
// its Final badge and removal guard.
func TestCategoryWorkflowBuilder_DragResponsiveCSS(t *testing.T) {
	body := renderGolden(t, "category_workflow", "", mobileBuilderPageData(), false)
	style := extractStyleBlock(t, body)
	mobile := extractMediaBlock(t, style, "max-width:640px")
	for _, tc := range []struct {
		name, sel, decl string
	}{
		{"the sequence keeps no scroll container", ".workflow-step-rail{", "overflow:visible"},
		{"indicator stays inside the rail", ".workflow-drag-indicator{", "pointer-events:none"},
		{"indicator hidden until a drag starts", ".workflow-drag-indicator{", "display:none"},
		{"grip compacts on narrow screens", ".workflow-drag-handle{", "flex-basis:20px"},
	} {
		if tc.sel == ".workflow-drag-handle{" {
			if !cssRuleDeclares(mobile, tc.sel, tc.decl) {
				t.Errorf("max-width:640 block must declare %s on %s", tc.decl, tc.name)
			}
		} else if !cssRuleDeclares(style, tc.sel, tc.decl) {
			t.Errorf("%s must stay declared: %s on %s", tc.name, tc.decl, tc.sel)
		}
	}
	// The grip inherits the document's vendored Inter family instead of a bare
	// generic sans-serif, which bypassed the embedded face entirely.
	gripRule := cssRuleForSelectors(style, ".workflow-drag-handle")
	if !strings.Contains(gripRule, "font-family:inherit") {
		t.Errorf("grip must inherit the vendored family, got: %s", gripRule)
	}
	if strings.Contains(gripRule, "sans-serif") {
		t.Errorf("grip must not declare a non-vendored generic family, got: %s", gripRule)
	}
}

// Checkbox semantics (#317): a Checkbox field CAN be Required, and Required on
// a checkbox means "must be ticked" — the only answer it can carry. The Required
// control is rendered for a checkbox field too, labelled with that meaning,
// while every other kind keeps the bare "Required". Saving a checked control
// persists Required = true; an unchecked one persists Required = false. The
// field row keeps the actions cell (with the field menu) in a fixed upper-right
// slot.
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
		{"required unticked", true, false, http.StatusUnprocessableEntity, "Step 1: agree must be ticked"},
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

// ==== Reuse a workflow by cloning it into another category (issue #257) ====
//
// The route copies the SOURCE category's PUBLISHED workflow into the TARGET
// category's DRAFT, authorized by the existing category-management capability
// (CapWorkflowAuthor belongs to issue #255 and is deliberately not invented
// here). When the target already has a draft the clone is REFUSED with a
// comprehensible message and the target's bytes are left EXACTLY as they were
// — no merge, no overwrite — and cloning never publishes.
func TestCategoryWorkflowClone_ControlRendersPublishedSources(t *testing.T) {
	h := newHarness(t)
	source, err := h.categories.Create(t.Context(), "Reusable source")
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	h.publishWorkflow(t, source.ID, simpleManualDef())
	// A category nobody saved has no version, so it is no clone source (S3).
	if _, err := h.categories.Create(t.Context(), "Unsaved source"); err != nil {
		t.Fatalf("create unsaved source: %v", err)
	}
	target, err := h.categories.Create(t.Context(), "Clone target")
	if err != nil {
		t.Fatalf("create target: %v", err)
	}

	body := h.get(t, "/categories/"+strconv.FormatInt(target.ID, 10)+"/workflow", false).Body.String()
	for _, want := range []string{
		`action="/categories/` + strconv.FormatInt(target.ID, 10) + `/workflow/clone"`,
		`name="source_category_id"`,
		`<option value="` + strconv.FormatInt(source.ID, 10) + `">Reusable source</option>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("clone control must contain %q, got: %s", want, body)
		}
	}
	if strings.Contains(body, `>Draft only source</option>`) {
		t.Error("a category without a published workflow must not be offered as a clone source")
	}
	if strings.Contains(body, `>`+target.Name+`</option>`) {
		t.Error("the page's own category must not be offered as a clone source")
	}
}

// TestCategoryWorkflowBuilder_StaleDraftRevisionIsRefused is the HTTP-layer
// falsification test for issue #254. Two tabs loaded the same category at the
// same revision; tab A saves, and tab B — still carrying the older revision —
// must be refused with 409 instead of silently overwriting tab A's work. The
// refusal re-renders the CURRENT draft and revision with a message that says
// what happened.
