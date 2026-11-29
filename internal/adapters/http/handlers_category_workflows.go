package httpadapter

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
	"github.com/heohlee/tkt/internal/i18n"
)

// CategoryWorkflowHandlers owns the builder HTTP surface (S8). The page edits the
// WHOLE definition in the browser and saves it once: one POST carries the
// definition, the on-finish setting and the version the edit was based on.
// Saving IS publishing (S3), so a valid POST creates the next immutable version
// and a stale one is refused without writing anything.
type CategoryWorkflowHandlers struct {
	categories *application.CategoryService
	workflows  *application.WorkflowService
	desks      *application.DeskService
	renderer   *Renderer
}

func NewCategoryWorkflowHandlers(categories *application.CategoryService, workflows *application.WorkflowService, desks *application.DeskService, renderer *Renderer) *CategoryWorkflowHandlers {
	return &CategoryWorkflowHandlers{categories: categories, workflows: workflows, desks: desks, renderer: renderer}
}

func (h *CategoryWorkflowHandlers) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /categories/{id}/workflow", h.get)
	mux.HandleFunc("POST /categories/{id}/workflow", h.post)
	mux.HandleFunc("POST /categories/{id}/workflow/clone", h.clone)
}

// workflowStepView is one step as the builder renders it: the definition the
// page edits plus the one-line summary its collapsed card shows. Summary is
// already resolved through the instance catalogue, so a Spanish card is fully
// Spanish (issue #335, S8) while admin-authored values (a desk name, an
// instruction) stay data. The browser recomputes the same sentence on every
// edit, so the server rendering is the initial state of one shared rule.
type workflowStepView struct {
	Position int
	// ID names the card and the body it controls. The browser keeps it across
	// reorders, so the card order and the definition it serializes stay
	// consistent without a server round trip.
	ID string
	// Kind is the authored step type; Blank marks the hidden <template> card the
	// browser clones when the operator adds a step.
	Kind     domain.StepType
	Summary  string
	Step     domain.WorkflowStep
	Selected bool
	Blank    bool

	CanMoveUp   bool
	CanMoveDown bool
	// Issues are this step's validation findings, already resolved to the
	// instance language, so a refused save lands the operator on the step that
	// needs the fix.
	Issues []string
	// IssueCount is len(Issues) for the card's error line.
	IssueCount int
}

// workflowBuilderCopy is the vocabulary the browser needs to keep a card's
// summary and controls truthful while the operator edits the definition. It is
// one JSON object resolved through the active catalogue, so a Spanish builder
// announces "Paso agregado" without a request. Everything else is
// server-rendered markup the browser only moves around.
type workflowBuilderCopy struct {
	ChooseDesk         string            `json:"chooseDesk"`
	NoFields           string            `json:"noFields"`
	ActorNames         map[string]string `json:"actorNames"`
	StrategyNames      map[string]string `json:"strategyNames"`
	FieldCountOne      string            `json:"fieldCountOne"`
	FieldCountOther    string            `json:"fieldCountOther"`
	RequiredCountOne   string            `json:"requiredCountOne"`
	RequiredCountOther string            `json:"requiredCountOther"`
	FieldRequired      string            `json:"fieldRequired"`
	FieldMustBeTicked  string            `json:"fieldMustBeTicked"`
	FieldLabelIndex    string            `json:"fieldLabelIndex"`
	FieldKindIndex     string            `json:"fieldKindIndex"`
	FieldRemoveIndex   string            `json:"fieldRemoveIndex"`
	MoveUpIndex        string            `json:"moveUpIndex"`
	MoveDownIndex      string            `json:"moveDownIndex"`
	RemoveStepIndex    string            `json:"removeStepIndex"`
	LiveAdded          string            `json:"liveAdded"`
	LiveRemoved        string            `json:"liveRemoved"`
	LiveMoved          string            `json:"liveMoved"`
	LiveFieldAdded     string            `json:"liveFieldAdded"`
	LiveFieldRemoved   string            `json:"liveFieldRemoved"`
	Saved              string            `json:"saved"`
	Dirty              string            `json:"dirty"`
	BlockedOne         string            `json:"blockedOne"`
	BlockedOther       string            `json:"blockedOther"`
}

// deskOption is one desk where the builder offers it: the desk itself plus how
// many of its members could actually take a step routed to it — active agent,
// admin or root, the eligibility the save gate applies (S7). OptionText states
// that count beside the name, so an unstaffed desk is visible BEFORE the save is
// refused; Name also travels alone (data-desk-name) because a collapsed card's
// summary states the desk, never its staff. OptionText is the bare name when the
// count could not be read, which keeps the picker usable instead of inventing a
// zero.
type deskOption struct {
	domain.Desk
	OptionText string
}

// workflowBuilderData is what the builder page renders.
type workflowBuilderData struct {
	pageData
	CategoryID   int64
	CategoryName string
	Steps        []workflowStepView
	Desks        []deskOption
	OnFinish     domain.OnFinish

	// DefinitionJSON is the whole definition as the page loaded it: the browser
	// rewrites it on every edit and posts it back in one field, and a no-script
	// save therefore republishes exactly what the server rendered.
	DefinitionJSON string
	// ExpectedVersion is the version number the save must carry back. A
	// submission without it is refused rather than applied unguarded.
	ExpectedVersion int64
	// VersionNo is the version the page edits, which is what the browser needs to
	// decide whether the page is dirty; it is never printed (S9). SavedBy/SavedAt
	// are the stored facts of that version, and the header states them in ONE line
	// without a version number.
	VersionNo int64
	SavedBy   string
	SavedAt   string

	// Issues are the findings a refused save returned, and PageIssues are the
	// ones that belong to no single step (the ending setting, the document
	// itself). IssueCount is the blocking total the save bar states, and
	// FirstIssueStep is the step it points at.
	Issues         []domain.WorkflowValidationIssue
	PageIssues     []domain.WorkflowValidationIssue
	IssueCount     int
	FirstIssueStep int

	// Unsaved says the page renders the operator's REFUSED submission, which the
	// server did NOT store (the 422 render), instead of the stored version. It is
	// an unsaved edit from the first paint: Save is offered and the leave guard is
	// armed, so navigating away cannot silently drop the work. A conflict page
	// (409) renders the stored version and stays clean.
	Unsaved bool

	// Notice is a display-only message about the page as a whole that is NOT a
	// validation finding: the version conflict (S3), which says the submitted copy
	// was not saved and the stored version is shown. It renders as the page banner
	// and is deliberately absent from IssueCount, because the stored version the
	// page shows is valid and its own save does succeed.
	Notice string

	// CopyJSON is the browser vocabulary above, serialized once for the page.
	CopyJSON templateHTML
	// BlankAssign and BlankForm are the two NEW steps the browser clones from a
	// <template>: one per kind, so adding a step needs no request and no second
	// copy of the markup.
	BlankAssign workflowStepView
	BlankForm   workflowStepView
	// BlankField is the empty field row the browser clones when the operator adds
	// a field to a person step.
	BlankField domain.FormField

	// CloneSources are the OTHER categories with a saved workflow the builder may
	// reuse. The page's own category is excluded.
	CloneSources []domain.Category
	// CloneError carries a refused clone's comprehensible message back to the
	// page; it is display text only and never input.
	CloneError string
}

// DirtyOnLoad says the page holds work the store does not: the refused
// submission a 422 re-renders, or steps typed into a category that has never
// been saved. An untouched never-saved builder holds nothing, so it is clean:
// there is nothing to save and nothing for the leave guard to protect.
func (d workflowBuilderData) DirtyOnLoad() bool {
	if d.Unsaved {
		return true
	}
	return d.VersionNo == 0 && len(d.Steps) > 0
}

func (h *CategoryWorkflowHandlers) get(w http.ResponseWriter, r *http.Request) {
	if !requireCapability(w, r, application.CapManageCategories) {
		return
	}
	categoryID, ok := categoryID(r)
	if !ok {
		httpError(w, r, "error.invalid_category_id", http.StatusBadRequest)
		return
	}
	builder, err := h.workflows.GetForBuilder(r.Context(), *userFromContext(r.Context()), categoryID)
	if err != nil {
		http.Error(w, mapErrorMsg(r, err), statusFor(err))
		return
	}
	h.renderBuilder(w, r, builder, nil, "", "", http.StatusOK)
}

// clone reuses a source category's current workflow as a NEW version of this
// category. Authorization reuses the existing category-management capability.
func (h *CategoryWorkflowHandlers) clone(w http.ResponseWriter, r *http.Request) {
	if !requireCapability(w, r, application.CapManageCategories) {
		return
	}
	targetID, ok := categoryID(r)
	if !ok {
		httpError(w, r, "error.invalid_category_id", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		httpError(w, r, "error.internal_server", http.StatusInternalServerError)
		return
	}
	sourceID, err := strconv.ParseInt(r.PostFormValue("source_category_id"), 10, 64)
	if err != nil || sourceID <= 0 {
		h.renderCloneRefused(w, r, targetID, i18n.T(requestLocale(r), "error.clone_source_required"), http.StatusUnprocessableEntity)
		return
	}
	if err := h.workflows.Clone(r.Context(), *userFromContext(r.Context()), sourceID, targetID); err != nil {
		// A target that moved while this request was in flight is the same refusal
		// the save path gives: the newer version stays, and the operator is told
		// their clone was not applied.
		if errors.Is(err, application.ErrVersionConflict) {
			h.renderVersionConflict(w, r, targetID)
			return
		}
		h.renderCloneRefused(w, r, targetID, mapErrorMsg(r, err), statusFor(err))
		return
	}
	saveFeedback(w, r, saveFeedbackSaved, saveFeedbackSuccess)
	redirect(w, r, workflowPath(targetID))
}

// renderCloneRefused re-renders the target's builder with the refusal message
// next to the clone control, leaving the target's own version exactly as it was.
func (h *CategoryWorkflowHandlers) renderCloneRefused(w http.ResponseWriter, r *http.Request, targetID int64, message string, status int) {
	builder, err := h.workflows.GetForBuilder(r.Context(), *userFromContext(r.Context()), targetID)
	if err != nil {
		http.Error(w, mapErrorMsg(r, err), statusFor(err))
		return
	}
	h.renderBuilder(w, r, builder, nil, "", message, status)
}

func (h *CategoryWorkflowHandlers) post(w http.ResponseWriter, r *http.Request) {
	if !requireCapability(w, r, application.CapManageCategories) {
		return
	}
	categoryID, ok := categoryID(r)
	if !ok {
		httpError(w, r, "error.invalid_category_id", http.StatusBadRequest)
		return
	}
	// A save for a category that does not exist is NOT FOUND, exactly as this
	// route's GET answers: the store's insert would otherwise fail as an internal
	// error the operator can neither understand nor act on.
	if _, err := h.categories.GetByID(r.Context(), categoryID); err != nil {
		http.Error(w, mapErrorMsg(r, err), statusFor(err))
		return
	}
	if err := r.ParseForm(); err != nil {
		httpError(w, r, "error.invalid_request", http.StatusBadRequest)
		return
	}
	definition, onFinish, issues := parseBuilderDefinition(r)
	// A submission that cannot be read is refused before anything is loaded for
	// a save: the guard is never silently treated as "match whatever is stored".
	expected, err := submittedVersionNo(r)
	if err != nil {
		h.renderVersionConflict(w, r, categoryID)
		return
	}
	if len(issues) == 0 {
		actor := *userFromContext(r.Context())
		_, saveIssues, err := h.workflows.SaveVersion(r.Context(), actor, categoryID, definition, onFinish, expected)
		switch {
		case errors.Is(err, application.ErrVersionConflict):
			h.renderVersionConflict(w, r, categoryID)
			return
		case err != nil:
			http.Error(w, mapErrorMsg(r, err), statusFor(err))
			return
		case len(saveIssues) > 0:
			issues = saveIssues
		default:
			saveFeedback(w, r, saveFeedbackSaved, saveFeedbackSuccess)
			redirect(w, r, workflowPath(categoryID))
			return
		}
	}
	h.renderSubmitted(w, r, categoryID, definition, onFinish, expected, issues)
}

// versionConflictMessage is the user-facing refusal (S3). It says what happened
// (someone else saved the workflow), that the submitted change was NOT saved, and
// what the page now shows (the latest workflow), so the operator can reapply
// their edit instead of wondering where it went. The admin never reads a version
// number (S9): the conflict is detected by the version underneath, never named.
const versionConflictMessage = "Someone else saved this workflow while you were editing. Your change was not saved; the latest workflow is shown below."

// versionConflictKey is the catalogue entry for versionConflictMessage: the
// English constant is the source of the wording the builder renders for a stale
// version, and the key makes it follow the instance language.
const versionConflictKey = "error.workflow_version_conflict"

// submittedVersionNo reads the version number the browser carried in the form.
// The field is REQUIRED: absent and malformed both mean the request cannot be
// applied safely, so both are reported as errors and the caller fails closed with
// zero writes. Neither is ever silently treated as stale, fresh, or "match
// whatever is stored" — that last reading is exactly the bypass this closes.
func submittedVersionNo(r *http.Request) (int64, error) {
	values, ok := r.Form["expected_version"]
	if !ok || len(values) != 1 {
		return 0, errors.New("the version the edit is based on is required")
	}
	value, err := strconv.ParseInt(values[0], 10, 64)
	if err != nil || value < 0 {
		return 0, errors.New("the version the edit is based on must be a non-negative number")
	}
	return value, nil
}

// builderSource says which definition the page renders: the version the store
// holds, or the operator's own submission the server REFUSED (422). The refused
// page is an unsaved edit from the first paint, so it is marked dirty; a conflict
// page (409) renders the stored version and is clean.
type builderSource int

const (
	builderShowsStored builderSource = iota
	builderShowsRefused
)

// renderVersionConflict re-renders the builder from the CURRENT stored version,
// with the notice that says the submitted copy was not saved. It writes nothing:
// the newer version stays exactly as it is. The refusal is a NOTICE, never a
// validation finding: the stored version is valid and its own save does succeed,
// so the page is not blocked and the save bar is clean until the next edit.
func (h *CategoryWorkflowHandlers) renderVersionConflict(w http.ResponseWriter, r *http.Request, categoryID int64) {
	builder, err := h.workflows.GetForBuilder(r.Context(), *userFromContext(r.Context()), categoryID)
	if err != nil {
		http.Error(w, mapErrorMsg(r, err), statusFor(err))
		return
	}
	h.renderBuilder(w, r, builder, nil, versionConflictNotice(r), "", http.StatusConflict)
}

// versionConflictNotice is the conflict banner's text resolved through the
// active catalogue: the English constant is the source of the wording, the key
// makes it follow the instance language.
func versionConflictNotice(r *http.Request) string {
	return localizedMessage(i18n.New(requestLocale(r)), versionConflictKey, versionConflictMessage)
}

// renderSubmitted renders the SUBMITTED definition with its issues, so the
// operator keeps the edit that was refused instead of losing it. The stored
// version facts come from the CURRENT version, but the version the next save
// must carry is the one the operator SUBMITTED: a refused edit that is also
// stale keeps its own expectation, so re-rendering the newer version number can
// never silently re-base a stale edit onto it (the next save is refused as stale
// instead of overwriting the version that landed meanwhile).
func (h *CategoryWorkflowHandlers) renderSubmitted(w http.ResponseWriter, r *http.Request, categoryID int64, definition domain.WorkflowDefinition, onFinish domain.OnFinish, expected int64, issues []domain.WorkflowValidationIssue) {
	stored, err := h.workflows.GetForBuilder(r.Context(), *userFromContext(r.Context()), categoryID)
	if err != nil {
		http.Error(w, mapErrorMsg(r, err), statusFor(err))
		return
	}
	stored.Workflow = definition
	stored.OnFinish = onFinish
	h.renderBuilderWithExpected(w, r, stored, expected, builderShowsRefused, issues, "", "", http.StatusUnprocessableEntity)
}

// deskOptions is the routing picker's option list: every desk with how many
// members could take a ticket routed to it. The counts come from the store's own
// eligibility predicate, so they agree with the save gate. A count that cannot be
// read is not invented: the options keep the bare name.
func (h *CategoryWorkflowHandlers) deskOptions(r *http.Request) []deskOption {
	actor := userFromContext(r.Context())
	desks, err := h.desks.List(r.Context(), *actor)
	if err != nil {
		return nil
	}
	counts, countsErr := h.desks.ActiveMemberCounts(r.Context(), *actor)
	translator := i18n.New(requestLocale(r))
	out := make([]deskOption, 0, len(desks))
	for _, d := range desks {
		option := deskOption{Desk: d, OptionText: d.Name}
		if countsErr == nil {
			option.OptionText = translator.Tf("workflow.editor.desk_option", d.Name, deskMembersLabel(translator, counts[d.ID]))
		}
		out = append(out, option)
	}
	return out
}

// deskMembersLabel states a desk's takeable members in the instance language.
// Zero has its own wording: it is the case the picker must make visible, because
// the save gate refuses a step routed to that desk.
func deskMembersLabel(translator i18n.Translator, members int) string {
	switch members {
	case 1:
		return translator.T("workflow.editor.desk_members_one")
	case 0:
		return translator.T("workflow.editor.desk_members_none")
	default:
		return translator.Tf("workflow.editor.desk_members_other", strconv.Itoa(members))
	}
}

// renderBuilder is the single render entry point: it resolves the category, the
// desk options and the clone sources, and composes the page data. The version a
// save must carry back is the stored one, because everything rendered here is
// the CURRENT version.
func (h *CategoryWorkflowHandlers) renderBuilder(w http.ResponseWriter, r *http.Request, builder application.WorkflowBuilder, issues []domain.WorkflowValidationIssue, notice, cloneError string, status int) {
	h.renderBuilderWithExpected(w, r, builder, builder.VersionNo, builderShowsStored, issues, notice, cloneError, status)
}

// renderBuilderWithExpected is renderBuilder with the version the next save must
// carry back and the definition the page shows stated explicitly. Only a refused
// submission differs: it keeps the expectation the operator submitted instead of
// adopting the stored one, and it is marked as an unsaved edit. Notice is a
// display-only banner (the version conflict) that is never a blocking finding.
func (h *CategoryWorkflowHandlers) renderBuilderWithExpected(w http.ResponseWriter, r *http.Request, builder application.WorkflowBuilder, expectedVersion int64, source builderSource, issues []domain.WorkflowValidationIssue, notice, cloneError string, status int) {
	category, err := h.categories.GetByID(r.Context(), builder.CategoryID)
	if err != nil {
		http.Error(w, mapErrorMsg(r, err), statusFor(err))
		return
	}
	desks := h.deskOptions(r)
	translator := i18n.New(requestLocale(r))
	selected := selectedStep(builder.Workflow, issues)
	steps := workflowStepViews(translator, builder.Workflow, selected, desks)
	issuesByStep := map[int][]string{}
	var pageIssues []domain.WorkflowValidationIssue
	for _, issue := range issues {
		if issue.Step >= 1 && issue.Step <= len(steps) {
			issuesByStep[issue.Step] = append(issuesByStep[issue.Step], workflowIssueMessage(translator, issue))
			continue
		}
		pageIssues = append(pageIssues, issue)
	}
	for i := range steps {
		steps[i].Issues = issuesByStep[steps[i].Position]
		steps[i].IssueCount = len(steps[i].Issues)
	}
	definitionJSON, err := json.Marshal(nonNilDefinition(builder.Workflow))
	if err != nil {
		http.Error(w, mapErrorMsg(r, err), statusFor(err))
		return
	}
	copyJSON, err := json.Marshal(builderCopy(translator))
	if err != nil {
		http.Error(w, mapErrorMsg(r, err), statusFor(err))
		return
	}
	issueCount := len(pageIssues)
	firstIssueStep := 0
	for _, view := range steps {
		issueCount += len(view.Issues)
		if firstIssueStep == 0 && len(view.Issues) > 0 {
			firstIssueStep = view.Position
		}
	}
	data := workflowBuilderData{
		pageData:        pageDataFrom(r, "categories"),
		CategoryID:      builder.CategoryID,
		CategoryName:    category.Name,
		Steps:           steps,
		Desks:           desks,
		OnFinish:        builder.OnFinish,
		DefinitionJSON:  string(definitionJSON),
		ExpectedVersion: expectedVersion,
		VersionNo:       builder.VersionNo,
		SavedBy:         builder.SavedBy,
		SavedAt:         formatDisplayTime(builder.SavedAt),
		Issues:          issues,
		PageIssues:      pageIssues,
		IssueCount:      issueCount,
		Unsaved:         source == builderShowsRefused,
		Notice:          notice,
		FirstIssueStep:  firstIssueStep,
		CopyJSON:        templateHTML(copyJSON),
		BlankAssign:     blankStepView(translator, domain.StepAssignToDesk, desks),
		BlankForm:       blankStepView(translator, domain.StepForm, desks),
		BlankField:      domain.FormField{Key: "", Kind: domain.FieldShortText},
		CloneSources:    h.cloneSources(r, builder.CategoryID),
		CloneError:      cloneError,
	}
	data.PageFoundationAssets = true
	data.WorkflowAssets = true
	h.renderer.Render(w, r, "category_workflow", "workflow_builder", data, status)
}

// templateHTML is JSON the page embeds in a data attribute. json.Marshal already
// escapes the characters that could close an HTML element and the attribute
// context escapes the rest, so the value cannot escape its element.
type templateHTML string

// selectedStep answers which editor the page opens: the first step with a
// problem after a refused save, and the first step otherwise. A definition with
// no steps selects nothing.
func selectedStep(definition domain.WorkflowDefinition, issues []domain.WorkflowValidationIssue) int {
	if len(definition) == 0 {
		return -1
	}
	for _, issue := range issues {
		if issue.Step >= 1 && issue.Step <= len(definition) {
			return issue.Step - 1
		}
	}
	return 0
}

// nonNilDefinition keeps the page's definition field an array even for a category
// with no saved version, so the browser always parses a definition it can edit.
func nonNilDefinition(definition domain.WorkflowDefinition) domain.WorkflowDefinition {
	if definition == nil {
		return domain.WorkflowDefinition{}
	}
	return definition
}

// cloneSources lists the other categories with a saved workflow, ordered by the
// store's canonical order. A read failure yields no options rather than an
// error: the clone control is an optional authoring aid, and a page that cannot
// list sources must still render the builder.
func (h *CategoryWorkflowHandlers) cloneSources(r *http.Request, targetID int64) []domain.Category {
	categories, err := h.workflows.ListAvailableCategories(r.Context())
	if err != nil {
		return nil
	}
	out := make([]domain.Category, 0, len(categories))
	for _, c := range categories {
		if c.ID != targetID {
			out = append(out, c)
		}
	}
	return out
}

// builderCopy resolves the browser vocabulary through the active catalogue, so a
// Spanish builder announces a step's actor, its field count and its live result
// in Spanish too.
func builderCopy(translator i18n.Translator) workflowBuilderCopy {
	return workflowBuilderCopy{
		ChooseDesk:         translator.T("workflow.step.choose_desk"),
		NoFields:           translator.T("workflow.step.no_fields"),
		ActorNames:         map[string]string{string(domain.FormActorRequester): translator.T("workflow.step.actor.requester"), string(domain.FormActorAssignee): translator.T("workflow.step.actor.assignee")},
		StrategyNames:      map[string]string{string(domain.StrategyClaim): translator.T("workflow.editor.strategy.claim"), string(domain.StrategyLeastLoaded): translator.T("workflow.editor.strategy.least_loaded")},
		FieldCountOne:      translator.T("workflow.step.field_count_one"),
		FieldCountOther:    translator.T("workflow.step.field_count_other"),
		RequiredCountOne:   translator.T("workflow.step.required_count_one"),
		RequiredCountOther: translator.T("workflow.step.required_count_other"),
		FieldRequired:      translator.T("workflow.field.required"),
		FieldMustBeTicked:  translator.T("workflow.field.must_be_ticked"),
		FieldLabelIndex:    translator.T("workflow.editor.field_label_index"),
		FieldKindIndex:     translator.T("workflow.editor.field_kind_index"),
		FieldRemoveIndex:   translator.T("workflow.editor.field_remove_index"),
		MoveUpIndex:        translator.T("workflow.builder.move_up"),
		MoveDownIndex:      translator.T("workflow.builder.move_down"),
		RemoveStepIndex:    translator.T("workflow.builder.remove_step"),
		LiveAdded:          translator.T("workflow.builder.live_added"),
		LiveRemoved:        translator.T("workflow.builder.live_removed"),
		LiveMoved:          translator.T("workflow.builder.live_moved"),
		LiveFieldAdded:     translator.T("workflow.builder.live_field_added"),
		LiveFieldRemoved:   translator.T("workflow.builder.live_field_removed"),
		Saved:              translator.T("workflow.save.saved"),
		Dirty:              translator.T("workflow.save.dirty"),
		BlockedOne:         translator.T("workflow.save.blocked_one"),
		BlockedOther:       translator.T("workflow.save.blocked_other"),
	}
}

// workflowPath is the canonical location of a category's builder.
func workflowPath(categoryID int64) string {
	return "/categories/" + strconv.FormatInt(categoryID, 10) + "/workflow"
}

// blankStepView is a NEW step of a kind: what the browser clones from a
// <template> when the operator adds one. The desk is unset and a form asks the
// requester with nothing collected, which is exactly what the save-time
// validation refuses until the operator fills the step in.
func blankStepView(translator i18n.Translator, kind domain.StepType, desks []deskOption) workflowStepView {
	step := domain.WorkflowStep{
		Type:         domain.StepAssignToDesk,
		AssignToDesk: &domain.AssignToDeskStep{Strategy: domain.StrategyClaim},
	}
	if kind == domain.StepForm {
		step = domain.WorkflowStep{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorRequester}}
	}
	return workflowStepView{
		Position: 1,
		ID:       "workflow-step-__uid__",
		Kind:     step.Type,
		Step:     step,
		Summary:  workflowStepSummary(translator, step, desks),
		Selected: true,
		Blank:    true,
	}
}

func workflowStepViews(translator i18n.Translator, definition domain.WorkflowDefinition, selected int, desks []deskOption) []workflowStepView {
	views := make([]workflowStepView, 0, len(definition))
	for i, step := range definition {
		views = append(views, workflowStepView{
			Position:    i + 1,
			ID:          "workflow-step-" + strconv.Itoa(i+1),
			Kind:        step.Type,
			Summary:     workflowStepSummary(translator, step, desks),
			Step:        step,
			Selected:    i == selected,
			CanMoveUp:   i > 0,
			CanMoveDown: i+1 < len(definition),
		})
	}
	return views
}

// workflowStepSummary is the one line a collapsed card shows of what the step
// does: for routing, the desk and how it is taken; for a person step, who
// answers and what it collects. Every word is a catalogue message and every
// admin-authored value travels as data, so the line follows the instance
// language.
func workflowStepSummary(translator i18n.Translator, step domain.WorkflowStep, desks []deskOption) string {
	switch step.Type {
	case domain.StepAssignToDesk:
		if step.AssignToDesk == nil || step.AssignToDesk.DeskID <= 0 {
			return translator.T("workflow.step.choose_desk")
		}
		return translator.Tf("workflow.step.summary_assign",
			deskName(step.AssignToDesk.DeskID, desks),
			translator.T("workflow.editor.strategy."+string(step.AssignToDesk.Strategy)))
	case domain.StepForm:
		actor := string(domain.FormActorRequester)
		if step.Form != nil && step.Form.Actor == domain.FormActorAssignee {
			actor = string(domain.FormActorAssignee)
		}
		detail := translator.T("workflow.step.no_fields")
		if step.Form != nil {
			switch {
			case len(step.Form.Fields) > 0:
				key := "workflow.step.field_count_other"
				if len(step.Form.Fields) == 1 {
					key = "workflow.step.field_count_one"
				}
				detail = translator.Tf(key, strconv.Itoa(len(step.Form.Fields)))
				required := 0
				for _, field := range step.Form.Fields {
					if field.Required {
						required++
					}
				}
				if required > 0 {
					requiredKey := "workflow.step.required_count_other"
					if required == 1 {
						requiredKey = "workflow.step.required_count_one"
					}
					detail += ", " + translator.Tf(requiredKey, strconv.Itoa(required))
				}
			case strings.TrimSpace(step.Form.Instructions) != "":
				detail = strings.Join(strings.Fields(step.Form.Instructions), " ")
			}
		}
		return translator.Tf("workflow.step.summary_person",
			translator.T("workflow.step.actor."+actor), detail)
	default:
		return translator.T("workflow.step.configure")
	}
}

// deskName resolves a referenced desk to its display name, falling back to the
// raw id when the desk is not in the option set.
func deskName(id int64, desks []deskOption) string {
	for _, d := range desks {
		if d.ID == id {
			return d.Name
		}
	}
	return "Desk " + strconv.FormatInt(id, 10)
}

// parseBuilderDefinition reads the submitted definition and its on-finish
// setting. The definition is ONE canonical JSON array: an unparsable document or
// an unknown ending is a blocking page-level issue, never a silently empty
// definition and never an issue anchored to a step that does not exist. The two
// are independent findings: an unknown ending is a finding ABOUT the submitted
// definition, so the parsed definition is still returned and the refused page
// keeps the operator's steps.
func parseBuilderDefinition(r *http.Request) (domain.WorkflowDefinition, domain.OnFinish, []domain.WorkflowValidationIssue) {
	onFinish := domain.OnFinish(strings.TrimSpace(r.PostFormValue("on_finish")))
	if onFinish == "" {
		onFinish = domain.OnFinishLeaveOpen
	}
	var issues []domain.WorkflowValidationIssue
	if !onFinish.Valid() {
		issues = append(issues, domain.WorkflowValidationIssue{
			Step: 0, Field: "on_finish", Key: "error.workflow.on_finish", Args: []any{0, string(onFinish)},
			Message: "unknown on-finish setting " + strconv.Quote(string(onFinish)),
		})
	}
	raw := strings.TrimSpace(r.PostFormValue("definition"))
	if raw == "" {
		return nil, onFinish, append(issues, domain.WorkflowValidationIssue{Step: 0, Field: "definition", Key: "error.workflow_definition_required",
			Message: "the workflow definition is required"})
	}
	definition, err := domain.ParseWorkflowDefinition([]byte(raw))
	if err != nil {
		return nil, onFinish, append(issues, domain.WorkflowValidationIssue{Step: 0, Field: "definition", Key: "error.workflow_definition_invalid",
			Message: "the workflow definition cannot be read: " + err.Error()})
	}
	return definition, onFinish, issues
}
