package httpadapter

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// Issue #541: the ticket actions that need a reason or a note ask for it in a
// dialog, refuse in that dialog with the server's own message, and leave the
// typed text in Activity as the body of the action's card.

// The reason refusals of reassign, cancel and reopen read as sentences in the
// interface (issue #541); the API keeps the domain's own lowercase bytes.
const (
	reassignReasonSentence = "A reason is required to reassign the ticket."
	cancelReasonSentence   = "A reason is required to cancel the ticket."
	reopenReasonSentence   = "A reason is required to reopen the ticket."
)

// dialogMarkup returns the <dialog> element with the given id, or "" when the
// page does not render it.
func dialogMarkup(body, id string) string {
	start := strings.Index(body, `<dialog id="`+id+`"`)
	if start < 0 {
		return ""
	}
	end := strings.Index(body[start:], `</dialog>`)
	if end < 0 {
		return ""
	}
	return body[start : start+end]
}

func TestTicketReassignAsksForAReason(t *testing.T) {
	h := newHarness(t)
	carla := seedUserRole(t, h.store, "Carla Admin", "carla-541@tkt.test", domain.RoleAgent)
	eva := seedUserRole(t, h.store, "Eva Agente Con Un Nombre Bastante Largo", "eva-541@tkt.test", domain.RoleAgent)
	tkt := h.seedTicket(t, "Shared folder access", nil)
	path := ticketPath(tkt.ID)

	// Assigning a ticket that has no assignee keeps saving directly.
	rec := h.postForm(t, path+"/assign", url.Values{"user_id": {itoa(carla.ID)}}, false)
	wantRedirect(t, rec, http.StatusSeeOther, path)

	// The assigned ticket renders the Reassign dialog naming the current
	// assignee, and the picker form tells the script whom it would replace.
	body := h.get(t, path, true).Body.String()
	dialog := dialogMarkup(body, "ticket-reassign-dialog")
	for _, want := range []string{
		`<h2 id="ticket-reassign-dialog-title">Reassign ticket</h2>`,
		`<p id="ticket-reassign-dialog-copy">Everyone who can open the ticket will see the reason in Activity.</p>`,
		`<dt>From</dt><dd><span class="person-mark" aria-hidden="true">CA</span><span class="reassign-name" title="Carla Admin">Carla Admin</span></dd>`,
		`<dt>To</dt>`,
		`for="reassign-reason">Reason`,
		`name="reason" rows="3" required`,
		`data-dialog-close>Cancel</button><button class="btn primary" type="submit">Reassign</button>`,
	} {
		if !strings.Contains(dialog, want) {
			t.Errorf("reassign dialog must contain %q, got: %s", want, dialog)
		}
	}
	if strings.Contains(dialog, "data-open-on-load") || strings.Contains(dialog, `-copy" open`) {
		t.Errorf("the dialog must start closed, got: %s", dialog)
	}
	if !strings.Contains(body, `data-reassign-from="`+itoa(carla.ID)+`"`) {
		t.Errorf("the assignee picker must name the current assignee for the script, got: %s", body)
	}

	// A reassignment without a reason (the picker without scripts, or an empty
	// dialog) is refused with the server's own message INSIDE the dialog, which
	// renders open with the person asked for in its To row. Nothing changes.
	for _, hx := range []bool{true, false} {
		rec = h.postForm(t, path+"/assign", url.Values{"user_id": {itoa(eva.ID)}, "reason": {"  "}}, hx)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("hx=%v: status = %d, want 422", hx, rec.Code)
		}
		refused := dialogMarkup(rec.Body.String(), "ticket-reassign-dialog")
		for _, want := range []string{
			`open data-open-on-load`,
			`<p class="hold-dialog-error" role="alert">` + reassignReasonSentence + `</p>`,
			`data-reassign-initials>EL</span><span class="reassign-name" data-reassign-name title="` + eva.Name + `">` + eva.Name + `</span>`,
			`name="user_id" value="` + itoa(eva.ID) + `"`,
		} {
			if !strings.Contains(refused, want) {
				t.Errorf("hx=%v: refused dialog must contain %q, got: %s", hx, want, refused)
			}
		}
		view, err := h.tickets.GetByID(t.Context(), *h.admin, tkt.ID)
		if err != nil {
			t.Fatal(err)
		}
		if view.Ticket.UserID == nil || *view.Ticket.UserID != carla.ID {
			t.Fatalf("hx=%v: a refused reassignment changed the assignee to %v", hx, view.Ticket.UserID)
		}
	}

	// With a reason the reassignment saves, and Activity draws an accent card
	// whose sentence emphasises the new assignee and whose body is the reason.
	rec = h.postForm(t, path+"/assign", url.Values{"user_id": {itoa(eva.ID)}, "reason": {"Eva covers HR onboarding this week."}}, false)
	wantRedirect(t, rec, http.StatusSeeOther, path)
	body = h.get(t, path, false).Body.String()
	for _, want := range []string{
		`<article class="timeline-entry timeline-comment timeline-act act-accent">`,
		`reassigned the ticket to <strong class="timeline-value">` + eva.Name + `</strong></span>`,
		`<div class="timeline-body">Eva covers HR onboarding this week.</div>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("activity must contain %q, got: %s", want, body)
		}
	}
	if strings.Contains(body, "reassigned the ticket to "+eva.Name+":") {
		t.Error("the system sentence must not end in a colon")
	}
}

func TestTicketCancelAsksForAReasonAndReopens(t *testing.T) {
	h := newHarness(t)
	tkt := h.seedTicket(t, "Production server down", nil)
	path := ticketPath(tkt.ID)
	h.seedTransition(t, tkt.ID, domain.StateInProgress, "")

	body := h.get(t, path, true).Body.String()
	if !strings.Contains(body, renderedCancelAction(tkt.ID, "danger")) {
		t.Errorf("the header must offer Cancel ticket behind its dialog, got: %s", body)
	}
	dialog := dialogMarkup(body, "ticket-cancel-dialog")
	for _, want := range []string{
		`<h2 id="ticket-cancel-dialog-title">Cancel ticket</h2>`,
		`<p id="ticket-cancel-dialog-copy">The ticket closes unsolved and <strong>` + html.EscapeString(h.admin.Name) + `</strong> will see the reason.</p>`,
		`<input type="hidden" name="to" value="cancelled">`,
		`for="cancel-reason">Reason`,
		`name="reason" rows="3" required`,
		`data-dialog-close>Keep ticket</button><button class="btn" type="submit" data-cancel-confirm>Cancel ticket</button>`,
	} {
		if !strings.Contains(dialog, want) {
			t.Errorf("cancel dialog must contain %q, got: %s", want, dialog)
		}
	}

	// Without a reason — the header button without scripts, or an empty
	// dialog — the cancellation is refused inside the open dialog.
	for _, hx := range []bool{true, false} {
		rec := h.postForm(t, path+"/transition", url.Values{"to": {"cancelled"}}, hx)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("hx=%v: status = %d, want 422", hx, rec.Code)
		}
		refused := dialogMarkup(rec.Body.String(), "ticket-cancel-dialog")
		if !strings.Contains(refused, `open data-open-on-load`) || !strings.Contains(refused, `role="alert">`+cancelReasonSentence+`</p>`) {
			t.Errorf("hx=%v: refused cancel must reopen its dialog with the message, got: %s", hx, refused)
		}
		if got := mustTicket(t, h, tkt.ID).State; got != domain.StateInProgress {
			t.Fatalf("hx=%v: a refused cancel changed the state to %s", hx, got)
		}
	}

	rec := h.postForm(t, path+"/transition", url.Values{"to": {"cancelled"}, "reason": {"Duplicate of TKT-1."}}, false)
	wantRedirect(t, rec, http.StatusSeeOther, path)
	body = h.get(t, path, false).Body.String()
	for _, want := range []string{
		`<article class="timeline-entry timeline-comment timeline-act act-red">`,
		`<span class="timeline-action">cancelled the ticket</span>`,
		`<div class="timeline-body">Duplicate of TKT-1.</div>`,
		renderedReasonOpener(domain.StateInProgress, "Reopen", "primary"),
		`id="ticket-transition-dialog"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("cancelled detail must contain %q, got: %s", want, body)
		}
	}

	// Reopening a cancelled ticket reuses the reopen action; the server
	// enforces its reason.
	rec = h.postForm(t, path+"/transition", url.Values{"to": {"in_progress"}}, false)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), reopenReasonSentence) {
		t.Fatalf("reopen without a reason = %d, want 422 with %q", rec.Code, reopenReasonSentence)
	}
	rec = h.postForm(t, path+"/transition", url.Values{"to": {"in_progress"}, "reason": {"Not a duplicate after all."}}, false)
	wantRedirect(t, rec, http.StatusSeeOther, path)
	if got := mustTicket(t, h, tkt.ID).State; got != domain.StateInProgress {
		t.Fatalf("reopened state = %s, want in_progress", got)
	}
	body = h.get(t, path, false).Body.String()
	if !strings.Contains(body, `<div class="timeline-body">Not a duplicate after all.</div>`) || !strings.Contains(body, `timeline-act act-accent`) {
		t.Errorf("the reopen reason must be the body of an accent card, got: %s", body)
	}
}

// TestTicketReopenRefusalStaysInItsDialog pins issue #541 for Reopen, like the
// reassign and cancel dialogs: a reopen whose reason is empty or whitespace
// (sent past the browser's own check) re-renders the Reopen dialog open, with
// the server's sentence inside it and the typed text kept, from the closed and
// the cancelled states. Nothing changes.
func TestTicketReopenRefusalStaysInItsDialog(t *testing.T) {
	for _, from := range []domain.State{domain.StateClosed, domain.StateCancelled} {
		for _, hx := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/hx=%v", from, hx), func(t *testing.T) {
				h := newHarness(t)
				tkt := h.seedTicket(t, "Printer jam", nil)
				h.seedTransition(t, tkt.ID, domain.StateInProgress, "")
				if from == domain.StateClosed {
					// A legacy ticket has no requester confirmation to wait for.
					h.makeLegacy(t, tkt.ID)
					h.seedTransition(t, tkt.ID, domain.StateResolved, "")
				}
				h.seedTransition(t, tkt.ID, from, "Done.")
				rec := h.postForm(t, ticketPath(tkt.ID)+"/transition", url.Values{"to": {"in_progress"}, "reason": {"   "}}, hx)
				if rec.Code != http.StatusUnprocessableEntity {
					t.Fatalf("status = %d, want 422", rec.Code)
				}
				refused := dialogMarkup(rec.Body.String(), "ticket-transition-dialog")
				for _, want := range []string{
					`open data-open-on-load`,
					`<p class="hold-dialog-error" role="alert">` + reopenReasonSentence + `</p>`,
					`<textarea id="state-reason" name="reason" rows="3" required>   </textarea>`,
				} {
					if !strings.Contains(refused, want) {
						t.Errorf("refused reopen dialog must contain %q, got: %s", want, refused)
					}
				}
				if got := mustTicket(t, h, tkt.ID).State; got != from {
					t.Fatalf("a refused reopen changed the state to %s", got)
				}
			})
		}
	}
}

// TestTicketCancelAuthorizationUnchanged pins that the new dialog changes no
// permission: a requester still cannot cancel, with or without a reason.
func TestTicketCancelAuthorizationUnchanged(t *testing.T) {
	h := newHarness(t)
	requester := seedUserRole(t, h.store, "Rosa", "rosa-541@tkt.test", domain.RoleUser)
	sess := seedSession(t, h.store, requester.ID)
	tkt := createTicketFor(t, h, requester, "Printer jam")
	rec := h.postFormAs(t, ticketPath(tkt.ID)+"/transition", url.Values{"to": {"cancelled"}, "reason": {"never mind"}}, sess.ID)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("requester cancel = %d, want 403", rec.Code)
	}
	if got := mustTicket(t, h, tkt.ID).State; got != domain.StateNew {
		t.Fatalf("a refused requester cancel changed the state to %s", got)
	}
	if body := getDetailAs(t, h, ticketPath(tkt.ID), sess.ID, true).Body.String(); strings.Contains(body, `id="ticket-cancel-dialog"`) {
		t.Errorf("a requester must not get the cancel dialog, got: %s", body)
	}
}

func TestTicketCompleteAndResolveTakesAClosingNote(t *testing.T) {
	h := newHarness(t)
	cat, err := h.categories.Create(t.Context(), "Resolving workflow")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.saveWorkflow(t, cat.ID, domain.WorkflowDefinition{personStep("Diagnose"), personStep("Handle the ticket")}, domain.OnFinishResolve)
	tkt := h.seedTicket(t, "ERP down", func(in *application.CreateTicketInput) { in.CategoryID = cat.ID })
	h.assignTicket(t, tkt.ID, h.admin.ID)
	path := ticketPath(tkt.ID)

	// A step before the last keeps the plain Complete with no dialog.
	body := h.get(t, path, true).Body.String()
	if !strings.Contains(body, `<button class="btn primary workflow-pending-complete" type="submit">Complete</button>`) || strings.Contains(body, "workflow-resolve-dialog") {
		t.Fatalf("the first step must keep a plain Complete, got: %s", body)
	}
	if rec := h.postForm(t, path+"/workflow/steps/1/complete", url.Values{}, true); rec.Code != http.StatusOK {
		t.Fatalf("first step = %d", rec.Code)
	}

	// The last step of a workflow that ends by resolving reads "Complete and
	// resolve" and carries the optional closing-note dialog.
	body = h.get(t, path, true).Body.String()
	dialog := dialogMarkup(body, "workflow-resolve-dialog")
	for _, want := range []string{
		`data-dialog-open="workflow-resolve-dialog" data-dialog-validate aria-haspopup="dialog" aria-controls="workflow-resolve-dialog">Complete and resolve</button>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the last step must offer %q, got: %s", want, body)
		}
	}
	for _, want := range []string{
		`<h2 id="workflow-resolve-dialog-title">Complete and resolve</h2>`,
		`This resolves the ticket; <strong>` + html.EscapeString(h.admin.Name) + `</strong> will read the note and confirm the result.`,
		`<span>Closing note <span class="dialog-optional">(optional)</span></span>`,
		`<textarea id="closing-note" name="closing_note" rows="3"></textarea>`,
		`data-dialog-close>Cancel</button><button class="btn primary" type="submit">Complete and resolve</button>`,
	} {
		if !strings.Contains(dialog, want) {
			t.Errorf("closing-note dialog must contain %q, got: %s", want, dialog)
		}
	}

	rec := h.postForm(t, path+"/workflow/steps/2/complete", url.Values{"closing_note": {"Restarted the ERP service."}}, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("resolving step = %d: %.400s", rec.Code, rec.Body.String())
	}
	if got := mustTicket(t, h, tkt.ID).State; got != domain.StateResolved {
		t.Fatalf("state = %s, want resolved", got)
	}
	body = h.get(t, path, false).Body.String()
	for _, want := range []string{
		`<article class="timeline-entry timeline-comment mine timeline-act act-green">`,
		`<span class="timeline-action">resolved the ticket</span>`,
		`Restarted the ERP service.</div>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("activity must contain %q, got: %s", want, body)
		}
	}
	// One entry for the resolution: the automatic line of the same transition
	// is not shown beside the note.
	if strings.Contains(body, "moved the ticket to resolved") {
		t.Errorf("activity must not repeat the resolution as an automatic line, got: %s", body)
	}
	// The note is a PUBLIC comment: the requester reads it too.
	comments, err := h.store.CommentStore().ListByTicket(t.Context(), tkt.ID, false)
	if err != nil || len(comments) != 1 || !comments[0].ClosingNote || comments[0].Body != "Restarted the ERP service." {
		t.Fatalf("public closing comment = %+v, %v", comments, err)
	}
}

// TestAPITicketKeepsTheNotedResolution pins that merging the closing note with
// its resolution is a decision of the HTML page only (issue #541): the API
// detail of a ticket resolved with a closing note still reports the automatic
// transition to resolved in its timeline, and the note in its
// comments with the ordinary comment shape (the closing-note flag is not part
// of the API).
func TestAPITicketKeepsTheNotedResolution(t *testing.T) {
	f := newAPIFixture(t)
	_, agentToken := apiAgent(t, f)
	h := f.h
	cat, err := h.categories.Create(t.Context(), "Resolving workflow")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.saveWorkflow(t, cat.ID, domain.WorkflowDefinition{personStep("Handle the ticket")}, domain.OnFinishResolve)
	tkt := h.seedTicket(t, "ERP down", func(in *application.CreateTicketInput) { in.CategoryID = cat.ID })
	h.assignTicket(t, tkt.ID, h.admin.ID)
	if rec := h.postForm(t, ticketPath(tkt.ID)+"/workflow/steps/1/complete", url.Values{"closing_note": {"Restarted the ERP service."}}, true); rec.Code != http.StatusOK {
		t.Fatalf("resolving step = %d: %.400s", rec.Code, rec.Body.String())
	}
	comments, err := h.store.CommentStore().ListByTicket(t.Context(), tkt.ID, true)
	if err != nil || len(comments) != 1 {
		t.Fatalf("comments = %+v, %v", comments, err)
	}
	note := comments[0]

	detail := apiObject(t, f.request("GET", fmt.Sprintf("/api/v1/tickets/%d", tkt.ID), "Bearer "+agentToken, "", ""))
	if detail["state"] != "resolved" {
		t.Fatalf("state = %v, want resolved", detail["state"])
	}
	resolved := 0
	for _, raw := range detail["timeline"].([]any) {
		e := raw.(map[string]any)
		if e["action"] == domain.ActionTransition && e["to"] == "resolved" {
			resolved++
		}
	}
	if resolved != 1 {
		raw, _ := json.Marshal(detail["timeline"])
		t.Fatalf("timeline must keep the resolved transition once, got %d in %s", resolved, raw)
	}
	wantComments := []any{map[string]any{
		"id": float64(note.ID), "author": map[string]any{"id": float64(h.admin.ID), "name": h.admin.Name},
		"visibility": "public", "body": "Restarted the ERP service.", "created_at": note.CreatedAt.UTC().Format(time.RFC3339),
	}}
	if got := detail["comments"]; !reflect.DeepEqual(got, wantComments) {
		t.Fatalf("comments = %#v, want %#v", got, wantComments)
	}
}

// TestTicketCompleteWithoutResolvingRefusesANote proves a workflow that ends by
// closing or leaving the ticket open keeps "Complete" and refuses a forged
// closing note with nothing written.
func TestTicketCompleteWithoutResolvingRefusesANote(t *testing.T) {
	for _, finish := range []domain.OnFinish{domain.OnFinishClose, domain.OnFinishLeaveOpen} {
		t.Run(string(finish), func(t *testing.T) {
			h := newHarness(t)
			cat, err := h.categories.Create(t.Context(), "Workflow "+string(finish))
			if err != nil {
				t.Fatalf("create category: %v", err)
			}
			h.saveWorkflow(t, cat.ID, domain.WorkflowDefinition{personStep("Handle the ticket")}, finish)
			tkt := h.seedTicket(t, "Finish "+string(finish), func(in *application.CreateTicketInput) { in.CategoryID = cat.ID })
			h.assignTicket(t, tkt.ID, h.admin.ID)
			path := ticketPath(tkt.ID)
			body := h.get(t, path, true).Body.String()
			if !strings.Contains(body, `type="submit">Complete</button>`) || strings.Contains(body, "Complete and resolve") {
				t.Fatalf("a %s workflow must keep Complete, got: %s", finish, body)
			}
			rec := h.postForm(t, path+"/workflow/steps/1/complete", url.Values{"closing_note": {"forged"}}, true)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("forged note = %d, want 422", rec.Code)
			}
			if comments, _ := h.store.CommentStore().ListByTicket(t.Context(), tkt.ID, true); len(comments) != 0 {
				t.Fatalf("a refused note wrote %d comments", len(comments))
			}
		})
	}
}

func TestTicketRejectResolutionTakesAnOptionalReason(t *testing.T) {
	h := newHarness(t)
	requester := seedUserRole(t, h.store, "Dani Usuario", "dani-541@tkt.test", domain.RoleUser)
	reqSess := seedSession(t, h.store, requester.ID)
	agent := seedUserRole(t, h.store, "Bruno Agente", "bruno-541@tkt.test", domain.RoleAgent)
	agentSess := seedSession(t, h.store, agent.ID)
	tkt := createTicketFor(t, h, requester, "ERP down")
	h.assignTicket(t, tkt.ID, agent.ID)
	h.seedTransition(t, tkt.ID, domain.StateResolved, "")
	path := ticketPath(tkt.ID)

	body := getDetailAs(t, h, path, reqSess.ID, true).Body.String()
	if !strings.Contains(body, `value="reject" data-dialog-open="ticket-reject-dialog" aria-haspopup="dialog" aria-controls="ticket-reject-dialog">No, I still need help</button>`) {
		t.Errorf("the reject answer must open its dialog, got: %s", body)
	}
	dialog := dialogMarkup(body, "ticket-reject-dialog")
	for _, want := range []string{
		`<h2 id="ticket-reject-dialog-title">Return to the team</h2>`,
		`The ticket goes back to <strong>Bruno Agente</strong>.`,
		`<input type="hidden" name="decision" value="reject">`,
		`<span>Reason <span class="dialog-optional">(optional)</span></span>`,
		`<textarea id="reject-reason" name="reason" rows="3"></textarea>`,
		`data-dialog-close>Cancel</button><button class="btn primary" type="submit">No, I still need help</button>`,
	} {
		if !strings.Contains(dialog, want) {
			t.Errorf("reject dialog must contain %q, got: %s", want, dialog)
		}
	}

	rec := h.postFormAs(t, path+"/confirmation", url.Values{"decision": {"reject"}, "reason": {"Accounting still cannot invoice."}}, reqSess.ID)
	wantRedirect(t, rec, http.StatusSeeOther, path)
	if got := mustTicket(t, h, tkt.ID).State; got != domain.StateInProgress {
		t.Fatalf("state = %s, want in_progress", got)
	}
	body = getDetailAs(t, h, path, agentSess.ID, false).Body.String()
	for _, want := range []string{
		`<article class="timeline-entry timeline-comment timeline-act act-red">`,
		`<strong class="timeline-actor">Dani Usuario</strong> <span class="timeline-action">rejected the resolution</span>`,
		`<div class="timeline-body">Accounting still cannot invoice.</div>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("activity must contain %q, got: %s", want, body)
		}
	}
	panel := getDetailAs(t, h, "/notifications", agentSess.ID, false).Body.String()
	for _, want := range []string{
		`<span class="notification-what">The requester rejected the resolution</span>`,
		`<span class="notification-note">“Accounting still cannot invoice.”</span>`,
	} {
		if !strings.Contains(panel, want) {
			t.Errorf("the assignee's notification must contain %q, got: %s", want, panel)
		}
	}
}

// TestTicketRejectResolutionWithoutReason keeps the plain rejection: a one-line
// entry in Activity, no card, and no note on the bell row.
func TestTicketRejectResolutionWithoutReason(t *testing.T) {
	h := newHarness(t)
	requester := seedUserRole(t, h.store, "Dani Usuario", "dani2-541@tkt.test", domain.RoleUser)
	reqSess := seedSession(t, h.store, requester.ID)
	agent := seedUserRole(t, h.store, "Bruno Agente", "bruno2-541@tkt.test", domain.RoleAgent)
	agentSess := seedSession(t, h.store, agent.ID)
	tkt := createTicketFor(t, h, requester, "ERP down")
	h.assignTicket(t, tkt.ID, agent.ID)
	h.seedTransition(t, tkt.ID, domain.StateResolved, "")
	rec := h.postFormAs(t, ticketPath(tkt.ID)+"/confirmation", url.Values{"decision": {"reject"}}, reqSess.ID)
	wantRedirect(t, rec, http.StatusSeeOther, ticketPath(tkt.ID))
	body := getDetailAs(t, h, ticketPath(tkt.ID), agentSess.ID, false).Body.String()
	if !strings.Contains(body, `<span class="timeline-action">rejected the resolution</span>`) || strings.Contains(body, "timeline-act act-") {
		t.Errorf("a rejection without a reason reads the sentence alone, got: %s", body)
	}
	if panel := getDetailAs(t, h, "/notifications", agentSess.ID, false).Body.String(); strings.Contains(panel, `<span class="notification-note">`) {
		t.Errorf("a rejection without a reason adds no note, got: %s", panel)
	}
}

// postFormHXAs is postFormAs as an HTMX request.
func postFormHXAs(t *testing.T, h *harness, path string, form url.Values, sessionID string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Cookie", sessionCookie+"="+sessionID)
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	h.mw.Wrap(h.mux).ServeHTTP(rec, req)
	return rec
}

// TestAgentReassigningTheirOwnTicketAwayLandsOnTheList proves the committed
// reassignment is never reported as a failure when it takes the ticket out of
// the acting agent's reach (issue #541): the agent lands on /tickets (an
// HX-Redirect for htmx, a 303 otherwise) with no toast and no error banner,
// and the change is saved.
func TestAgentReassigningTheirOwnTicketAwayLandsOnTheList(t *testing.T) {
	for _, hx := range []bool{true, false} {
		t.Run(map[bool]string{true: "htmx", false: "plain"}[hx], func(t *testing.T) {
			h := newHarness(t)
			bruno := seedUserRole(t, h.store, "Bruno Agente", "bruno-away-541@tkt.test", domain.RoleAgent)
			eva := seedUserRole(t, h.store, "Eva Agente", "eva-away-541@tkt.test", domain.RoleAgent)
			sess := seedSession(t, h.store, bruno.ID)
			tkt := h.seedTicket(t, "Shared folder access", nil)
			h.assignTicket(t, tkt.ID, bruno.ID)
			form := url.Values{"user_id": {itoa(eva.ID)}, "reason": {"Eva covers HR onboarding."}}

			var rec *httptest.ResponseRecorder
			if hx {
				rec = postFormHXAs(t, h, ticketPath(tkt.ID)+"/assign", form, sess.ID)
				if rec.Code != http.StatusOK || rec.Header().Get("HX-Redirect") != "/tickets" {
					t.Fatalf("status = %d, HX-Redirect = %q, want 200 to /tickets: %.300s", rec.Code, rec.Header().Get("HX-Redirect"), rec.Body.String())
				}
			} else {
				rec = h.postFormAs(t, ticketPath(tkt.ID)+"/assign", form, sess.ID)
				wantRedirect(t, rec, http.StatusSeeOther, "/tickets")
			}
			if got := mustTicket(t, h, tkt.ID).UserID; got == nil || *got != eva.ID {
				t.Fatalf("assignee = %v, want %d", got, eva.ID)
			}
			assertLeftTicketWithoutToast(t, h, rec, sess.ID)
		})
	}
}

// TestAgentCompletingAStepThatHandsTheTicketOnLandsOnTheList proves the same
// rule for a workflow completion (issue #541): the agent completes their step,
// the next step routes the ticket to the least loaded member of a desk the
// agent is not on, so the completion is committed but the agent can no longer
// open the ticket. They land on /tickets (HX-Redirect for htmx, 303 otherwise)
// with no toast and no error banner.
func TestAgentCompletingAStepThatHandsTheTicketOnLandsOnTheList(t *testing.T) {
	for _, hx := range []bool{true, false} {
		t.Run(map[bool]string{true: "htmx", false: "plain"}[hx], func(t *testing.T) {
			h := newHarness(t)
			bruno := seedUserRole(t, h.store, "Bruno Agente", "bruno-step-541@tkt.test", domain.RoleAgent)
			eva := seedUserRole(t, h.store, "Eva Agente", "eva-step-541@tkt.test", domain.RoleAgent)
			sess := seedSession(t, h.store, bruno.ID)
			desk, err := h.desks.Create(t.Context(), *h.admin, "Network")
			if err != nil {
				t.Fatalf("create desk: %v", err)
			}
			cat, err := h.categories.Create(t.Context(), "Hand-off")
			if err != nil {
				t.Fatalf("create category: %v", err)
			}
			h.saveWorkflow(t, cat.ID, domain.WorkflowDefinition{
				personStep("Diagnose"),
				{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: desk.ID, Strategy: domain.StrategyLeastLoaded}},
				personStep("Fix"),
			}, domain.OnFinishResolve)
			// Eva is the only member of the desk the second step routes to.
			if err := h.desks.AddMember(t.Context(), *h.admin, desk.ID, eva.ID); err != nil {
				t.Fatalf("add member: %v", err)
			}
			if err := h.desks.RemoveMember(t.Context(), *h.admin, desk.ID, h.admin.ID); err != nil {
				t.Fatalf("remove member: %v", err)
			}
			tkt := h.seedTicket(t, "VPN drops", func(in *application.CreateTicketInput) { in.CategoryID = cat.ID })
			h.assignTicket(t, tkt.ID, bruno.ID)
			path := ticketPath(tkt.ID) + "/workflow/steps/1/complete"

			var rec *httptest.ResponseRecorder
			if hx {
				rec = postFormHXAs(t, h, path, url.Values{}, sess.ID)
				if rec.Code != http.StatusOK || rec.Header().Get("HX-Redirect") != "/tickets" {
					t.Fatalf("status = %d, HX-Redirect = %q, want 200 to /tickets: %.300s", rec.Code, rec.Header().Get("HX-Redirect"), rec.Body.String())
				}
			} else {
				rec = h.postFormAs(t, path, url.Values{}, sess.ID)
				wantRedirect(t, rec, http.StatusSeeOther, "/tickets")
			}
			if got := mustTicket(t, h, tkt.ID).UserID; got == nil || *got != eva.ID {
				t.Fatalf("assignee = %v, want %d", got, eva.ID)
			}
			assertLeftTicketWithoutToast(t, h, rec, sess.ID)
		})
	}
}

// assertLeftTicketWithoutToast proves a redirect away from a ticket the actor
// can no longer open reports nothing (issue #541): the confirmation toast is
// reserved for saving configuration, so the response carries no save-feedback
// header or flash record, and the list the actor lands on renders the toast
// region hidden and no error banner.
func assertLeftTicketWithoutToast(t *testing.T, h *harness, rec *httptest.ResponseRecorder, sessionID string) {
	t.Helper()
	if got := rec.Header().Get("X-Save-Feedback"); got != "" {
		t.Errorf("the redirect must carry no save-feedback header, got %q", got)
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == saveFeedbackCookie {
			t.Errorf("the redirect must carry no save-feedback flash record, got %q", c.Value)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/tickets", nil)
	req.Header.Set("Cookie", sessionCookie+"="+sessionID)
	list := httptest.NewRecorder()
	h.mw.Wrap(h.mux).ServeHTTP(list, req)
	body := list.Body.String()
	if list.Code != http.StatusOK {
		t.Fatalf("list = %d: %.500s", list.Code, body)
	}
	if !strings.Contains(body, `aria-atomic="true" hidden data-feedback-message=""`) {
		t.Errorf("the list must render the toast hidden and empty: %.2000s", body)
	}
	if strings.Contains(body, `class="error-banner"`) {
		t.Errorf("the list must show no error banner: %.2000s", body)
	}
}

// TestAdminReassigningKeepsTheDetail pins the unchanged path:
// an admin who reassigns still reads the swapped detail with the Saved toast.
func TestAdminReassigningKeepsTheDetail(t *testing.T) {
	h := newHarness(t)
	bruno := seedUserRole(t, h.store, "Bruno Agente", "bruno-keep-541@tkt.test", domain.RoleAgent)
	eva := seedUserRole(t, h.store, "Eva Agente", "eva-keep-541@tkt.test", domain.RoleAgent)
	tkt := h.seedTicket(t, "Shared folder access", nil)
	h.assignTicket(t, tkt.ID, bruno.ID)
	rec := h.postForm(t, ticketPath(tkt.ID)+"/assign", url.Values{"user_id": {itoa(eva.ID)}, "reason": {"cover"}}, true)
	if rec.Code != http.StatusOK || rec.Header().Get("HX-Redirect") != "" || !strings.Contains(rec.Header().Get("X-Save-Feedback"), `"message":"Saved"`) {
		t.Fatalf("admin reassign = %d HX-Redirect=%q feedback=%q", rec.Code, rec.Header().Get("HX-Redirect"), rec.Header().Get("X-Save-Feedback"))
	}
	if !strings.Contains(rec.Body.String(), `id="ticket-detail"`) {
		t.Errorf("the admin keeps the swapped detail, got: %.300s", rec.Body.String())
	}
}

// TestCancelledWorkflowStepsAreNotClaimedDone pins issue #541 as issue #542
// reads it: cancelling a workflow ticket closes its run, and the Steps panel
// says the workflow ended because the ticket was cancelled, ticking only the
// steps that actually ran; reopening the cancelled ticket detaches the
// workflow, and the panel then says it is handled manually, still ticking only
// the step that ran.
func TestCancelledWorkflowStepsAreNotClaimedDone(t *testing.T) {
	h := newHarness(t)
	cat, err := h.categories.Create(t.Context(), "Cancelled workflow")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.saveWorkflow(t, cat.ID, domain.WorkflowDefinition{personStep("Diagnose"), personStep("Handle the ticket")}, domain.OnFinishResolve)
	tkt := h.seedTicket(t, "ERP down", func(in *application.CreateTicketInput) { in.CategoryID = cat.ID })
	h.assignTicket(t, tkt.ID, h.admin.ID)
	path := ticketPath(tkt.ID)
	if rec := h.postForm(t, path+"/workflow/steps/1/complete", url.Values{}, true); rec.Code != http.StatusOK {
		t.Fatalf("first step = %d", rec.Code)
	}
	rec := h.postForm(t, path+"/transition", url.Values{"to": {"cancelled"}, "reason": {"Duplicate."}}, false)
	wantRedirect(t, rec, http.StatusSeeOther, path)

	unrun := `<li class="workflow-checklist-step is-done">
      <span class="workflow-checklist-glyph" aria-hidden="true">✓</span>
      <div class="workflow-checklist-main">
        <span class="workflow-checklist-name">Handle the ticket</span>`
	for _, phase := range []struct {
		name, ended string
		move        url.Values
	}{
		{"cancelled", "Workflow ended · ticket cancelled", nil},
		{"reopened", "Workflow ended · handled manually", url.Values{"to": {"in_progress"}, "reason": {"Not a duplicate."}}},
	} {
		if phase.move != nil {
			rec = h.postForm(t, path+"/transition", phase.move, false)
			wantRedirect(t, rec, http.StatusSeeOther, path)
		}
		body := h.get(t, path, false).Body.String()
		if !strings.Contains(body, `<span class="workflow-checklist-count">`+phase.ended+`</span>`) {
			t.Errorf("%s: the Steps panel must read %q, got: %s", phase.name, phase.ended, body)
		}
		if strings.Contains(body, "of 2 done") || strings.Contains(body, `aria-valuenow=`) {
			t.Errorf("%s: an ended workflow shows no progress, got: %s", phase.name, body)
		}
		if strings.Count(body, `<span class="workflow-checklist-glyph" aria-hidden="true">✓</span>`) != 1 || strings.Contains(body, unrun) {
			t.Errorf("%s: only the step that ran is ticked, got: %s", phase.name, body)
		}
	}
	if mustTicket(t, h, tkt.ID).WorkflowVersionID != nil {
		t.Error("the reopened ticket must be detached from its workflow")
	}
}

// TestReasonRefusalsReadAsSpanishSentences proves the dialog refusals of
// reassign, cancel and reopen follow the viewer's language as sentences
// (issue #541).
func TestReasonRefusalsReadAsSpanishSentences(t *testing.T) {
	h := newHarness(t)
	if err := h.store.SettingsStore().SetInterfaceLanguage(t.Context(), application.InterfaceLanguageSpanish); err != nil {
		t.Fatalf("set interface language: %v", err)
	}
	carla := seedUserRole(t, h.store, "Carla", "carla-es-541@tkt.test", domain.RoleAgent)
	eva := seedUserRole(t, h.store, "Eva", "eva-es-541@tkt.test", domain.RoleAgent)
	tkt := h.seedTicket(t, "Impresora", nil)
	h.assignTicket(t, tkt.ID, carla.ID)
	path := ticketPath(tkt.ID)
	cases := []struct {
		name string
		post func() *httptest.ResponseRecorder
		want string
	}{
		{"reassign", func() *httptest.ResponseRecorder {
			return h.postForm(t, path+"/assign", url.Values{"user_id": {itoa(eva.ID)}}, true)
		}, "Se necesita un motivo para reasignar el ticket."},
		{"cancel", func() *httptest.ResponseRecorder {
			return h.postForm(t, path+"/transition", url.Values{"to": {"cancelled"}}, true)
		}, "Se necesita un motivo para cancelar el ticket."},
	}
	for _, tc := range cases {
		if rec := tc.post(); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `role="alert">`+tc.want+`</p>`) {
			t.Errorf("%s refusal = %d, want 422 with %q: %.300s", tc.name, rec.Code, tc.want, rec.Body.String())
		}
	}
	h.seedTransition(t, tkt.ID, domain.StateCancelled, "Duplicado")
	rec := h.postForm(t, path+"/transition", url.Values{"to": {"in_progress"}}, true)
	if want := "Se necesita un motivo para reabrir el ticket."; rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), want) {
		t.Errorf("reopen refusal = %d, want 422 with %q", rec.Code, want)
	}
}

// TestTimelineActionCardsRender pins the Activity rule of issue #541 at the
// template: an entry that carries text a person typed renders as a
// comment-shaped card — the actor's name in bold, the "You" pill when the actor
// is the reader, the action phrase, the time, and the typed text as the body —
// tinted with its activity colour through a whitelisted class. The text is
// escaped once and shown in full. The same action without text stays the
// one-line entry, and the bare quote block is gone.
func TestTimelineActionCardsRender(t *testing.T) {
	viewer := domain.User{ID: 41, Name: "Bruno Agente"}
	otherID := int64(42)
	hostile := "Line one <b>bold</b> & \"quoted\"\nLine two"
	escaped := "Line one &lt;b&gt;bold&lt;/b&gt; &amp; &#34;quoted&#34;\nLine two"
	event := func(actorID int64, msg application.Msg, tone, text string) application.TimelineItem {
		id := actorID
		return application.TimelineItem{
			Event:        &domain.AuditEvent{Actor: "Carla Admin", ActorUserID: &id, Action: domain.ActionTransition, CreatedAt: assignmentRenderT0},
			ActorLabel:   "Carla Admin",
			NarrativeMsg: msg,
			ActionTone:   tone,
			ActionText:   text,
		}
	}
	render := func(t *testing.T, items ...application.TimelineItem) string {
		t.Helper()
		renderer := newTestRenderer(t, nil)
		req := httptest.NewRequest("GET", "/tickets/1", nil)
		req.Header.Set("HX-Request", "true")
		rec := httptest.NewRecorder()
		data := detailData{pageData: pageData{CurrentUser: viewer}, View: &application.TicketView{Timeline: items}, Now: assignmentRenderT0}
		renderer.Render(rec, req, "", "timeline", data, 200)
		if rec.Code != 200 {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	head := func(tone, action string) string {
		return `<article class="timeline-entry timeline-comment timeline-act act-` + tone + `">
    <div class="timeline-entry-head">
      <div class="narrative"><strong class="timeline-actor">Carla Admin</strong> <span class="timeline-action">` + action + `</span></div>`
	}
	for _, tc := range []struct {
		name, tone, action string
		msg                application.Msg
	}{
		{"cancel", application.ActionToneRed, "cancelled the ticket", application.MsgRef("tickets.timeline.narrative.cancelled")},
		{"rejection", application.ActionToneRed, "rejected the resolution", application.MsgRef("tickets.timeline.narrative.rejected_resolution")},
		{"hold", application.ActionToneAmber, "put the ticket on hold", application.MsgRef("tickets.timeline.narrative.on_hold_no_reason")},
		{"reopen", application.ActionToneAccent, "reopened the ticket", application.MsgRef("tickets.timeline.narrative.reopened")},
		{"reassignment", application.ActionToneAccent, `reassigned the ticket to <strong class="timeline-value">Eva Agente</strong>`,
			application.MsgRef("tickets.timeline.narrative.reassigned_to", application.Text("Eva Agente"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			card := event(otherID, tc.msg, tc.tone, hostile)
			card.EmphasizeArgs = tc.name == "reassignment"
			body := render(t, card)
			for _, want := range []string{
				head(tc.tone, tc.action),
				`<div class="when"><time datetime="2026-08-20T10:00:00Z"`,
				`<div class="timeline-body">` + escaped + `</div>
  </article>`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("card must contain %q, got: %s", want, body)
				}
			}
			if strings.Contains(body, "<b>bold") || strings.Contains(body, "timeline-quote") || strings.Contains(body, "timeline-you") {
				t.Errorf("card must escape its text once, carry no quote block and no You pill for someone else, got: %s", body)
			}

			// The reader's own card keeps their name and adds the You pill.
			own := render(t, event(viewer.ID, tc.msg, tc.tone, "Mine."))
			if want := `<strong class="timeline-actor">Carla Admin</strong> <span class="timeline-you">You</span> <span class="timeline-action">`; !strings.Contains(own, want) {
				t.Errorf("own card must contain %q, got: %s", want, own)
			}

			// Without text the same action stays the one-line entry.
			plain := render(t, event(otherID, tc.msg, "", ""))
			if strings.Contains(plain, "timeline-act act-") || strings.Contains(plain, "timeline-body") || !strings.Contains(plain, `<article class="timeline-entry timeline-event`) {
				t.Errorf("an action without text must stay a one-line entry, got: %s", plain)
			}
		})
	}

	t.Run("the closing note is a green comment card", func(t *testing.T) {
		author := otherID
		note := application.TimelineItem{IsComment: true, ActionTone: application.ActionToneGreen, Comment: &domain.Comment{
			Author: "Carla Admin", AuthorUserID: &author, Body: "Restarted the ERP service.", Visibility: domain.CommentPublic, ClosingNote: true, CreatedAt: assignmentRenderT0,
		}}
		body := render(t, note)
		want := `<article class="timeline-entry timeline-comment timeline-act act-green">
    <div class="timeline-entry-head">
      <div class="narrative"><strong class="timeline-actor">Carla Admin</strong> <span class="timeline-action">resolved the ticket</span></div>`
		if !strings.Contains(body, want) || !strings.Contains(body, `<div class="timeline-body">Restarted the ERP service.</div>`) {
			t.Errorf("closing note must render %q with its body, got: %s", want, body)
		}
		plain := render(t, application.TimelineItem{IsComment: true, Comment: &domain.Comment{
			Author: "Carla Admin", AuthorUserID: &author, Body: "Plain reply.", Visibility: domain.CommentPublic, CreatedAt: assignmentRenderT0,
		}})
		if !strings.Contains(plain, `<article class="timeline-entry timeline-comment">`) || strings.Contains(plain, "timeline-act act-") {
			t.Errorf("a public comment keeps its neutral card, got: %s", plain)
		}
	})
}

// TestTimelineActionCardsForTheRequester proves the requester's view of a ticket
// draws the same action cards for the entries it already showed them (issue
// #541): the hold reason, their own rejection with their "You" pill, the cancel
// reason and the reopen reason, through the real services. It changes no
// visibility: the staff view and the requester's view list the same cards, and
// an internal note stays out of the requester's.
func TestTimelineActionCardsForTheRequester(t *testing.T) {
	h := newHarness(t)
	requester := seedUserRole(t, h.store, "Dani Usuario", "dani-cards-541@tkt.test", domain.RoleUser)
	reqSess := seedSession(t, h.store, requester.ID)
	tkt := createTicketFor(t, h, requester, "Monitor flickers")
	h.assignTicket(t, tkt.ID, h.admin.ID)
	h.seedTransition(t, tkt.ID, domain.StateInProgress, "")
	holdViaService(t, h, tkt.ID, "Which monitor is it?")
	if _, err := h.tickets.ResumeFromHold(t.Context(), *h.admin, tkt.ID); err != nil {
		t.Fatalf("resume: %v", err)
	}
	h.seedTransition(t, tkt.ID, domain.StateResolved, "")
	if rec := h.postFormAs(t, ticketPath(tkt.ID)+"/confirmation", url.Values{"decision": {"reject"}, "reason": {"It still flickers."}}, reqSess.ID); rec.Code != http.StatusSeeOther {
		t.Fatalf("reject = %d", rec.Code)
	}
	if _, err := h.comments.Add(t.Context(), *h.admin, tkt.ID, "Staff-only cable check.", string(domain.CommentInternal)); err != nil {
		t.Fatalf("internal note: %v", err)
	}
	h.seedTransition(t, tkt.ID, domain.StateCancelled, "Duplicate of TKT-3.")
	h.seedTransition(t, tkt.ID, domain.StateInProgress, "Not a duplicate after all.")

	cards := []string{
		`<article class="timeline-entry timeline-comment timeline-act act-amber">`,
		`<span class="timeline-action">put the ticket on hold</span></div>`,
		`<div class="timeline-body">Which monitor is it?</div>`,
		`<article class="timeline-entry timeline-comment timeline-act act-red">`,
		`<span class="timeline-action">rejected the resolution</span></div>`,
		`<div class="timeline-body">It still flickers.</div>`,
		`<span class="timeline-action">cancelled the ticket</span></div>`,
		`<div class="timeline-body">Duplicate of TKT-3.</div>`,
		`<article class="timeline-entry timeline-comment timeline-act act-accent">`,
		`<span class="timeline-action">reopened the ticket</span></div>`,
		`<div class="timeline-body">Not a duplicate after all.</div>`,
	}
	staff := h.get(t, ticketPath(tkt.ID), false).Body.String()
	mine := getDetailAs(t, h, ticketPath(tkt.ID), reqSess.ID, false).Body.String()
	for name, body := range map[string]string{"staff": staff, "requester": mine} {
		for _, want := range cards {
			if !strings.Contains(body, want) {
				t.Errorf("%s activity must contain %q, got: %s", name, want, body)
			}
		}
		if strings.Contains(body, "put the ticket on hold: ") || strings.Contains(body, "timeline-quote") {
			t.Errorf("%s activity must not keep the old inline reason or the quote block, got: %s", name, body)
		}
		if got := strings.Count(body, "timeline-act act-"); got != 4 {
			t.Errorf("%s activity draws %d action cards, want 4", name, got)
		}
	}
	if want := `<strong class="timeline-actor">Dani Usuario</strong> <span class="timeline-you">You</span> <span class="timeline-action">rejected the resolution</span>`; !strings.Contains(mine, want) {
		t.Errorf("the requester's own rejection must carry their name and the You pill, got: %s", mine)
	}
	if strings.Contains(mine, "Staff-only cable check.") || !strings.Contains(staff, "Staff-only cable check.") {
		t.Error("the internal note must stay staff-only")
	}
}
