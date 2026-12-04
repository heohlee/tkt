package httpadapter

import (
	"encoding/json"
	"html"
	"strings"
	"testing"

	"github.com/heohlee/tkt/internal/domain"
	"github.com/heohlee/tkt/internal/i18n"
)

// The chosen design (S8, artboard 02 "Single column cards") is ONE vertical list
// of expandable step cards edited in place, the ending as a closing card outside
// the list, and a sticky save bar carrying the save state. Go cannot measure
// layout, so these tests freeze the contract the browser needs: the rendered
// structure, the class names the stylesheet scopes, the copy every control
// reads, and the payload the page serializes.

// builderPageData is the frozen builder payload for one locale. The steps come
// from the SAME projection the handler uses and the browser vocabulary from the
// same catalogue, so a snapshot cannot drift from the real view model.
func builderPageData(locale string) workflowBuilderData {
	ana := domain.User{ID: 1, Name: "Ana Torres", Email: "ana@example.com", Active: true, Role: domain.RoleAdmin, CreatedAt: goldenT0}
	desks := []deskOption{{Desk: domain.Desk{ID: 1, Name: "Support", CreatedAt: goldenT0}, OptionText: "Support · 1 member"}}
	definition := domain.WorkflowDefinition{
		{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: 1, Strategy: domain.StrategyLeastLoaded}},
		personStep("Verify connectivity"),
		{Type: domain.StepForm, Form: &domain.FormStep{
			Actor:        domain.FormActorRequester,
			Instructions: "Describe what you need",
			Fields: []domain.FormField{
				{Key: "laptop", Label: "Laptop model", Kind: domain.FieldShortText, Required: true},
				{Key: "notes", Label: "What they need it for", Kind: domain.FieldLongText, Required: true},
				{Key: "dock", Label: "Needs a dock", Kind: domain.FieldCheckbox},
			},
		}},
	}
	translator := i18n.New(locale)
	defJSON, err := json.Marshal(definition)
	if err != nil {
		panic(err)
	}
	copyJSON, err := json.Marshal(builderCopy(translator))
	if err != nil {
		panic(err)
	}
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
		CategoryID:      1,
		CategoryName:    "Laptop request",
		Steps:           workflowStepViews(translator, definition, 0, desks),
		Desks:           desks,
		OnFinish:        domain.OnFinishResolve,
		DefinitionJSON:  string(defJSON),
		ExpectedVersion: 7,
		VersionNo:       7,
		SavedBy:         "Ana Ruiz",
		SavedAt:         formatDisplayTime(goldenT0),
		CopyJSON:        templateHTML(copyJSON),
		BlankAssign:     blankStepView(translator, domain.StepAssignToDesk, desks),
		BlankForm:       blankStepView(translator, domain.StepForm, desks),
		BlankField:      domain.FormField{Key: "", Kind: domain.FieldShortText},
		CloneSources:    []domain.Category{{ID: 2, Name: "Printer support", CreatedAt: goldenT0}, {ID: 3, Name: "Account access", CreatedAt: goldenT0}},
	}
}

// mobileBuilderPageData is the English builder fixture every snapshot and
// catalogue test renders.
func mobileBuilderPageData() workflowBuilderData { return builderPageData(i18n.English) }

// builderPageWithConflict is the 409 page (S3): it renders the STORED version
// with the notice that the submitted copy was not saved. A conflict is not a
// validation finding, so nothing on the page blocks saving: the save bar stays
// clean and only the next edit makes it dirty.
func builderPageWithConflict() workflowBuilderData {
	data := builderPageData(i18n.English)
	data.Notice = versionConflictMessage
	return data
}

// builderPageWithConflictSpanish is the same 409 page on a Spanish instance: the
// notice follows the instance language, and it still never names a version.
func builderPageWithConflictSpanish() workflowBuilderData {
	data := builderPageData(i18n.Spanish)
	data.Notice = i18n.T(i18n.Spanish, versionConflictKey)
	return data
}

// builderPageWithRefusedSubmission is the 422 page: the definition it renders is
// the operator's own refused submission, which the server did NOT store. The
// stored version stays behind it, so Save must remain reachable and the leave
// guard must arm — otherwise the refused edit is lost by the next navigation.
// Its findings are one step's own and one that belongs to the document, so the
// page-level banner keeps its own coverage.
func builderPageWithRefusedSubmission() workflowBuilderData {
	data := builderPageData(i18n.English)
	for i := range data.Steps {
		data.Steps[i].Selected = i == 1
	}
	data.Steps[1].Issues = []string{"Step 2: add instructions or at least one field"}
	data.Steps[1].IssueCount = 1
	data.PageIssues = []domain.WorkflowValidationIssue{{
		Step: 0, Field: "on_finish", Message: `unknown on-finish setting "whenever"`,
	}}
	data.IssueCount = 2
	data.Unsaved = true
	return data
}

// TestWorkflowBuilderCardListLayout pins the approved composition: one vertical
// list of step cards, the ending as a CLOSING CARD OUTSIDE the list, and the
// sticky save bar last, all inside the single builder form.
func TestWorkflowBuilderCardListLayout(t *testing.T) {
	body := renderGolden(t, "category_workflow", "", mobileBuilderPageData(), false)

	formStart := strings.Index(body, `id="workflow-form"`)
	formEnd := strings.Index(body[formStart:], "</form>") + formStart
	listStart := strings.Index(body, `class="workflow-step-list"`)
	listEnd := strings.Index(body[listStart:], "</ol>") + listStart
	finish := strings.Index(body, `class="workflow-finish"`)
	saveBar := strings.Index(body, `class="workflow-save-bar"`)
	switch {
	case formStart < 0 || formEnd < formStart:
		t.Fatalf("builder must render one form, got: %.600s", body)
	case listStart < 0 || listEnd < listStart:
		t.Fatalf("builder must render the step list, got: %.600s", body)
	case finish < 0 || saveBar < 0:
		t.Fatalf("builder must render the ending card and the save bar, got: %.600s", body)
	case !(formStart < listStart && listEnd < finish && finish < saveBar && saveBar < formEnd):
		t.Errorf("order must be form > step list > ending card > save bar > /form, got form=%d list=[%d,%d] finish=%d save=%d end=%d",
			formStart, listStart, listEnd, finish, saveBar, formEnd)
	}
	if got := strings.Count(body[:listEnd], `data-workflow-card data-step-type=`); got != 3 {
		t.Errorf("the list must hold every step once, got %d cards", got)
	}
	// The ending is a workflow setting, not a step: it lives outside the list.
	if finish < listEnd {
		t.Errorf("the ending card must stay outside the step list, got finish=%d listEnd=%d", finish, listEnd)
	}
	// Add step offers exactly the two kinds the model has.
	for _, want := range []string{
		`data-workflow-add="assign_to_desk">Send to a desk</button>`,
		`data-workflow-add="form">Ask a person</button>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the add-step control must offer %q, got: %.1200s", want, body)
		}
	}
	// Reuse a workflow is its own form, outside the builder form, so choosing a
	// source can never look like an unsaved step edit.
	clone := strings.Index(body, `/workflow/clone"`)
	if clone < 0 || clone > formStart {
		t.Errorf("the clone form must render outside the builder form, got clone=%d form=%d", clone, formStart)
	}
	if got := strings.Count(body, `<form`); got < 2 {
		t.Errorf("the clone control must be a form of its own, got %d forms", got)
	}
}

// TestWorkflowBuilderReservesRoomForTheSaveBar pins L48 item 5: the save bar is
// sticky, so the form reserves its height under the list and every tail element
// scrolls its own height clear of it, at both widths. The Playwright suite
// measures the real geometry; this pin keeps the reservation from being dropped
// silently.
func TestWorkflowBuilderReservesRoomForTheSaveBar(t *testing.T) {
	body := renderGolden(t, "category_workflow", "", mobileBuilderPageData(), false)
	for _, want := range []string{
		`.workflow-form{display:flex;flex-direction:column;gap:10px;max-width:920px;padding-bottom:72px}`,
		`.workflow-form :is(a,button,input,select,summary),.workflow-step-card,.workflow-add,.workflow-finish{scroll-margin-bottom:80px}`,
		`.workflow-form{padding-bottom:104px}`,
		`.workflow-form :is(a,button,input,select,summary),.workflow-step-card,.workflow-add,.workflow-finish{scroll-margin-bottom:120px}`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the builder must reserve room for its sticky save bar: missing %q", want)
		}
	}
}

// TestWorkflowBuilderSavedFacts proves the page header states who saved the
// workflow and when, in ONE line (S9): the admin never reads a version number,
// while the save still carries the version it was based on underneath.
func TestWorkflowBuilderSavedFacts(t *testing.T) {
	body := renderGolden(t, "category_workflow", "", mobileBuilderPageData(), false)
	for _, want := range []string{
		`data-workflow-saved-by>Saved by Ana Ruiz · 10:00 · 06-08-2026</span>`,
		`data-workflow-save disabled>Save</button>`,
		// The versioned save contract is untouched: the page still carries the
		// version the save must be based on.
		`name="expected_version" value="7"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the saved facts must contain %q, got: %.1600s", want, body)
		}
	}
	// The header states who saved it, not the editing state: the save bar already
	// carries the dirty/blocked/saved state, so a second badge would repeat it.
	if strings.Contains(body, "data-workflow-dirty") {
		t.Errorf("the header must not repeat the save bar's dirty state, got: %.1600s", body)
	}
}

// TestWorkflowBuilderShowsNoVersionNumbers is S9: no version number reaches the
// operator anywhere on the builder, in either language and in every state the
// page renders, while the versioned save contract stays exactly as it was. The
// check reads the page as a reader does — the markup with its elements, and
// therefore every attribute and inline stylesheet, removed — so the internal
// version identifiers (expected_version, data-workflow-version) stay invisible
// to it, exactly as they are to the operator.
func TestWorkflowBuilderShowsNoVersionNumbers(t *testing.T) {
	empty := func(locale string) workflowBuilderData {
		data := builderPageData(locale)
		data.Steps = nil
		data.VersionNo = 0
		data.SavedBy = ""
		data.SavedAt = ""
		data.ExpectedVersion = 0
		data.DefinitionJSON = "[]"
		return data
	}
	for _, tc := range []struct {
		name   string
		locale string
		data   workflowBuilderData
		want   []string
	}{
		{
			name:   "saved builder",
			locale: i18n.English,
			data:   mobileBuilderPageData(),
			want:   []string{"Saved by Ana Ruiz · 10:00 · 06-08-2026", "Save", "Saved"},
		},
		{
			name:   "conflict page",
			locale: i18n.English,
			data:   builderPageWithConflict(),
			want: []string{
				"Someone else saved this workflow while you were editing.",
				"Your change was not saved; the latest workflow is shown below.",
			},
		},
		{
			name:   "never-saved category",
			locale: i18n.English,
			data:   empty(i18n.English),
			want:   []string{"Not saved yet", "Save"},
		},
		{
			name:   "Spanish saved builder",
			locale: i18n.Spanish,
			data:   builderPageData(i18n.Spanish),
			want:   []string{"Guardado por Ana Ruiz", "Guardar", "Guardado", "Reemplaza este flujo."},
		},
		{
			name:   "Spanish conflict page",
			locale: i18n.Spanish,
			data:   builderPageWithConflictSpanish(),
			want:   []string{"Otra sesión guardó este flujo mientras lo editabas.", "abajo se muestra el flujo actual."},
		},
		{
			name:   "Spanish never-saved category",
			locale: i18n.Spanish,
			data:   empty(i18n.Spanish),
			want:   []string{"Todavía no se guardó", "Guardar"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := renderLocalized(t, tc.locale, "category_workflow", "", tc.data)
			visible := stripTags(body)
			for _, want := range tc.want {
				if !strings.Contains(visible, want) {
					t.Errorf("the page must show %q, got: %.2000s", want, visible)
				}
			}
			// "version" (English) and "versión" (Spanish) name the same thing a
			// reader would see; neither may survive anywhere on the page.
			lower := strings.ToLower(visible)
			if strings.Contains(lower, "version") {
				t.Errorf("the page must not name a version, got: %.2000s", visible)
			}
			if strings.Contains(lower, "versión") {
				t.Errorf("the page must not name a versión, got: %.2000s", visible)
			}
		})
	}
}

// TestWorkflowBuilderEndingCard proves the ending is one setting of the
// workflow, offered as three choices, with the stored one selected.
func TestWorkflowBuilderEndingCard(t *testing.T) {
	body := renderGolden(t, "category_workflow", "", mobileBuilderPageData(), false)
	for _, want := range []string{
		`>When the workflow ends<`,
		`name="on_finish" value="leave_open"> Leave open`,
		`name="on_finish" value="resolve" checked> Resolve the ticket`,
		`name="on_finish" value="close"> Close the ticket`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the ending card must render %q, got: %.1600s", want, body)
		}
	}
	// The ending card is one control and its title: the sentence explaining that
	// it is a setting (not a step) repeated what the card already shows.
	if strings.Contains(builderMarkup(t, body), "A workflow setting, not a step.") {
		t.Errorf("the ending card must not carry an explanatory helper line, got: %.1600s", body)
	}
	// No terminal STEP survives the model change.
	for _, gone := range []string{"Mark the ticket resolved", "Close the ticket"} {
		if strings.Contains(body, `data-step-type="resolve_ticket"`) || strings.Contains(body, `data-step-type="close_ticket"`) {
			t.Errorf("authored terminal steps are gone; %q must not render as a step", gone)
		}
	}
}

// TestWorkflowBuilderCopyStaysTerse pins the trimmed copy (L20): every helper
// line that repeated what its own control already says is gone, and the two
// sentences that stay say the one thing the operator cannot see themselves.
func TestWorkflowBuilderCopyStaysTerse(t *testing.T) {
	page := html.UnescapeString(renderGolden(t, "category_workflow", "", mobileBuilderPageData(), false))
	body := builderMarkup(t, page)
	for _, want := range []string{
		// The fields helper keeps the one fact the empty list does not show: a
		// person step with no fields is a plain task.
		`No fields: the person marks it done.`,
		// The save bar's clean state names the outcome only: the header already
		// states which version is live.
		`data-workflow-save-text>Saved</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the trimmed builder must render %q, got: %.4000s", want, body)
		}
	}
	for _, want := range []string{
		// The reuse control says what choosing a source does, without restating
		// that the steps come from another category (S9: no version either).
		`Replaces this workflow.`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the trimmed builder must render %q, got: %.4000s", want, page)
		}
	}
	for _, gone := range []string{
		"The ticket waits until this person answers.",
		"A step with no fields is a task: the person just marks it done.",
		"Copies its steps here and saves them as a new version. This workflow is replaced.",
		"with a new version.",
		// The header pill's sentence is gone; the popover subtitle is asserted
		// below, since it survives only as an accessible name.
		"Unsaved changes</span>",
		"is live",
	} {
		if strings.Contains(page, gone) {
			t.Errorf("the trimmed page must not render %q, got: %.4000s", gone, page)
		}
	}
	// The select inside the reuse control keeps a label for assistive technology:
	// the visible sentence is gone, the accessible name is not.
	if !strings.Contains(page, `<label class="visually-hidden" for="clone-source">Copy the steps from another category</label>`) {
		t.Errorf("the reuse select must keep its accessible name, got: %.4000s", page)
	}
}

// TestWorkflowBuilderCardsSummarizeAndControlEachStep pins the collapsed card:
// its type, its one-line summary, its position, the drag grip and the three
// per-card controls, with the boundary controls disabled at the list edges.
func TestWorkflowBuilderCardsSummarizeAndControlEachStep(t *testing.T) {
	body := renderGolden(t, "category_workflow", "", mobileBuilderPageData(), false)
	for _, want := range []string{
		// Summaries: routing names desk and strategy; a person step names the
		// actor and what it collects.
		"Support · Least loaded",
		"Assignee · Verify connectivity",
		"Requester · 3 fields, 2 required",
		// One drag grip per card. A span is not draggable by default, so without
		// draggable="true" a real mouse never fires dragstart.
		`data-workflow-drag draggable="true"`,
		// Positional labels, so a screen reader hears which card each control moves.
		`data-workflow-move="up" aria-label="Move step 1 up" disabled`,
		`data-workflow-move="down" aria-label="Move step 1 down"`,
		`data-workflow-remove aria-label="Remove step 1"`,
		`data-workflow-move="down" aria-label="Move step 3 down" disabled`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the step cards must contain %q, got: %.4000s", want, body)
		}
	}
	listStart := strings.Index(body, `class="workflow-step-list"`)
	listEnd := strings.Index(body[listStart:], "</ol>") + listStart
	if got := strings.Count(body[listStart:listEnd], `data-workflow-drag`); got != 3 {
		t.Errorf("one grip per card, got %d", got)
	}
}

// TestWorkflowBuilderIssuesRenderOnTheirStep proves a refused save lands the
// operator on the step that needs the fix: the finding sits beside that card,
// the card is the one open, and a document-level finding is a page banner.
func TestWorkflowBuilderIssuesRenderOnTheirStep(t *testing.T) {
	body := renderGolden(t, "category_workflow", "", builderPageWithRefusedSubmission(), false)
	for _, want := range []string{
		`class="workflow-step-card is-open has-error"`,
		`data-workflow-card-error`,
		`Step 2: add instructions or at least one field`,
		`aria-describedby="workflow-step-2-error"`,
		`role="alert"`,
		`data-workflow-page-issues`,
		`unknown on-finish setting &#34;whenever&#34;`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the refused page must contain %q, got: %.4000s", want, body)
		}
	}
	// The other cards stay collapsed (the blank templates carry their own state).
	listStart := strings.Index(body, `class="workflow-step-list"`)
	listEnd := strings.Index(body[listStart:], "</ol>") + listStart
	if got := strings.Count(body[listStart:listEnd], `aria-expanded="true"`); got != 1 {
		t.Errorf("exactly one card is open, got %d", got)
	}
	// A real validation issue blocks saving, so its page must not present itself
	// as the conflict notice.
	if strings.Contains(body, `data-workflow-conflict`) {
		t.Errorf("a refused save is a validation finding, not a conflict notice, got: %.2000s", body)
	}
}

// TestWorkflowBuilderBrowserVocabulary proves the page ships the catalogue words
// the browser needs to keep a card truthful while editing: the summaries, the
// live announcements, the per-control labels and the save-bar states.
func TestWorkflowBuilderBrowserVocabulary(t *testing.T) {
	body := renderGolden(t, "category_workflow", "", mobileBuilderPageData(), false)
	idx := strings.Index(body, `data-workflow-copy="`)
	if idx < 0 {
		t.Fatalf("the builder must ship its browser vocabulary, got: %.600s", body)
	}
	start := idx + len(`data-workflow-copy="`)
	end := strings.Index(body[start:], `"`) + start
	var copy workflowBuilderCopy
	if err := json.Unmarshal([]byte(html.UnescapeString(body[start:end])), &copy); err != nil {
		t.Fatalf("browser vocabulary is not JSON: %v (%s)", err, body[start:end])
	}
	for name, got := range map[string]string{
		"added":          copy.LiveAdded,
		"moved":          copy.LiveMoved,
		"removed":        copy.LiveRemoved,
		"field added":    copy.LiveFieldAdded,
		"field removed":  copy.LiveFieldRemoved,
		"field count":    copy.FieldCountOne,
		"required count": copy.RequiredCountOne,
		"move up":        copy.MoveUpIndex,
		"remove step":    copy.RemoveStepIndex,
		"field label":    copy.FieldLabelIndex,
		"saved":          copy.Saved,
		"dirty":          copy.Dirty,
		"blocked":        copy.BlockedOne,
		"blocked other":  copy.BlockedOther,
		"no fields":      copy.NoFields,
		"choose desk":    copy.ChooseDesk,
		"claim":          copy.StrategyNames[string(domain.StrategyClaim)],
		"requester":      copy.ActorNames[string(domain.FormActorRequester)],
	} {
		if strings.TrimSpace(got) == "" {
			t.Errorf("browser vocabulary must carry %q", name)
		}
	}
	if !strings.Contains(copy.LiveMoved, "%s") || !strings.Contains(copy.BlockedOther, "%s") {
		t.Errorf("a message the browser interpolates must keep its placeholder: %+v", copy)
	}
	// The save bar renders its server-side state from the same sentences, and the
	// clean state carries no version: the header already states it.
	if strings.Contains(copy.Saved, "%s") {
		t.Errorf("the clean save state must not interpolate a version, got %q", copy.Saved)
	}
	for _, want := range []string{`data-workflow-save-text>Saved</span>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the save bar must state %q, got: %.1600s", want, body)
		}
	}
}

// TestWorkflowBuilderVerticalReorderCopyLocalized pins the localized wording of
// the per-card controls: a Spanish builder moves a named step in Spanish, and no
// English label survives.
func TestWorkflowBuilderVerticalReorderCopyLocalized(t *testing.T) {
	body := renderLocalized(t, "es", "category_workflow", "", builderPageData(i18n.Spanish))
	for _, want := range []string{
		"Mover el paso 1 arriba",
		"Mover el paso 2 abajo",
		"Eliminar el paso 3",
		"Configurar flujo",
		"Cuando termina el flujo",
		"Guardar",
		"Reutilizar un flujo",
		"Guardado por Ana Ruiz",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the Spanish builder must render %q, got: %.2000s", want, body)
		}
	}
	for _, gone := range []string{"Move step 1 up", "Remove step 3", "Save version 8", "Configure workflow", "When the workflow ends", "Versión 7", "guardada por"} {
		if strings.Contains(body, gone) {
			t.Errorf("the Spanish builder must not render the English %q", gone)
		}
	}
}

// TestWorkflowBuilderFieldsExposeLabelsAndTypes proves a field row is operable
// without sight: every control has a label, the required control says what it
// means for a checkbox, and single-select options have their own field.
func TestWorkflowBuilderFieldsExposeLabelsAndTypes(t *testing.T) {
	body := builderMarkup(t, html.UnescapeString(renderGolden(t, "category_workflow", "", mobileBuilderPageData(), false)))
	for _, want := range []string{
		`data-workflow-field-label-caption>Field 1 label</label>`,
		// The indexed names stay the controls' accessible names: the visible
		// caption below is sighted-only chrome.
		`data-workflow-field-kind aria-label="Field 1 type"`,
		`data-workflow-field-remove aria-label="Remove field 1"`,
		`data-workflow-field-required-label>Required</span>`,
		`data-workflow-field-options-input`,
		`data-workflow-add-field>+ Add field</button>`,
		`id="workflow-blank-field"`,
		`id="workflow-blank-assign"`,
		`id="workflow-blank-form"`,
		// L48 item 3: the row must say what each control wants without relying on
		// an accessible name a sighted operator never reads, so the label input
		// carries a visible placeholder and the kind select a visible caption.
		`placeholder="Field label"`,
		`class="workflow-field-caption"`,
		`data-workflow-field-kind-caption aria-hidden="true">Type</label>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the field editor must contain %q, got: %.4000s", want, body)
		}
	}
	// The checkbox kind's required control keeps its sharper meaning.
	withCheckbox := builderPageData(i18n.English)
	withCheckbox.Steps = workflowStepViews(i18n.New(i18n.English), domain.WorkflowDefinition{{
		Type: domain.StepForm,
		Form: &domain.FormStep{Actor: domain.FormActorRequester, Fields: []domain.FormField{
			{Key: "agree", Label: "Agree", Kind: domain.FieldCheckbox, Required: true},
		}},
	}}, 0, withCheckbox.Desks)
	if got := builderMarkup(t, html.UnescapeString(renderGolden(t, "category_workflow", "", withCheckbox, false))); !strings.Contains(got, "data-workflow-field-required-label>Must be ticked</span>") {
		t.Errorf("a required checkbox must read Must be ticked, got: %.2000s", got)
	}
}

// TestWorkflowBuilderFieldsHelperOnlyWhileTheStepHasNoFields pins the helper's
// one case (L21): a person step WITH fields must not claim the person just marks
// it done. The line still ships hidden, so the browser can bring it back when
// the last field is removed, and the blank step template, which starts with no
// fields of its own, carries it visible.
func TestWorkflowBuilderFieldsHelperOnlyWhileTheStepHasNoFields(t *testing.T) {
	body := builderMarkup(t, html.UnescapeString(renderGolden(t, "category_workflow", "", mobileBuilderPageData(), false)))
	const helper = `data-workflow-fields-help>No fields: the person marks it done.</p>`
	// Step 2 carries instructions only; step 3 collects three fields.
	if got := builderCardMarkup(t, body, 2); !strings.Contains(got, helper) {
		t.Errorf("a person step with no fields must keep the helper, got: %.2000s", got)
	}
	fields := builderCardMarkup(t, body, 3)
	if strings.Contains(fields, `data-workflow-fields-help>`) {
		t.Errorf("a person step with fields must not claim it has none, got: %.2000s", fields)
	}
	if !strings.Contains(fields, `data-workflow-fields-help hidden>`) {
		t.Errorf("the fields step must still render the helper hidden, so removing the last field can reveal it, got: %.2000s", fields)
	}
	// The blank person step clones with no fields, so its helper is visible.
	blank := body[strings.Index(body, `id="workflow-blank-form"`):]
	if !strings.Contains(blank, helper) {
		t.Errorf("the blank person step must show the helper it starts in, got: %.1200s", blank)
	}
	// Fields belong to a person step only: the routing step renders none of it.
	if got := builderCardMarkup(t, body, 1); strings.Contains(got, "data-workflow-fields-help") {
		t.Errorf("a routing step must not render the fields helper, got: %.2000s", got)
	}
}

// TestWorkflowBuilderSaveNeedsAnUnsavedEdit pins the save control to the dirty
// rule (L21): saving IS publishing (S3), so a page rendered from the saved
// version must not offer a Save that creates a byte-identical new one, and a page
// holding a definition the server did NOT store must.
func TestWorkflowBuilderSaveNeedsAnUnsavedEdit(t *testing.T) {
	clean := builderMarkup(t, html.UnescapeString(renderGolden(t, "category_workflow", "", mobileBuilderPageData(), false)))
	if !strings.Contains(clean, `data-workflow-save disabled>Save</button>`) {
		t.Errorf("a clean builder must not offer a save nothing asked for, got: %.2000s", clean)
	}
	if !strings.Contains(clean, `data-workflow-unsaved="0"`) {
		t.Errorf("a page rendered from the stored version must say so, got: %.2000s", clean)
	}

	// A conflict page (409) renders the STORED version with the message that the
	// submission was not saved: it is clean until the next edit, because pressing
	// Save there would publish a version identical to the live one. The conflict is
	// a NOTICE, not a validation finding: the stored version is valid and its save
	// does succeed, so nothing counts as blocking and the bar says exactly that.
	conflict := builderMarkup(t, html.UnescapeString(renderGolden(t, "category_workflow", "", builderPageWithConflict(), false)))
	for _, want := range []string{
		`data-workflow-unsaved="0"`,
		`data-workflow-save disabled>`,
		`data-workflow-issues="0"`,
		`data-workflow-page-issues="0"`,
		`data-workflow-conflict`,
		versionConflictMessage,
		`data-workflow-save-text>Saved</span>`,
	} {
		if !strings.Contains(conflict, want) {
			t.Errorf("a conflict page must show the notice without blocking the save bar: missing %q, got: %.2000s", want, conflict)
		}
	}
	for _, gone := range []string{"problem blocks saving</span>", "problems block saving</span>", `class="workflow-card-error"`} {
		if strings.Contains(conflict, gone) {
			t.Errorf("a conflict is not a validation finding, so the page must not render %q, got: %.2000s", gone, conflict)
		}
	}

	// A refused save (422) re-renders the operator's own submission, which the
	// server did NOT store: the page is an unsaved edit from the first paint, so
	// its definition is protected by the leave guard. Save is offered but
	// DISABLED while the findings the page already shows are still on it (L48):
	// pressing it there only re-renders the same page. The first edit of the
	// offending step clears its line, and the browser re-enables Save then.
	refused := builderMarkup(t, html.UnescapeString(renderGolden(t, "category_workflow", "", builderPageWithRefusedSubmission(), false)))
	if !strings.Contains(refused, `data-workflow-save disabled>Save</button>`) {
		t.Errorf("a 422 page must not offer a save its shown findings refuse, got: %.2000s", refused)
	}
	if !strings.Contains(refused, `data-workflow-unsaved="1"`) {
		t.Errorf("a 422 page must state that its definition is the refused submission, got: %.2000s", refused)
	}
	if !strings.Contains(refused, `data-workflow-issues="2"`) {
		t.Errorf("the 422 page must carry the blocking count the browser clears on edit, got: %.2000s", refused)
	}

	// A category with no saved version and a refused submission behaves the same
	// way: nothing is stored, so the page stays dirty (leave guard armed), and its
	// shown finding keeps Save disabled until the operator edits.
	neverSaved := builderPageData(i18n.English)
	neverSaved.VersionNo = 0
	neverSaved.SavedBy = ""
	neverSaved.SavedAt = ""
	neverSaved.ExpectedVersion = 0
	neverSaved.Unsaved = true
	neverSaved.IssueCount = 1
	neverSaved.PageIssues = []domain.WorkflowValidationIssue{{
		Step: 0, Field: "definition", Message: "Add at least one step.",
	}}
	body := builderMarkup(t, html.UnescapeString(renderGolden(t, "category_workflow", "", neverSaved, false)))
	if !strings.Contains(body, `data-workflow-save disabled>Save</button>`) {
		t.Errorf("a never-saved page holding a shown finding must not offer the save it refuses, got: %.2000s", body)
	}
	if !strings.Contains(body, `data-workflow-unsaved="1"`) {
		t.Errorf("a never-saved refused submission stays dirty, got: %.2000s", body)
	}
}

// builderCardMarkup returns ONE rendered step card, so an assertion can pin a
// fact to that step instead of to somewhere on the page.
func builderCardMarkup(t *testing.T, body string, position int) string {
	t.Helper()
	const cardMarker = `data-workflow-card data-step-type=`
	var starts []int
	for at := 0; ; {
		next := strings.Index(body[at:], cardMarker)
		if next < 0 {
			break
		}
		at += next
		starts = append(starts, at)
		at += len(cardMarker)
	}
	if position < 1 || position > len(starts) {
		t.Fatalf("step %d card missing among %d rendered cards: %.2000s", position, len(starts), body)
	}
	from := starts[position-1]
	end := strings.Index(body[from:], `</ol>`)
	if end < 0 {
		t.Fatalf("step %d card end missing: %.2000s", position, body[from:])
	}
	if position < len(starts) {
		if gap := starts[position] - from; gap < end {
			end = gap
		}
	}
	return body[from : from+end]
}

// builderMarkup returns just the builder region, so an assertion failure prints
// the markup it is about instead of the shell and the stylesheet.
func builderMarkup(t *testing.T, body string) string {
	t.Helper()
	idx := strings.Index(body, `id="workflow-builder"`)
	if idx < 0 {
		t.Fatalf("builder region missing: %.4000s", body)
	}
	return body[idx:]
}

// TestWorkflowBuilderEmptyDefinitionOffersAFirstStep proves a category with no
// saved version still renders an editable, honest builder. It holds NOTHING yet,
// so it is clean: there are no unsaved changes to announce, Save has nothing to
// publish, and the leave guard has nothing to protect.
func TestWorkflowBuilderEmptyDefinitionOffersAFirstStep(t *testing.T) {
	data := builderPageData(i18n.English)
	data.Steps = nil
	data.VersionNo = 0
	data.SavedBy = ""
	data.SavedAt = ""
	data.ExpectedVersion = 0
	data.DefinitionJSON = "[]"
	body := renderGolden(t, "category_workflow", "", data, false)
	for _, want := range []string{
		`Not saved yet`,
		`data-workflow-empty>No steps yet. Add a step to begin.</p>`,
		`data-workflow-save disabled>Save</button>`,
		`name="expected_version" value="0"`,
		// The bar states NOTHING here: the header already says nothing is saved,
		// so a clean bar claiming "Saved" would contradict it.
		`data-workflow-save-text></span>`,
		// Nothing is stored and nothing is pending, so the bar is in the EMPTY
		// state: it has no version to call saved, and therefore no saved dot
		// either (the stateful dot is styled away by the stylesheet).
		`data-workflow-save-bar data-state="empty">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the empty builder must contain %q, got: %.2000s", want, body)
		}
	}
	// A saved builder states the clean SAVED state instead, so the empty state is
	// only ever the never-saved one.
	saved := builderMarkup(t, html.UnescapeString(renderGolden(t, "category_workflow", "", mobileBuilderPageData(), false)))
	for _, gone := range []string{`data-state="empty"`} {
		if strings.Contains(saved, gone) {
			t.Errorf("a saved builder is not the empty state, found %q, got: %.2000s", gone, saved)
		}
	}
	// An empty never-saved builder holds no edit, so the save bar must not claim
	// one it would guard on the next navigation, and it must not claim a save
	// either: there is no version to have saved.
	for _, gone := range []string{"data-workflow-save-text>Saved", "data-workflow-save-text>Unsaved changes", "problem blocks saving</span>", "problems block saving</span>"} {
		if strings.Contains(body, gone) {
			t.Errorf("the empty never-saved builder holds nothing, so it must not render %q, got: %.2000s", gone, body)
		}
	}
}

// TestWorkflowBuilderNeverSavedWithAStepIsDirty pins the other side of the same
// rule: a category that has never been saved is dirty as soon as it holds at
// least one step, because those steps exist only in the browser and Save is how
// they reach the store (S3).
func TestWorkflowBuilderNeverSavedWithAStepIsDirty(t *testing.T) {
	data := builderPageData(i18n.English)
	data.VersionNo = 0
	data.SavedBy = ""
	data.SavedAt = ""
	data.ExpectedVersion = 0
	body := builderMarkup(t, html.UnescapeString(renderGolden(t, "category_workflow", "", data, false)))
	for _, want := range []string{
		`data-workflow-save>Save</button>`,
		`data-workflow-save-text>Unsaved changes</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("a never-saved builder holding a step must offer its save: missing %q, got: %.2000s", want, body)
		}
	}
}

// TestCategorySLAPageScopedLayout pins the category SLA presentation (S4/S5).
func TestCategorySLAPageScopedLayout(t *testing.T) {
	body := renderGolden(t, "category_sla", "", fixtureCategorySLAData(), false)
	for _, want := range []string{
		`class="page-foundation category-sla-page"`,
		`class="category-sla-scroll"`,
		`class="category-sla-note"`,
		`name="first_response_duration_critical"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("category SLA page must contain %q, got: %.900s", want, body)
		}
	}
	// The scroll region wraps the shared grid, so the grid itself is the thing
	// that may exceed the card, never the document.
	scroll := strings.Index(body, `class="category-sla-scroll"`)
	grid := strings.Index(body, `class="sla-grid sla-duration-grid"`)
	if scroll < 0 || grid < 0 || scroll > grid {
		t.Errorf("the scroll region must wrap the shared grid, got scroll=%d grid=%d", scroll, grid)
	}
	// Reset is a real consequence, so the screen states it.
	if !strings.Contains(body, "Reset") {
		t.Errorf("the category SLA page must name the reset action it explains, got: %.900s", body)
	}
}

// TestCategorySLAScopedStylesLeaveSettingsAlone is the S4 guard on the shared
// stylesheet: every category rule is scoped to the category page, the written
// duration rules both SLA screens use carry their own classes (S10), and the
// shared .sla-grid rules stay byte-for-byte as they were.
func TestCategorySLAScopedStylesLeaveSettingsAlone(t *testing.T) {
	body := renderGolden(t, "category_sla", "", fixtureCategorySLAData(), false)
	style := extractStyleBlock(t, body)

	for _, tc := range []struct {
		name, sel, decl string
	}{
		{"the card spans the page", ".category-sla-page .form-card{", "max-width:none"},
		{"the grid fills its card", ".category-sla-page .sla-grid{", "max-width:none"},
		{"the grid columns are a table", ".category-sla-page .sla-grid-row{", "grid-template-columns:minmax(112px,.9fr) minmax(0,1.5fr) minmax(0,1.5fr)"},
		{"the duration owns the border", ".sla-duration-input{", "border:1px solid var(--line-strong)"},
		{"the reading stays legible", ".sla-duration-reading{", "font-size:12px"},
		{"the scroll region never widens the page", ".category-sla-page .category-sla-scroll{", "overflow-x:auto"},
	} {
		if !cssRuleDeclares(style, tc.sel, tc.decl) {
			t.Errorf("%s: %s must declare %s", tc.name, tc.sel, tc.decl)
		}
	}

	// The wide grid scrolls inside its own card under 640px instead of pushing
	// the page sideways.
	mobile := extractMediaBlock(t, style, "max-width:640px")
	if !cssRuleDeclares(mobile, ".category-sla-page .sla-grid{", "min-width:0") || !cssRuleDeclares(mobile, ".sla-duration-grid .sla-grid-row{", "grid-template-columns:1fr") || !cssRuleDeclares(mobile, ".sla-duration-label{", "display:block") {
		t.Error("the duration targets must stack with visible labels within the phone viewport")
	}

	// No scoped rule escapes the page scope, or Settings would inherit it.
	for _, rawRule := range strings.Split(style, "}") {
		open := strings.LastIndex(rawRule, "{")
		if open < 0 {
			continue
		}
		selector := rawRule[:open]
		if strings.Contains(selector, "category-sla") && !strings.Contains(selector, ".category-sla-page") {
			t.Errorf("category SLA rules must stay scoped under .category-sla-page, got: %s", selector)
		}
	}

	// The shared grid's own geometry is untouched: Settings renders it, and
	// this change is not allowed to move that screen.
	for _, want := range []string{
		".sla-grid{max-width:640px;margin:14px 0 16px;border-top:1px solid var(--line)}",
		".sla-grid-row{display:grid;grid-template-columns:80px 1fr 1fr;gap:12px;align-items:center;padding:14px 0;border-bottom:1px solid var(--line)}",
	} {
		if !strings.Contains(style, want) {
			t.Errorf("the shared SLA grid rule must stay untouched, missing %q", want)
		}
	}
}

// TestSettingsSLAUsesWrittenDurationsWithoutCategoryScope proves the Settings
// screen renders the same written-duration grid (issue #395, S10) with no
// category-scoped class, so the category presentation cannot reach it.
func TestSettingsSLAUsesWrittenDurationsWithoutCategoryScope(t *testing.T) {
	settings, _ := splitStylesheet(t, "settings_tickets", renderGolden(t, "settings_tickets", "", fixtureSettingsTicketsData(), false))
	if got := strings.Count(settings, `class="sla-grid sla-duration-grid"`); got != 1 {
		t.Fatalf("the Settings screen renders the written-duration grid once, got %d", got)
	}
	for _, gone := range []string{"category-sla-page", "category-sla-scroll", "category-sla-note"} {
		if strings.Contains(settings, gone) {
			t.Errorf("the category scope %q must never reach Settings", gone)
		}
	}
	if got := strings.Count(settings, `class="sla-duration-input"`); got != 8 {
		t.Errorf("the Settings screen renders eight written durations, got %d", got)
	}
}
