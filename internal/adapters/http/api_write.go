package httpadapter

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// APIWriteServices uses the same services and atomic workflow apply path as
// the browser. Configure after WithReads and before serving requests.
type APIWriteServices struct {
	Comments *application.CommentService
	Runner   *application.WorkflowRunner
	Workflow application.WorkflowUnitOfWork
}

func (h *APIHandlers) WithWrites(writes APIWriteServices) *APIHandlers {
	h.writes = writes
	h.mux.HandleFunc("POST /api/v1/tickets", h.createTicket)
	h.mux.HandleFunc("POST /api/v1/tickets/{id}/transition", h.transitionTicket)
	h.mux.HandleFunc("POST /api/v1/tickets/{id}/comments", h.addComment)
	h.mux.HandleFunc("POST /api/v1/tickets/{id}/confirm", h.confirmTicket)
	h.mux.HandleFunc("POST /api/v1/tickets/{id}/reject", h.rejectTicket)
	h.mux.HandleFunc("POST /api/v1/tickets/{id}/workflow/steps/{position}/complete", h.completeTicketWorkflow)
	return h
}

func apiTicketID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeProblem(w, r, problemNotFound, "")
		return 0, false
	}
	return id, true
}

func (h *APIHandlers) createTicket(w http.ResponseWriter, r *http.Request) {
	if !requireScope(w, r, domain.ScopeTicketsWrite) {
		return
	}
	var in struct {
		CategoryID  int64           `json:"category_id"`
		Title       string          `json:"title"`
		Description string          `json:"description"`
		Priority    domain.Priority `json:"priority"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	ticket, err := h.reads.Tickets.Create(r.Context(), *userFromContext(r.Context()), application.CreateTicketInput{
		CategoryID: in.CategoryID, Title: in.Title, Description: in.Description, Priority: in.Priority,
	})
	if err != nil {
		writeErrorProblem(w, r, err)
		return
	}
	// Creation returns a receipt, not a scoped detail read: an agent service
	// without tickets:all may create but cannot subsequently open the ticket.
	item, err := h.ticketItem(r.Context(), ticket, nil, nil)
	if err != nil {
		writeErrorProblem(w, r, err)
		return
	}
	w.Header().Set("Location", "/api/v1/tickets/"+strconv.FormatInt(ticket.ID, 10))
	writeJSON(w, http.StatusCreated, item)
}

func (h *APIHandlers) transitionTicket(w http.ResponseWriter, r *http.Request) {
	if !requireScope(w, r, domain.ScopeTicketsWrite) {
		return
	}
	var in struct {
		State  domain.State `json:"state"`
		Reason string       `json:"reason"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	id, ok := apiTicketID(w, r)
	if !ok {
		return
	}
	_, err := h.reads.Tickets.Transition(r.Context(), *userFromContext(r.Context()), id, in.State, in.Reason)
	h.finishTicketWrite(w, r, id, err)
}

func (h *APIHandlers) finishTicketWrite(w http.ResponseWriter, r *http.Request, id int64, err error) {
	if errors.Is(err, domain.ErrNotFound) {
		writeProblem(w, r, problemNotFound, "")
		return
	}
	if err != nil {
		writeErrorProblem(w, r, err)
		return
	}
	h.writeTicketDetail(w, r, id, http.StatusOK)
}

func (h *APIHandlers) addComment(w http.ResponseWriter, r *http.Request) {
	// Visibility selects the required scope. Reject a key with neither comment
	// scope before decoding; check the specific scope before any service read.
	p, _ := r.Context().Value(ctxKeyAPIPrincipal{}).(*application.APIPrincipal)
	if p == nil || (!p.HasScope(domain.ScopeCommentsWrite) && !p.HasScope(domain.ScopeCommentsInternal)) {
		requireScope(w, r, domain.ScopeCommentsWrite)
		return
	}
	var in struct {
		Body       string `json:"body"`
		Visibility string `json:"visibility"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	scope := domain.ScopeCommentsWrite
	if strings.TrimSpace(in.Visibility) == string(domain.CommentInternal) {
		scope = domain.ScopeCommentsInternal
	}
	if !requireScope(w, r, scope) {
		return
	}
	id, ok := apiTicketID(w, r)
	if !ok {
		return
	}
	c, err := h.writes.Comments.Add(r.Context(), *userFromContext(r.Context()), id, in.Body, in.Visibility)
	if errors.Is(err, domain.ErrNotFound) {
		writeProblem(w, r, problemNotFound, "")
		return
	}
	if err != nil {
		writeErrorProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, apiComment{ID: c.ID, Author: apiHistoricalActor{ID: c.AuthorUserID, Name: c.Author}, Visibility: string(c.Visibility), Body: c.Body, CreatedAt: apiTimestamp(c.CreatedAt)})
}

func (h *APIHandlers) confirmTicket(w http.ResponseWriter, r *http.Request) {
	h.resolveTicket(w, r, true)
}

func (h *APIHandlers) rejectTicket(w http.ResponseWriter, r *http.Request) {
	h.resolveTicket(w, r, false)
}

func (h *APIHandlers) resolveTicket(w http.ResponseWriter, r *http.Request, confirm bool) {
	if !requireScope(w, r, domain.ScopeTicketsWrite) {
		return
	}
	var in struct{}
	if !decodeJSON(w, r, &in) {
		return
	}
	id, ok := apiTicketID(w, r)
	if !ok {
		return
	}
	actor := *userFromContext(r.Context())
	var err error
	if confirm {
		_, err = h.reads.Tickets.ConfirmResolution(r.Context(), actor, id)
	} else {
		_, err = h.reads.Tickets.RejectResolution(r.Context(), actor, id, "")
	}
	h.finishTicketWrite(w, r, id, err)
}

// apiClaimActor marks a pending step that the whole desk may take, where a
// person step names its requester or assignee.
const apiClaimActor = "claim"

// claimRefusalMessage is the documented 403 for a claim the caller cannot take:
// the claimant must be an active agent-or-above member of the step's desk.
const claimRefusalMessage = "claim requires an active agent who belongs to the step's desk"

// claimableDesk answers whether actor may take the claim step on deskID, and the
// desk's name when he may. The predicate is the browser claim control's own — an
// active agent-or-above account that belongs to the desk — and the unit of work
// re-proves it inside its immediate transaction, which therefore stays the final
// guard against a membership change between this read and that write. An
// unprovable answer (no wired desk store, a failed read) is a false, so neither
// the projection nor the write guard ever guesses.
func (h *APIHandlers) claimableDesk(ctx context.Context, actor domain.User, deskID int64) (string, bool) {
	if h.reads.Desks == nil || !actor.Active || !actor.Role.AtLeast(domain.RoleAgent) {
		return "", false
	}
	desk, err := h.reads.Desks.GetByID(ctx, deskID)
	if err != nil {
		return "", false
	}
	members, err := h.reads.Desks.ListMembers(ctx, deskID)
	if err != nil {
		return "", false
	}
	for _, member := range members {
		if member.ID == actor.ID && member.Active && member.Role.AtLeast(domain.RoleAgent) {
			return desk.Name, true
		}
	}
	return "", false
}

func (h *APIHandlers) completeTicketWorkflow(w http.ResponseWriter, r *http.Request) {
	if !requireScope(w, r, domain.ScopeTicketsWrite) {
		return
	}
	var in struct {
		Answers []struct {
			Position int      `json:"position"`
			Values   []string `json:"values"`
		} `json:"answers"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	id, ok := apiTicketID(w, r)
	if !ok {
		return
	}
	actor := *userFromContext(r.Context())
	if _, err := h.reads.Tickets.GetByID(r.Context(), actor, id); err != nil {
		h.finishTicketWrite(w, r, id, err)
		return
	}
	snap, err := h.reads.Runs.GetWorkflowExecution(r.Context(), id)
	if err != nil {
		writeErrorProblem(w, r, err)
		return
	}
	pos, err := strconv.Atoi(r.PathValue("position"))
	if err != nil || pos < 1 || snap == nil || snap.Run == nil || snap.Run.Status != "active" || pos-1 != snap.Run.CurrentStepIndex || pos > len(snap.Workflow) {
		writeErrorProblem(w, r, domain.NewWorkflowPositionConflictError("workflow position conflict"))
		return
	}
	var raw application.RawPositionalValues
	for _, answer := range in.Answers {
		raw = append(raw, application.RawPositionalValue{Position: answer.Position, Values: answer.Values})
	}
	// The pending step is one of two things: a person step, whose fields are
	// answered by zero-based position (an instructions-only step has no fields,
	// so it is completed with no answers at all), or a desk claim, which is taken
	// with no answers. Anything else is automatic and never waits for a human.
	step := snap.Workflow[pos-1]
	switch {
	case step.Type == domain.StepForm && step.Form != nil:
		if raw, err = validatePositionalAnswers(raw, len(step.Form.Fields)); err != nil {
			writeErrorProblem(w, r, err)
			return
		}
	case step.Type == domain.StepAssignToDesk && step.AssignToDesk != nil:
		if step.AssignToDesk.Strategy != domain.StrategyClaim {
			writeErrorProblem(w, r, &domain.ValidationError{Field: "state", Message: "automatic step", Key: "error.workflow_automatic_step"})
			return
		}
		if len(raw) > 0 {
			writeErrorProblem(w, r, &domain.ValidationError{Field: "answers", Message: "claim posts no form values", Key: "error.workflow_claim_form"})
			return
		}
		if _, ok := h.claimableDesk(r.Context(), actor, step.AssignToDesk.DeskID); !ok {
			// A claim is a personal decision: the caller must be an active
			// agent-or-above member of the step's desk. This decides the answer before
			// anything is planned; the unit of work rechecks the same facts in its
			// transaction, so a membership change after this read still refuses there.
			writeProblem(w, r, problemForbidden, claimRefusalMessage)
			return
		}
		raw = nil
	case step.Type == domain.StepForm || step.Type == domain.StepAssignToDesk:
		// A step whose type is known but config is missing cannot come from a
		// saved version, which is validated on the way in; the runner rechecks it
		// before any write and answers for this impossible shape.
	default:
		writeErrorProblem(w, r, &domain.ValidationError{Field: "state", Message: "workflow step cannot complete in current ticket state", Key: "error.workflow_step_state"})
		return
	}
	plan, err := h.writes.Runner.PlanComplete(r.Context(), *snap, application.CompleteWorkflowCommand{
		TicketID: id, ActorUserID: actor.ID, ActorName: actor.Name, ExpectedPosition: pos, RawAnswers: raw,
	})
	if err == nil {
		_, err = h.writes.Workflow.ApplyWorkflowPlan(r.Context(), plan)
	}
	h.finishTicketWrite(w, r, id, err)
}

type apiWorkflow struct {
	CurrentPosition int `json:"current_position"`
	// OnFinish is what the pinned version does to the ticket when its last step
	// completes. It is a setting of the version, never a step of the definition.
	OnFinish    string          `json:"on_finish"`
	PendingStep *apiPendingStep `json:"pending_step"`
}

// apiPendingStep is the step the caller may complete now. For a person step it
// says who acts, what the step asks of them and which fields they answer (an
// instructions-only step has none). For a desk claim it says who acts — the
// literal "claim", which is not a person-step actor — names the desk whose
// member may take it in desk, and carries no instructions or fields, because a
// claim asks for nothing.
type apiPendingStep struct {
	Position     int            `json:"position"`
	Actor        string         `json:"actor"`
	Instructions string         `json:"instructions"`
	Fields       []apiFormField `json:"fields"`
	// Desk is the step's desk name, present only for a claim.
	Desk string `json:"desk,omitempty"`
}

// Like the browser checklist (TicketHandlers.claimFor), only the persisted
// requester/assignee may act on a person step (queue-wide ticket access does not
// confer identity), and only an active agent-or-above member of the step's desk
// may take a claim. Automatic and completed steps expose no action.
func (h *APIHandlers) apiWorkflowFor(ctx context.Context, snap *application.WorkflowExecutionSnapshot, actor domain.User) *apiWorkflow {
	if snap == nil || snap.Run == nil || snap.Ticket == nil {
		return nil
	}
	cur := snap.Run.CurrentStepIndex
	// A finished run's stored cursor is past its last step, and the finish setting
	// is walked as one more: the projection never lets that runtime step appear as
	// a position, so a completed run answers the same number whether its ending is
	// leave-open or resolve/close.
	if cur > len(snap.Workflow) || cur < 0 {
		cur = len(snap.Workflow)
	}
	out := &apiWorkflow{CurrentPosition: cur + 1, OnFinish: string(snap.OnFinish)}
	if snap.Run.Status != "active" || cur >= len(snap.Workflow) || domain.IsClosed(snap.Ticket.State) {
		return out
	}
	step := snap.Workflow[cur]
	if step.Type == domain.StepAssignToDesk && step.AssignToDesk != nil && step.AssignToDesk.Strategy == domain.StrategyClaim {
		// A claim waits on the whole desk, not on one person: its pending step is
		// the desk's, and it is exposed only to a caller the claim would accept, so
		// the control never promises work the claim then refuses. An unprovable
		// answer (no wired desk store, or a failed read) exposes nothing.
		if deskName, ok := h.claimableDesk(ctx, actor, step.AssignToDesk.DeskID); ok {
			out.PendingStep = &apiPendingStep{Position: cur + 1, Actor: apiClaimActor, Desk: deskName, Fields: []apiFormField{}}
		}
		return out
	}
	ticket := snap.Ticket
	canAct := ticket.UserID != nil && *ticket.UserID == actor.ID
	if step.Type == domain.StepForm && step.Form != nil && step.Form.Actor == domain.FormActorRequester {
		canAct = ticket.RequesterUserID != nil && *ticket.RequesterUserID == actor.ID
	}
	if !canAct || step.Type != domain.StepForm || step.Form == nil {
		return out
	}
	pending := &apiPendingStep{
		Position: cur + 1, Actor: string(step.Form.Actor), Instructions: step.Form.Instructions,
		Fields: make([]apiFormField, 0, len(step.Form.Fields)),
	}
	for _, field := range step.Form.Fields {
		pending.Fields = append(pending.Fields, apiFormField{Name: field.Key, Label: field.Label, Type: string(field.Kind), Required: field.Required, Options: append([]string{}, field.Options...)})
	}
	out.PendingStep = pending
	return out
}
