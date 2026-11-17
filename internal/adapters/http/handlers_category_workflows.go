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

// CategoryWorkflowHandlers owns the builder HTTP surface. Saving IS publishing
// (S3): the page edits the category's current definition and one POST creates the
// next version, guarded by the version number the page was rendered from.
//
// T3 rebuilds this surface around the whole-definition, single-POST wire format
// (S8). Until then the handler is deliberately minimal: a GET renders the current
// version and a POST with action=save stores the submitted definition plus its
// on-finish setting through the guarded save. No step-level action is accepted
// server-side any more, because saving a whole definition replaced them.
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

type workflowStepView struct {
	Index    int
	Position int
	Summary  application.Msg
	// Actor names who performs the step and Outcome names the state the
	// ticket reaches, so a node reads as a builder node rather than a label
	// plus a truncated string (issue #249). Both come from the step itself and
	// are catalogue references, so a Spanish builder card is fully Spanish
	// (issue #335, S8); admin-authored values (a desk name, an instruction) are
	// carried as data inside the message.
	Actor    application.Msg
	Outcome  application.Msg
	Snapshot string
	Step     domain.WorkflowStep
	Selected bool
	Final    bool
	Last     bool

	CanMoveLeft  bool
	CanMoveRight bool
}

// workflowBuilderData is what the builder page renders. The field names are the
// ones the current template reads; T3 replaces both together, so they are kept
// as the template expects and only their meaning moved to the new model:
// DraftRevision is the version number the save is based on (the guard), and the
// "draft author" facts are the current version's saver.
type workflowBuilderData struct {
	pageData
	CategoryID           int64
	CategoryName         string
	Draft                domain.WorkflowDefinition
	Steps                []workflowStepView
	SelectedStepIndex    int
	SelectedStepPosition int
	HasSelection         bool
	Desks                []domain.Desk
	Issues               []domain.WorkflowValidationIssue
	Live                 string
	FocusStep            int
	HasFinal             bool
	OnFinish             domain.OnFinish
	// DraftRevision is the version number the save must carry back: a submission
	// without it is refused rather than applied unguarded.
	DraftRevision int64
	// LiveVersion and the two names/instants are the stored facts of the current
	// version: which version is saved, who saved it and when. They are
	// display-only; an absent fact renders nothing rather than failing the page.
	LiveVersion        int
	PublishedByName    string
	PublishedAt        string
	DraftUpdatedByName string
	DraftUpdatedAt     string
	// CloneSources are the OTHER categories with a saved workflow the builder may
	// reuse. The page's own category is excluded.
	CloneSources []domain.Category
	// CloneError carries a refused clone's comprehensible message back to the
	// page; it is display text only and never input.
	CloneError string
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
	h.renderBuilder(w, r, builder, nil, selectedStepIndex(r, len(builder.Workflow)), "", http.StatusOK)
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
	sourceID, err := strconv.ParseInt(r.Form.Get("source_category_id"), 10, 64)
	if err != nil || sourceID <= 0 {
		h.renderCloneRefused(w, r, targetID, i18n.T(requestLocale(r), "error.clone_source_required"), http.StatusUnprocessableEntity)
		return
	}
	if err := h.workflows.Clone(r.Context(), *userFromContext(r.Context()), sourceID, targetID); err != nil {
		h.renderCloneRefused(w, r, targetID, mapErrorMsg(r, err), statusFor(err))
		return
	}
	saveFeedback(w, r, saveFeedbackSaved, saveFeedbackSuccess)
	redirect(w, r, "/categories/"+strconv.FormatInt(targetID, 10)+"/workflow")
}

// renderCloneRefused re-renders the target's builder with the refusal message
// next to the clone control, leaving the target's own version exactly as it was.
func (h *CategoryWorkflowHandlers) renderCloneRefused(w http.ResponseWriter, r *http.Request, targetID int64, message string, status int) {
	builder, err := h.workflows.GetForBuilder(r.Context(), *userFromContext(r.Context()), targetID)
	if err != nil {
		http.Error(w, mapErrorMsg(r, err), statusFor(err))
		return
	}
	h.renderBuilder(w, r, builder, nil, selectedStepIndex(r, len(builder.Workflow)), message, status)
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
	if err := r.ParseForm(); err != nil {
		httpError(w, r, "error.invalid_request", http.StatusBadRequest)
		return
	}
	if action := r.Form.Get("action"); action != "save" {
		httpError(w, r, "error.unknown_workflow_action", http.StatusUnprocessableEntity)
		return
	}
	definition, onFinish, issues := parseBuilderDefinition(r)
	selection := selectedStepIndex(r, len(definition))
	if len(issues) > 0 {
		h.renderSubmitted(w, r, categoryID, definition, onFinish, issues, selection, http.StatusUnprocessableEntity)
		return
	}
	expected, err := submittedVersionNo(r)
	if err != nil {
		h.renderVersionConflict(w, r, categoryID, selection)
		return
	}
	actor := *userFromContext(r.Context())
	_, issues, err = h.workflows.SaveVersion(r.Context(), actor, categoryID, definition, onFinish, expected)
	if errors.Is(err, application.ErrVersionConflict) {
		h.renderVersionConflict(w, r, categoryID, selection)
		return
	}
	if err != nil {
		http.Error(w, mapErrorMsg(r, err), statusFor(err))
		return
	}
	if len(issues) > 0 {
		h.renderSubmitted(w, r, categoryID, definition, onFinish, issues, selection, http.StatusUnprocessableEntity)
		return
	}
	saveFeedback(w, r, saveFeedbackSaved, saveFeedbackSuccess)
	if r.Header.Get("HX-Request") == "" {
		redirect(w, r, workflowLocation(r, selection))
		return
	}
	h.renderCurrent(w, r, categoryID, selection, http.StatusOK)
}

// versionConflictMessage is the user-facing refusal (S3). It says what happened
// (someone else saved the workflow), that the submitted change was NOT saved, and
// what the page now shows (the current version), so the operator can reapply
// their edit instead of wondering where it went.
const versionConflictMessage = "Another session saved this workflow while you were editing. Your change was not saved; the current version is shown below."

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
	values, ok := r.Form["draft_revision"]
	if !ok || len(values) != 1 {
		return 0, errors.New("the version the edit is based on is required")
	}
	value, err := strconv.ParseInt(values[0], 10, 64)
	if err != nil || value < 0 {
		return 0, errors.New("the version the edit is based on must be a non-negative number")
	}
	return value, nil
}

// renderVersionConflict re-renders the builder from the CURRENT stored version,
// with the message that says the submitted copy was not saved. It writes nothing:
// the newer version stays exactly as it is.
func (h *CategoryWorkflowHandlers) renderVersionConflict(w http.ResponseWriter, r *http.Request, categoryID int64, selection int) {
	builder, err := h.workflows.GetForBuilder(r.Context(), *userFromContext(r.Context()), categoryID)
	if err != nil {
		http.Error(w, mapErrorMsg(r, err), statusFor(err))
		return
	}
	h.renderBuilder(w, r, builder,
		[]domain.WorkflowValidationIssue{{Step: 1, Field: "version", Message: versionConflictMessage, Key: versionConflictKey}},
		selection, "", http.StatusConflict)
}

func workflowLocation(r *http.Request, selection int) string {
	if selection < 0 || r.FormValue("selected_step_index") == "" {
		return r.URL.Path
	}
	return r.URL.Path + "?selected_step_index=" + strconv.Itoa(selection)
}

func selectedStepIndex(r *http.Request, total int) int {
	if total == 0 {
		return -1
	}
	raw := r.FormValue("selected_step_index")
	if raw == "" {
		raw = r.URL.Query().Get("selected_step_index")
	}
	index, err := strconv.Atoi(raw)
	if err != nil || index < 0 || index >= total {
		return 0
	}
	return index
}

func (h *CategoryWorkflowHandlers) deskOptions(r *http.Request) []domain.Desk {
	desks, err := h.desks.List(r.Context(), *userFromContext(r.Context()))
	if err != nil {
		return nil
	}
	return desks
}

// renderSubmitted renders the SUBMITTED definition with its issues, so the
// operator keeps the edit that was refused instead of losing it.
func (h *CategoryWorkflowHandlers) renderSubmitted(w http.ResponseWriter, r *http.Request, categoryID int64, definition domain.WorkflowDefinition, onFinish domain.OnFinish, issues []domain.WorkflowValidationIssue, focus, status int) {
	stored, err := h.workflows.GetForBuilder(r.Context(), *userFromContext(r.Context()), categoryID)
	if err != nil {
		http.Error(w, mapErrorMsg(r, err), statusFor(err))
		return
	}
	// The guard the next save carries is still the STORED version: the refused
	// submission changed nothing.
	stored.Workflow = definition
	stored.OnFinish = onFinish
	h.renderBuilder(w, r, stored, issues, focus, "", status)
}

// renderCurrent renders the category's stored version.
func (h *CategoryWorkflowHandlers) renderCurrent(w http.ResponseWriter, r *http.Request, categoryID int64, focus, status int) {
	builder, err := h.workflows.GetForBuilder(r.Context(), *userFromContext(r.Context()), categoryID)
	if err != nil {
		http.Error(w, mapErrorMsg(r, err), statusFor(err))
		return
	}
	h.renderBuilder(w, r, builder, nil, focus, "", status)
}

// renderBuilder is the single render entry point: it resolves the category, the
// desk options and the clone sources, and composes the page data.
func (h *CategoryWorkflowHandlers) renderBuilder(w http.ResponseWriter, r *http.Request, builder application.WorkflowBuilder, issues []domain.WorkflowValidationIssue, focus int, cloneError string, status int) {
	category, err := h.categories.GetByID(r.Context(), builder.CategoryID)
	if err != nil {
		http.Error(w, mapErrorMsg(r, err), statusFor(err))
		return
	}
	desks := h.deskOptions(r)
	selection := focus
	if selection < 0 {
		selection = selectedStepIndex(r, len(builder.Workflow))
	}
	steps := workflowStepViews(builder.Workflow, selection, desks)
	data := workflowBuilderData{
		pageData:          pageDataFrom(r, "categories"),
		CategoryID:        builder.CategoryID,
		CategoryName:      category.Name,
		Draft:             builder.Workflow,
		Steps:             steps,
		SelectedStepIndex: selection, SelectedStepPosition: selection + 1,
		HasSelection: selection >= 0 && selection < len(steps),
		Desks:        desks,
		Issues:       issues,
		FocusStep:    focus,
		OnFinish:     builder.OnFinish,
		HasFinal:     hasTerminalStep(builder.Workflow),
		CloneSources: h.cloneSources(r, builder.CategoryID),
		CloneError:   cloneError,

		DraftRevision:      builder.VersionNo,
		LiveVersion:        int(builder.VersionNo),
		PublishedByName:    builder.SavedBy,
		PublishedAt:        formatDisplayTime(builder.SavedAt),
		DraftUpdatedByName: builder.SavedBy,
		DraftUpdatedAt:     formatDisplayTime(builder.SavedAt),
	}
	data.PageFoundationAssets = true
	data.WorkflowAssets = true
	h.renderer.Render(w, r, "category_workflow", "workflow_builder", data, status)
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

func workflowStepViews(draft domain.WorkflowDefinition, selected int, desks []domain.Desk) []workflowStepView {
	views := make([]workflowStepView, 0, len(draft))
	for i, step := range draft {
		raw, _ := json.Marshal(step)
		canRight := i+1 < len(draft) && !isTerminalStep(draft[i+1].Type)
		views = append(views, workflowStepView{
			Index: i, Position: i + 1,
			Summary:  workflowStepSummary(step, desks),
			Actor:    workflowStepActor(step, desks),
			Outcome:  workflowStepOutcome(step),
			Snapshot: string(raw), Step: step,
			Selected: i == selected,
			Final:    isTerminalStep(step.Type) && i == len(draft)-1,
			Last:     i == len(draft)-1,

			CanMoveLeft:  i > 0 && !isTerminalStep(step.Type),
			CanMoveRight: canRight && !isTerminalStep(step.Type),
		})
	}
	return views
}

// isTerminalStep reports whether a step type is one of the RUNTIME finish steps.
// An authored definition never contains one (the finish setting produces it), so
// this only answers false for stored definitions; the builder keeps asking
// because the template still renders a final node.
func isTerminalStep(typ domain.StepType) bool {
	return typ == domain.StepResolve || typ == domain.StepClose
}

func workflowStepSummary(step domain.WorkflowStep, desks []domain.Desk) application.Msg {
	switch step.Type {
	case domain.StepAssignToDesk:
		if step.AssignToDesk != nil && step.AssignToDesk.DeskID > 0 {
			return application.Data(deskName(step.AssignToDesk.DeskID, desks))
		}
		return application.MsgRef("workflow.step.choose_desk")
	case domain.StepForm:
		if step.Form == nil || len(step.Form.Fields) == 0 {
			// An instructions-only step is complete in itself: it asks for nothing.
			if step.Form != nil && strings.TrimSpace(step.Form.Instructions) != "" {
				return application.Data(strings.Join(strings.Fields(step.Form.Instructions), " "))
			}
			return application.MsgRef("workflow.step.no_fields")
		}
		// The actor is a separate node fact now, so the summary carries only
		// what the step collects instead of repeating the actor.
		key := "workflow.step.field_count_other"
		if len(step.Form.Fields) == 1 {
			key = "workflow.step.field_count_one"
		}
		return application.MsgRef(key, application.Text(strconv.Itoa(len(step.Form.Fields))))
	case domain.StepResolve, domain.StepClose:
		return application.MsgRef("workflow.step.runs_automatically")
	default:
		return application.MsgRef("workflow.step.configure")
	}
}

// workflowStepActor names who performs a step, distinct from the automatic
// terminal and least-loaded routing where no person acts. It returns the zero
// message for a kind with no actor.
func workflowStepActor(step domain.WorkflowStep, desks []domain.Desk) application.Msg {
	switch step.Type {
	case domain.StepAssignToDesk:
		if step.AssignToDesk != nil && step.AssignToDesk.Strategy == domain.StrategyLeastLoaded {
			return application.MsgRef("workflow.step.actor.automatic")
		}
		if step.AssignToDesk != nil && step.AssignToDesk.DeskID > 0 {
			return application.MsgRef("workflow.step.actor.members_of", application.Text(deskName(step.AssignToDesk.DeskID, desks)))
		}
		return application.MsgRef("workflow.step.actor.members_of_desk")
	case domain.StepForm:
		if step.Form != nil && step.Form.Actor == domain.FormActorAssignee {
			return application.MsgRef("workflow.step.actor.assignee")
		}
		return application.MsgRef("workflow.step.actor.requester")
	case domain.StepResolve, domain.StepClose:
		return application.MsgRef("workflow.step.actor.automatic")
	default:
		return application.Msg{}
	}
}

// workflowStepOutcome names the state the ticket reaches. A form leaves the state
// alone, so it has no outcome; routing moves the ticket into progress and the
// runtime finish steps resolve (and close) it.
func workflowStepOutcome(step domain.WorkflowStep) application.Msg {
	switch step.Type {
	case domain.StepAssignToDesk:
		return application.MsgRef("workflow.step.outcome.in_progress")
	case domain.StepResolve:
		return application.MsgRef("workflow.step.outcome.resolved")
	case domain.StepClose:
		return application.MsgRef("workflow.step.outcome.resolved_closed")
	default:
		return application.Msg{}
	}
}

// deskName resolves a referenced desk to its display name, falling back to the
// raw id when the desk is not in the option set.
func deskName(id int64, desks []domain.Desk) string {
	for _, d := range desks {
		if d.ID == id {
			return d.Name
		}
	}
	return "Desk " + strconv.FormatInt(id, 10)
}

// hasTerminalStep reports whether the definition already holds a runtime finish
// step. Authored definitions never do, so the builder's "cannot add another
// ending" control stays available.
func hasTerminalStep(d domain.WorkflowDefinition) bool {
	for _, s := range d {
		if isTerminalStep(s.Type) {
			return true
		}
	}
	return false
}

// parseBuilderDefinition reads the submitted definition and its on-finish
// setting. The definition is ONE canonical JSON array (the wire format the
// rebuilt builder will post); an unparsable document is a blocking issue, never a
// silently empty definition.
func parseBuilderDefinition(r *http.Request) (domain.WorkflowDefinition, domain.OnFinish, []domain.WorkflowValidationIssue) {
	onFinish := domain.OnFinish(strings.TrimSpace(r.Form.Get("on_finish")))
	if onFinish == "" {
		onFinish = domain.OnFinishLeaveOpen
	}
	if !onFinish.Valid() {
		return nil, onFinish, []domain.WorkflowValidationIssue{{
			Step: 1, Field: "on_finish", Key: "error.workflow.on_finish", Args: []any{string(onFinish)},
			Message: "Step 1: unknown on-finish setting " + strconv.Quote(string(onFinish)),
		}}
	}
	raw := r.Form.Get("draft")
	if strings.TrimSpace(raw) == "" {
		return nil, onFinish, builderIssue("the workflow definition is required")
	}
	definition, err := domain.ParseWorkflowDefinition([]byte(raw))
	if err != nil {
		return nil, onFinish, builderIssue(err.Error())
	}
	return definition, onFinish, nil
}

func builderIssue(message string) []domain.WorkflowValidationIssue {
	return []domain.WorkflowValidationIssue{{Step: 1, Field: "steps", Message: "Step 1: " + message}}
}
