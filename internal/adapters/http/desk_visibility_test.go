package httpadapter

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// Desk visibility (issue #543) through the HTTP handlers: the same actor ×
// action table the application layer proves, answered as status codes by the
// real routes over the real store. The ticket's desk is set the way production
// sets it — a claim of the Front desk by its holder — so the desk arm of the
// read scope is the store's, not a fake's.

// deskHTTP is the arranged instance: one claimed ticket of the Front desk, the
// people around it with live sessions, and the files the table reads.
type deskHTTP struct {
	h            *harness
	ticket       int64
	attachment   int64
	people       map[string]*domain.User
	sessions     map[string]string
	deskID       int64
	networkingID int64
}

// newDeskHTTP arranges the Front desk (holder Bruno, teammate Eva, Rosa who
// leaves it, Dani who is deactivated), the Networking desk (Hugo), an agent of
// no desk who follows the ticket (Fede), the requester, the administrator and
// root, and a ticket of the requester that Bruno claimed. Its workflow then
// waits on Bruno's "Handle the ticket" step at position 2.
func newDeskHTTP(t *testing.T) *deskHTTP {
	t.Helper()
	h := newHarness(t)
	return arrangeDesk(t, h, seedUserRole(t, h.store, "Root Owner", "root-543@example.com", domain.RoleRoot))
}

// arrangeDesk arranges newDeskHTTP's instance on a given harness and its one
// root account, so the MCP fixture, which builds its own, reads the same desk.
func arrangeDesk(t *testing.T, h *harness, root *domain.User) *deskHTTP {
	t.Helper()
	ctx := t.Context()
	d := &deskHTTP{h: h, people: map[string]*domain.User{}, sessions: map[string]string{}}
	d.people["requester"] = seedUserRole(t, h.store, "Rita Requester", "rita-543@example.com", domain.RoleUser)
	for kind, name := range map[string]string{"assignee": "Bruno Holder", "teammate": "Eva Teammate", "removed from desk": "Rosa Removed",
		"deactivated": "Dani Deactivated", "other desk": "Hugo Networks", "follower": "Fede Follower"} {
		d.people[kind] = seedUserRole(t, h.store, name, strings.ToLower(strings.Fields(name)[0])+"-543@example.com", domain.RoleAgent)
	}
	d.people["admin"] = h.admin
	d.people["root"] = root
	for kind, u := range d.people {
		d.sessions[kind] = seedSession(t, h.store, u.ID).ID
	}

	desk, err := h.desks.Create(ctx, *h.admin, "Front desk")
	if err != nil {
		t.Fatalf("create desk: %v", err)
	}
	networking, err := h.desks.Create(ctx, *h.admin, "Networking")
	if err != nil {
		t.Fatalf("create desk: %v", err)
	}
	d.deskID, d.networkingID = desk.ID, networking.ID
	for _, kind := range []string{"assignee", "teammate", "removed from desk", "deactivated"} {
		if err := h.desks.AddMember(ctx, *h.admin, desk.ID, d.people[kind].ID); err != nil {
			t.Fatalf("add %s to the desk: %v", kind, err)
		}
	}
	if err := h.desks.AddMember(ctx, *h.admin, networking.ID, d.people["other desk"].ID); err != nil {
		t.Fatalf("add Hugo to Networking: %v", err)
	}
	cat, err := h.categories.Create(ctx, "Servers")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.publishWorkflow(t, cat.ID, domain.WorkflowDefinition{
		{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: desk.ID, Strategy: domain.StrategyClaim}},
		{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorAssignee, Instructions: "Handle the ticket"}},
	})
	tk, err := h.tickets.Create(ctx, *d.people["requester"], application.CreateTicketInput{
		Title: "Production server down", Description: "Nobody can invoice", CategoryID: cat.ID, Priority: domain.PriorityCritical,
	})
	if err != nil {
		t.Fatalf("create ticket: %v", err)
	}
	d.ticket = tk.ID
	if rec := d.post(t, "assignee", d.path("/workflow/steps/1/complete"), nil); rec.Code != http.StatusOK {
		t.Fatalf("Bruno claims = %d: %s", rec.Code, rec.Body.String())
	}
	// A public file on the timeline and an internal note only staff read.
	if rec := h.postMultipart(t, d.path("/comments"), url.Values{"body": {"Logs attached"}}, []multipartFile{{name: "logs.txt", data: []byte("db01 /var at 100%")}}, d.sessions["admin"]); rec.Code != http.StatusSeeOther {
		t.Fatalf("attach the fixture file = %d: %s", rec.Code, rec.Body.String())
	}
	d.attachment = scanOneInt(t, h.rawDB(t), `SELECT id FROM attachments WHERE ticket_id = ?`, d.ticket)
	if rec := d.post(t, "assignee", d.path("/comments"), url.Values{"body": {"Disk on db01 is full"}, "visibility": {"internal"}}); rec.Code != http.StatusOK {
		t.Fatalf("internal note = %d", rec.Code)
	}
	if err := h.store.TicketFollowerStore().Follow(ctx, d.ticket, d.people["follower"].ID, h.clock.Now()); err != nil {
		t.Fatalf("seed the follower: %v", err)
	}
	if err := h.desks.RemoveMember(ctx, *h.admin, desk.ID, d.people["removed from desk"].ID); err != nil {
		t.Fatalf("remove Rosa: %v", err)
	}
	dani := *d.people["deactivated"]
	dani.Active = false
	if err := h.store.UserStore().Update(ctx, &dani); err != nil {
		t.Fatalf("deactivate Dani: %v", err)
	}
	return d
}

func (d *deskHTTP) path(suffix string) string {
	return "/tickets/" + strconv.FormatInt(d.ticket, 10) + suffix
}

// post runs an HTMX form POST as one actor, the way the detail's controls post.
func (d *deskHTTP) post(t *testing.T, kind, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Cookie", sessionCookie+"="+d.sessions[kind])
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	d.h.mw.Wrap(d.h.mux).ServeHTTP(rec, req)
	return rec
}

// get runs a plain GET as one actor.
func (d *deskHTTP) get(t *testing.T, kind, path string) *httptest.ResponseRecorder {
	t.Helper()
	return doRequest(d.h.mux, d.h.mw, http.MethodGet, path, map[string]string{"Cookie": sessionCookie + "=" + d.sessions[kind]})
}

// answer names an HTTP outcome of the table.
type answer string

const (
	ok          answer = "ok"
	stays       answer = "ok, stays on the ticket"
	missing     answer = "404"
	refused     answer = "403"
	unprocessed answer = "422"
	loggedOut   answer = "logged out"
	listed      answer = "listed"
	unlisted    answer = "not listed"
)

// answerOf classifies a response. A logged-out session is answered with a
// redirect to /login (HX-Redirect for htmx); a ticket mutation that keeps the
// actor on the ticket answers the re-rendered detail with no HX-Redirect.
func answerOf(rec *httptest.ResponseRecorder) answer {
	if loc := rec.Header().Get("HX-Redirect"); strings.HasPrefix(loc, "/login") {
		return loggedOut
	}
	if loc := rec.Header().Get("Location"); rec.Code == http.StatusSeeOther && strings.HasPrefix(loc, "/login") {
		return loggedOut
	}
	switch rec.Code {
	case http.StatusOK, http.StatusSeeOther:
		if rec.Header().Get("HX-Redirect") != "" {
			return answer("left for " + rec.Header().Get("HX-Redirect"))
		}
		return ok
	case http.StatusNotFound:
		return missing
	case http.StatusForbidden:
		return refused
	case http.StatusUnprocessableEntity:
		return unprocessed
	default:
		return answer(strconv.Itoa(rec.Code))
	}
}

var deskHTTPActions = []struct {
	name string
	run  func(t *testing.T, d *deskHTTP, kind string) answer
}{
	{"view", func(t *testing.T, d *deskHTTP, kind string) answer {
		rec := d.get(t, kind, d.path(""))
		got := answerOf(rec)
		if got == ok && kind != "requester" && !strings.Contains(rec.Body.String(), "Disk on db01 is full") {
			t.Errorf("%s views the ticket without its internal note", kind)
		}
		if got == ok && kind == "requester" && strings.Contains(rec.Body.String(), "Disk on db01 is full") {
			t.Error("the requester reads an internal note")
		}
		return got
	}},
	{"list", func(t *testing.T, d *deskHTTP, kind string) answer {
		rec := d.get(t, kind, "/tickets")
		if got := answerOf(rec); got != ok {
			return got
		}
		if strings.Contains(rec.Body.String(), `href="`+d.path("")+`"`) {
			return listed
		}
		return unlisted
	}},
	{"comment public", func(t *testing.T, d *deskHTTP, kind string) answer {
		return answerOf(d.post(t, kind, d.path("/comments"), url.Values{"body": {"Checked the logs"}}))
	}},
	{"comment internal", func(t *testing.T, d *deskHTTP, kind string) answer {
		return answerOf(d.post(t, kind, d.path("/comments"), url.Values{"body": {"Staff only"}, "visibility": {"internal"}}))
	}},
	{"attach", func(t *testing.T, d *deskHTTP, kind string) answer {
		return answerOf(d.h.postMultipart(t, d.path("/comments"), url.Values{"body": {"Screenshot"}}, []multipartFile{{name: "notes.txt", data: []byte("notes")}}, d.sessions[kind]))
	}},
	{"download attachment", func(t *testing.T, d *deskHTTP, kind string) answer {
		return answerOf(d.get(t, kind, "/attachments/"+strconv.FormatInt(d.attachment, 10)))
	}},
	{"follow", func(t *testing.T, d *deskHTTP, kind string) answer {
		return answerOf(d.post(t, kind, d.path("/follow"), nil))
	}},
	{"mention-eligible", func(t *testing.T, d *deskHTTP, kind string) answer {
		reader := "admin"
		if kind == "admin" {
			reader = "root"
		}
		rec := d.get(t, reader, d.path(""))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s reads the composer = %d", reader, rec.Code)
		}
		if strings.Contains(rec.Body.String(), `data-mention-name="`+d.people[kind].Name+`"`) {
			return listed
		}
		return unlisted
	}},
	{"reassign to self", func(t *testing.T, d *deskHTTP, kind string) answer {
		to := d.people[kind].ID
		if kind == "assignee" {
			// The holder's "to self" is handing the ticket to a teammate.
			to = d.people["teammate"].ID
		}
		rec := d.post(t, kind, d.path("/assign"), url.Values{"user_id": {strconv.FormatInt(to, 10)}, "reason": {"Covering the absence"}})
		if got := answerOf(rec); got != ok {
			return got
		}
		return stays
	}},
	{"reassign to other", func(t *testing.T, d *deskHTTP, kind string) answer {
		to := d.people["other desk"].ID
		rec := d.post(t, kind, d.path("/assign"), url.Values{"user_id": {strconv.FormatInt(to, 10)}, "reason": {"Handing over"}})
		if got := answerOf(rec); got != ok {
			return got
		}
		return stays
	}},
	{"resolve", func(t *testing.T, d *deskHTTP, kind string) answer {
		return answerOf(d.post(t, kind, d.path("/transition"), url.Values{"to": {"resolved"}}))
	}},
	{"hold", func(t *testing.T, d *deskHTTP, kind string) answer {
		return answerOf(d.post(t, kind, d.path("/hold"), url.Values{"reason": {"Waiting for the vendor"}}))
	}},
	{"resume", func(t *testing.T, d *deskHTTP, kind string) answer {
		if _, err := d.h.tickets.PutOnHold(context.Background(), *d.h.admin, d.ticket, "Waiting"); err != nil {
			t.Fatalf("arrange the hold: %v", err)
		}
		return answerOf(d.post(t, kind, d.path("/resume"), nil))
	}},
	{"cancel", func(t *testing.T, d *deskHTTP, kind string) answer {
		return answerOf(d.post(t, kind, d.path("/transition"), url.Values{"to": {"cancelled"}, "reason": {"Duplicate"}}))
	}},
	{"reopen", func(t *testing.T, d *deskHTTP, kind string) answer {
		if _, err := d.h.tickets.Transition(context.Background(), *d.h.admin, d.ticket, domain.StateCancelled, "Duplicate"); err != nil {
			t.Fatalf("arrange the cancellation: %v", err)
		}
		return answerOf(d.post(t, kind, d.path("/transition"), url.Values{"to": {"in_progress"}, "reason": {"Still failing"}}))
	}},
	{"complete step", func(t *testing.T, d *deskHTTP, kind string) answer {
		return answerOf(d.post(t, kind, d.path("/workflow/steps/2/complete"), nil))
	}},
	{"change priority", func(t *testing.T, d *deskHTTP, kind string) answer {
		return answerOf(d.post(t, kind, d.path("/edit"), url.Values{"priority": {"low"}}))
	}},
	{"change title", func(t *testing.T, d *deskHTTP, kind string) answer {
		return answerOf(d.post(t, kind, d.path("/edit"), url.Values{"title": {"Server down"}}))
	}},
}

// deskHTTPMatrix is the HTTP answer of every actor × action, in
// deskVisibilityActorsHTTP and deskHTTPActions order.
//
//	view list pub int attach download follow mention self other resolve hold resume cancel reopen step priority title
var deskHTTPMatrix = map[string][]answer{
	"requester":         {ok, listed, ok, refused, ok, ok, refused, unlisted, unprocessed, unprocessed, refused, refused, refused, refused, refused, refused, refused, refused},
	"assignee":          {ok, listed, ok, ok, ok, ok, ok, listed, stays, stays, ok, ok, ok, ok, ok, ok, ok, ok},
	"teammate":          {ok, listed, ok, ok, ok, ok, ok, listed, stays, refused, refused, refused, refused, refused, refused, refused, refused, refused},
	"other desk":        {missing, unlisted, missing, missing, missing, missing, missing, unlisted, missing, missing, missing, missing, missing, missing, missing, missing, missing, missing},
	"removed from desk": {missing, unlisted, missing, missing, missing, missing, missing, unlisted, missing, missing, missing, missing, missing, missing, missing, missing, missing, missing},
	"deactivated":       {loggedOut, loggedOut, loggedOut, loggedOut, loggedOut, loggedOut, loggedOut, unlisted, loggedOut, loggedOut, loggedOut, loggedOut, loggedOut, loggedOut, loggedOut, loggedOut, loggedOut, loggedOut},
	"follower":          {missing, unlisted, missing, missing, missing, missing, missing, unlisted, missing, missing, missing, missing, missing, missing, missing, missing, missing, missing},
	"admin":             {ok, listed, ok, ok, ok, ok, ok, listed, stays, stays, ok, ok, ok, ok, ok, refused, ok, ok},
	"root":              {ok, listed, ok, ok, ok, ok, ok, listed, stays, stays, ok, ok, ok, ok, ok, refused, ok, ok},
}

var deskVisibilityActorsHTTP = []string{"requester", "assignee", "teammate", "other desk", "removed from desk", "deactivated", "follower", "admin", "root"}

func TestDeskVisibilityHTTPTable(t *testing.T) {
	for _, kind := range deskVisibilityActorsHTTP {
		row := deskHTTPMatrix[kind]
		if len(row) != len(deskHTTPActions) {
			t.Fatalf("matrix row %q has %d cells, want %d", kind, len(row), len(deskHTTPActions))
		}
		for i, action := range deskHTTPActions {
			t.Run(kind+"/"+action.name, func(t *testing.T) {
				d := newDeskHTTP(t)
				if got := action.run(t, d, kind); got != row[i] {
					t.Fatalf("%s %s = %s, want %s", kind, action.name, got, row[i])
				}
			})
		}
	}
}

// TestTeammateTierRendersReassignToMeAndFollow: a teammate's ticket header
// offers "Reassign to me" then Follow, and no ownership notice: the dialog
// "Reassign to me" opens already says the reader in To; the title, the priority,
// the assignee picker, the state actions, the hold and the step's Complete are
// not offered. The composer keeps its internal option, and the mention hint says
// "view". The holder's own page has none of the teammate tier.
func TestTeammateTierRendersReassignToMeAndFollow(t *testing.T) {
	d := newDeskHTTP(t)
	rec := d.get(t, "teammate", d.path(""))
	if rec.Code != http.StatusOK {
		t.Fatalf("teammate GET = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<input type="hidden" name="user_id" value="` + strconv.FormatInt(d.people["teammate"].ID, 10) + `"><button class="btn" type="submit" data-dialog-open="ticket-reassign-dialog" aria-haspopup="dialog" aria-controls="ticket-reassign-dialog">Reassign to me</button></form>
      <form class="detail-action detail-follow"`,
		`<p id="ticket-reassign-dialog-copy">Everyone who can view the ticket will see the reason in Activity.</p>`,
		`<span class="reassign-name" title="Bruno Holder">Bruno Holder</span>`,
		`<span class="reassign-name" data-reassign-name title="Eva Teammate">Eva Teammate</span>`,
		`aria-pressed="false">Follow</button>`,
		`<span id="assign-user-value" class="prop-value">Bruno Holder</span>`,
		`<span id="ticket-priority-value" class="prop-value">Critical</span>`,
		`<h1 class="command-title">Production server down</h1>`,
		`name="internal"`,
		`Type @ to mention someone who can view this ticket.`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("teammate tier must contain %q", want)
		}
	}
	header := between(t, body, `<div class="command-actions detail-actions">`, `<div class="cards">`)
	if !strings.Contains(header, "Reassign to me") {
		t.Error("teammate header must offer Reassign to me")
	}
	for _, absent := range []string{`/transition`, `data-hold-open`, `/resume`, `Put on hold`, `Resolve`, `Cancel ticket`} {
		if strings.Contains(header, absent) {
			t.Errorf("teammate header must not offer %q", absent)
		}
	}
	if strings.Contains(body, "You can comment and follow") || strings.Contains(body, "teammate-note") {
		t.Error("teammate page must not render the ownership notice")
	}
	for _, absent := range []string{`action="` + d.path("/edit") + `"`, `data-reassign-from=`, `/workflow/steps/2/complete`, `id="ticket-hold-dialog"`, `id="ticket-cancel-dialog"`} {
		if strings.Contains(body, absent) {
			t.Errorf("teammate page must not offer %q", absent)
		}
	}

	holder := d.get(t, "assignee", d.path("")).Body.String()
	if strings.Contains(holder, "Reassign to me") {
		t.Error("the holder's page must not render the teammate tier")
	}
	for _, want := range []string{`/workflow/steps/2/complete`, `data-hold-open`, `action="` + d.path("/edit") + `"`, `data-reassign-from=`} {
		if !strings.Contains(holder, want) {
			t.Errorf("the holder keeps %q", want)
		}
	}
}

// TestReassignToMeWithoutScriptAsksForTheReason is the no-script path of
// "Reassign to me": the button posts the reader with no reason, and the answer
// is the Reassign dialog, open, with the reader in To and the refusal inside.
// With the reason the reader holds the ticket and stays on it with every tool.
func TestReassignToMeWithoutScriptAsksForTheReason(t *testing.T) {
	d := newDeskHTTP(t)
	eva := strconv.FormatInt(d.people["teammate"].ID, 10)
	req := httptest.NewRequest(http.MethodPost, d.path("/assign"), strings.NewReader(url.Values{"user_id": {eva}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Cookie", sessionCookie+"="+d.sessions["teammate"])
	rec := httptest.NewRecorder()
	d.h.mw.Wrap(d.h.mux).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("Reassign to me without a reason = %d, want 422", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{`id="ticket-reassign-dialog"`, ` open data-open-on-load`, `A reason is required to reassign the ticket.`,
		`<input type="hidden" name="user_id" value="` + eva + `" data-reassign-user>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the refusal must render %q", want)
		}
	}
	rec = d.post(t, "teammate", d.path("/assign"), url.Values{"user_id": {eva}, "reason": {"Bruno is on leave today"}})
	if rec.Code != http.StatusOK || rec.Header().Get("HX-Redirect") != "" {
		t.Fatalf("Reassign to me = %d %q, want the detail in place", rec.Code, rec.Header().Get("HX-Redirect"))
	}
	if strings.Contains(rec.Body.String(), "Reassign to me") || !strings.Contains(rec.Body.String(), "data-hold-open") {
		t.Error("the new holder must get the full header")
	}
}

// TestReassigningToATeammateKeepsTheActorOnTheTicket: whoever hands a ticket to
// a desk teammate keeps viewing it, so they stay on it (no redirect, no toast
// for the stay itself) and read the teammate tier naming the new holder. The
// #541 redirect still applies when the actor really loses the ticket: a step
// that routes it to a desk the actor is not in.
func TestReassigningToATeammateKeepsTheActorOnTheTicket(t *testing.T) {
	d := newDeskHTTP(t)
	rec := d.post(t, "assignee", d.path("/assign"), url.Values{"user_id": {strconv.FormatInt(d.people["teammate"].ID, 10)}, "reason": {"Going on leave"}})
	if rec.Code != http.StatusOK || rec.Header().Get("HX-Redirect") != "" {
		t.Fatalf("hand over = %d %q, want the detail in place", rec.Code, rec.Header().Get("HX-Redirect"))
	}
	if body := rec.Body.String(); !strings.Contains(body, `<span id="assign-user-value" class="prop-value">Eva Teammate</span>`) || !strings.Contains(body, "Reassign to me") {
		t.Error("the former holder must read the teammate tier naming the new holder")
	}

	// A desk the actor is not in: Front desk's claim hands the ticket on to
	// Networking, whose automatic route gives it to one of its members.
	h := d.h
	other, err := h.categories.Create(t.Context(), "Routed away")
	if err != nil {
		t.Fatal(err)
	}
	h.publishWorkflow(t, other.ID, domain.WorkflowDefinition{
		{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: d.deskID, Strategy: domain.StrategyClaim}},
		{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: d.networkingID, Strategy: domain.StrategyLeastLoaded}},
	})
	tk, err := h.tickets.Create(t.Context(), *d.people["requester"], application.CreateTicketInput{Title: "Switch down", CategoryID: other.ID, Priority: domain.PriorityHigh})
	if err != nil {
		t.Fatal(err)
	}
	rec = d.post(t, "assignee", "/tickets/"+strconv.FormatInt(tk.ID, 10)+"/workflow/steps/1/complete", nil)
	if rec.Header().Get("HX-Redirect") != "/tickets" {
		t.Fatalf("a step routing the ticket to Networking = %d %q, want the redirect to the list", rec.Code, rec.Header().Get("HX-Redirect"))
	}
	if got := d.get(t, "teammate", "/tickets/"+strconv.FormatInt(tk.ID, 10)).Code; got != http.StatusNotFound {
		t.Fatalf("a Front desk member reads the ticket Networking now waits on: %d", got)
	}
}

// TestCommentOnAnUnclaimedTicketOfTheDesk: a member of the desk a claim waits
// on comments without claiming (issue #543: it used to answer "ticket not
// found"), and Claim ticket stays offered. The header offers no state change,
// because only the holder changes a ticket.
func TestCommentOnAnUnclaimedTicketOfTheDesk(t *testing.T) {
	d := newDeskHTTP(t)
	tk, err := d.h.tickets.Create(t.Context(), *d.people["requester"], application.CreateTicketInput{Title: "Design licence", CategoryID: mustCategoryOf(t, d), Priority: domain.PriorityMedium})
	if err != nil {
		t.Fatal(err)
	}
	path := "/tickets/" + strconv.FormatInt(tk.ID, 10)
	rec := d.post(t, "teammate", path+"/comments", url.Values{"body": {"Which design tool exactly?"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("comment on the unclaimed ticket = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Which design tool exactly?") {
		t.Error("the comment must appear in Activity")
	}
	page := d.get(t, "teammate", path).Body.String()
	header := between(t, page, `<div class="command-actions detail-actions">`, `<div class="cards">`)
	if !strings.Contains(header, "Claim ticket") && !strings.Contains(header, "Assign to me") {
		t.Error("the claim must stay offered")
	}
	if strings.Contains(header, "/transition") || strings.Contains(header, "Reassign to me") {
		t.Error("an unclaimed ticket offers no state change and no Reassign to me")
	}
	if got := d.post(t, "teammate", path+"/transition", url.Values{"to": {"in_progress"}}).Code; got != http.StatusForbidden {
		t.Fatalf("a desk member starting an unclaimed ticket = %d, want 403", got)
	}
}

// mustCategoryOf answers the category of the arranged ticket.
func mustCategoryOf(t *testing.T, d *deskHTTP) int64 {
	t.Helper()
	return scanOneInt(t, d.h.rawDB(t), `SELECT category_id FROM tickets WHERE id = ?`, d.ticket)
}

// TestMyWorkListsTheTicketsTeammatesHold: the third section lists the desk's
// open ticket Bruno holds, with its holder, its step and its heading's count; it follows
// the search box like the other sections; Hugo, of another desk, gets its empty
// state; and the holder's own list does not repeat it there.
func TestMyWorkListsTheTicketsTeammatesHold(t *testing.T) {
	d := newDeskHTTP(t)
	body := agentSectionsBody(t, d.h, d.sessions["teammate"], "")
	// Issue #544: the section headings carry the counts, so no summary line
	// repeats them, the teammates' count included.
	if strings.Contains(body, "agent-summary") || strings.Contains(body, "with teammates") {
		t.Errorf("the page must not repeat the section counts in a summary line, got: %s", body)
	}
	section := between(t, body, `id="teammates-tickets-title"`, `</section>`)
	for _, want := range []string{
		agentHeading("Assigned to teammates", 1),
		`<th>Assignee</th>`,
		`href="` + d.path("") + `">Production server down</a><span class="queue-requester">Rita Requester</span><span class="agent-task">Step: Handle the ticket</span>`,
		`<span class="queue-mark" aria-hidden="true">BH</span><span class="queue-assignee-name" title="Bruno Holder">Bruno Holder</span></span>`,
		`data-label="Desk">Front desk</td>`,
	} {
		if !strings.Contains(section, want) {
			t.Errorf("teammates section must contain %q, got: %s", want, section)
		}
	}
	if found := agentSectionsBody(t, d.h, d.sessions["teammate"], "?q=Production"); !strings.Contains(between(t, found, `id="teammates-tickets-title"`, `</section>`), d.path("")) {
		t.Error("the search box must find the teammate's ticket in its section")
	}
	if none := agentSectionsBody(t, d.h, d.sessions["teammate"], "?q=nothing-matches"); !strings.Contains(between(t, none, `id="teammates-tickets-title"`, `</section>`), "No tickets match your search.") {
		t.Error("an empty search must say so in the teammates section")
	}

	hugo := agentSectionsBody(t, d.h, d.sessions["other desk"], "")
	if strings.Contains(hugo, d.path("")) {
		t.Error("an agent of another desk must not see the ticket in My work")
	}
	if !strings.Contains(between(t, hugo, `id="teammates-tickets-title"`, `</section>`), "No tickets assigned to teammates.") {
		t.Error("Hugo's teammates section must show its empty state")
	}
	holder := agentSectionsBody(t, d.h, d.sessions["assignee"], "")
	if strings.Contains(between(t, holder, `id="teammates-tickets-title"`, `</section>`), d.path("")) {
		t.Error("the holder's own ticket must not be listed as a teammate's")
	}
}

// TestDeskVisibilityReachesTheExportAndTheNotifications: the CSV export answers
// what the agent may read, so it carries the teammate's ticket for Eva and not
// for Hugo. A mention reaches Eva (who is now a candidate), makes her a
// follower, and its notification row opens the ticket.
func TestDeskVisibilityReachesTheExportAndTheNotifications(t *testing.T) {
	d := newDeskHTTP(t)
	if body := d.get(t, "teammate", "/tickets/export.csv").Body.String(); !strings.Contains(body, "Production server down") {
		t.Error("Eva's export must carry the desk's ticket she can view")
	}
	if body := d.get(t, "other desk", "/tickets/export.csv").Body.String(); strings.Contains(body, "Production server down") {
		t.Error("Hugo's export must not carry another desk's ticket")
	}
	if rec := d.post(t, "assignee", d.path("/comments"), url.Values{"body": {"@Eva Teammate can you check db01?"}, "visibility": {"internal"}}); rec.Code != http.StatusOK {
		t.Fatalf("mention = %d", rec.Code)
	}
	if n := scanOneInt(t, d.h.rawDB(t), `SELECT COUNT(*) FROM notifications WHERE user_id = ? AND ticket_id = ? AND kind = 'mentioned'`, d.people["teammate"].ID, d.ticket); n != 1 {
		t.Fatalf("Eva's mention notifications = %d, want 1", n)
	}
	if n := scanOneInt(t, d.h.rawDB(t), `SELECT COUNT(*) FROM ticket_followers WHERE user_id = ? AND ticket_id = ?`, d.people["teammate"].ID, d.ticket); n != 1 {
		t.Fatalf("a mentioned teammate must become a follower, rows = %d", n)
	}
	panel := d.get(t, "teammate", "/notifications")
	if panel.Code != http.StatusOK || !strings.Contains(panel.Body.String(), "Production server down") {
		t.Fatalf("Eva's notification must show the ticket it links to (%d)", panel.Code)
	}
	if d.get(t, "teammate", d.path("")).Code != http.StatusOK {
		t.Fatal("the notification's link must open the ticket")
	}
}

// TestDeskVisibilityThroughMCPAndAPI: an agent's token reads what the agent
// reads (a visibility change of issue #543): Eva's MCP client gets the
// teammate's ticket, finds it in search, comments on it, and is refused a state
// change; Hugo's client meets a ticket that does not exist.
func TestDeskVisibilityThroughMCPAndAPI(t *testing.T) {
	f := newMCPFixture(t)
	d := arrangeDesk(t, f.h, f.root)
	evaToken, _ := f.mint(t, d.people["teammate"], "")
	eva := f.session(t, evaToken)
	detail := toolObject(t, callTool(t, eva, "get_ticket", map[string]any{"ticket_id": d.ticket}))
	if detail["title"] != "Production server down" {
		t.Fatalf("get_ticket = %#v", detail)
	}
	internal := false
	for _, c := range detail["comments"].([]any) {
		internal = internal || c.(map[string]any)["visibility"] == "internal"
	}
	if !internal {
		t.Error("a teammate's MCP read must carry the internal note")
	}
	found := toolObject(t, callTool(t, eva, "search_tickets", map[string]any{"q": "Production"}))
	if len(found["items"].([]any)) != 1 {
		t.Fatalf("search_tickets = %#v, want the teammate's ticket", found)
	}
	if c := toolObject(t, callTool(t, eva, "add_comment", map[string]any{"ticket_id": d.ticket, "body": "On it", "internal": true})); c["visibility"] != "internal" {
		t.Fatalf("add_comment = %#v", c)
	}
	toolProblem(t, callTool(t, eva, "transition_ticket", map[string]any{"ticket_id": d.ticket, "state": "resolved"}), problemForbidden, "only the assignee can change this ticket")
	toolProblem(t, callTool(t, eva, "complete_workflow_step", map[string]any{"ticket_id": d.ticket, "position": 2}), problemForbidden)

	hugoToken, _ := f.mint(t, d.people["other desk"], "")
	hugo := f.session(t, hugoToken)
	toolProblem(t, callTool(t, hugo, "get_ticket", map[string]any{"ticket_id": d.ticket}), problemNotFound)
	if none := toolObject(t, callTool(t, hugo, "search_tickets", map[string]any{"q": "Production"})); len(none["items"].([]any)) != 0 {
		t.Fatalf("Hugo's search = %#v, want nothing", none)
	}
	toolProblem(t, callTool(t, hugo, "add_comment", map[string]any{"ticket_id": d.ticket, "body": "Hi"}), problemNotFound)
}

// TestOutsideDeskAssigneeDoesNotOpenTheTicketToTheirDesk: a manual reassignment
// to somebody outside the ticket's desk leaves the desk where it was (issue
// #543). The new holder works the ticket as its assignee, the desk's members
// keep viewing it (Bruno, who handed it over, stays on it in the teammate tier;
// Eva lists it under "Assigned to teammates"), and the other members of the
// holder's own desk get nothing by any path: detail, comment, file, follow,
// reassignment, state change, My work, export and the mention list.
func TestOutsideDeskAssigneeDoesNotOpenTheTicketToTheirDesk(t *testing.T) {
	d := newDeskHTTP(t)
	nina := seedUserRole(t, d.h.store, "Nina Networks", "nina-543@example.com", domain.RoleAgent)
	if err := d.h.desks.AddMember(t.Context(), *d.h.admin, d.networkingID, nina.ID); err != nil {
		t.Fatalf("add Nina to Networking: %v", err)
	}
	d.people["holder's desk-mate"] = nina
	d.sessions["holder's desk-mate"] = seedSession(t, d.h.store, nina.ID).ID
	hugo := strconv.FormatInt(d.people["other desk"].ID, 10)

	rec := d.post(t, "assignee", d.path("/assign"), url.Values{"user_id": {hugo}, "reason": {"Networking owns the switch"}})
	if rec.Code != http.StatusOK || rec.Header().Get("HX-Redirect") != "" {
		t.Fatalf("hand over to Hugo = %d %q, want the detail in place", rec.Code, rec.Header().Get("HX-Redirect"))
	}
	if body := rec.Body.String(); !strings.Contains(body, `<span id="assign-user-value" class="prop-value">Hugo Networks</span>`) || !strings.Contains(body, "Reassign to me") {
		t.Error("Bruno keeps viewing the Front desk's ticket in the teammate tier")
	}

	// The holder from outside the desk works it as its assignee.
	if got := answerOf(d.get(t, "other desk", d.path(""))); got != ok {
		t.Fatalf("Hugo views his ticket = %s", got)
	}
	if got := answerOf(d.post(t, "other desk", d.path("/comments"), url.Values{"body": {"Looking at it"}, "visibility": {"internal"}})); got != ok {
		t.Fatalf("Hugo comments = %s", got)
	}
	// The desk keeps it: Eva views it and lists it with Hugo as its holder.
	if got := answerOf(d.get(t, "teammate", d.path(""))); got != ok {
		t.Fatalf("Eva views the Front desk's ticket Hugo holds = %s", got)
	}
	eva := between(t, agentSectionsBody(t, d.h, d.sessions["teammate"], ""), `id="teammates-tickets-title"`, `</section>`)
	if !strings.Contains(eva, `href="`+d.path("")+`"`) || !strings.Contains(eva, `title="Hugo Networks">Hugo Networks</span>`) {
		t.Errorf("Eva's teammates section must list the ticket Hugo holds, got: %s", eva)
	}

	// Hugo's desk-mate gets nothing.
	mate := "holder's desk-mate"
	for name, got := range map[string]answer{
		"view":                answerOf(d.get(t, mate, d.path(""))),
		"comment":             answerOf(d.post(t, mate, d.path("/comments"), url.Values{"body": {"Hi"}})),
		"attach":              answerOf(d.h.postMultipart(t, d.path("/comments"), url.Values{"body": {"File"}}, []multipartFile{{name: "n.txt", data: []byte("n")}}, d.sessions[mate])),
		"download attachment": answerOf(d.get(t, mate, "/attachments/"+strconv.FormatInt(d.attachment, 10))),
		"follow":              answerOf(d.post(t, mate, d.path("/follow"), nil)),
		"reassign to self":    answerOf(d.post(t, mate, d.path("/assign"), url.Values{"user_id": {strconv.FormatInt(nina.ID, 10)}, "reason": {"Mine"}})),
		"resolve":             answerOf(d.post(t, mate, d.path("/transition"), url.Values{"to": {"resolved"}})),
	} {
		if got != missing {
			t.Errorf("Hugo's desk-mate %s = %s, want 404", name, got)
		}
	}
	if body := agentSectionsBody(t, d.h, d.sessions[mate], ""); strings.Contains(body, d.path("")) {
		t.Error("Hugo's desk-mate must not find the ticket in My work")
	}
	if body := d.get(t, mate, "/tickets/export.csv").Body.String(); strings.Contains(body, "Production server down") {
		t.Error("Hugo's desk-mate's export must not carry the ticket")
	}
	composer := d.get(t, "admin", d.path("")).Body.String()
	if !strings.Contains(composer, `data-mention-name="Hugo Networks"`) || strings.Contains(composer, `data-mention-name="Nina Networks"`) {
		t.Error("the mention list offers the holder and never the holder's desk-mate")
	}
}

// TestDeskVisibilityThroughTheRESTAPI: an API key acts as its service user, and
// a service user is never offered as a desk member, so the desk arm adds nothing
// to the REST reads: an agent key without tickets:all meets the desk's ticket as
// missing in the detail and the list, and the tickets:all key keeps the whole
// queue as before.
func TestDeskVisibilityThroughTheRESTAPI(t *testing.T) {
	f := newAPIFixture(t)
	d := arrangeDesk(t, f.h, f.root)
	agent, wide := apiAgent(t, f)
	narrow := apiReadToken(t, f, agent, "tickets:read")
	path := "/api/v1/tickets/" + strconv.FormatInt(d.ticket, 10)
	if got := f.request("GET", path, "Bearer "+narrow, "", "").Code; got != http.StatusNotFound {
		t.Fatalf("agent key without tickets:all GET detail = %d, want 404", got)
	}
	if list := apiObject(t, f.request("GET", "/api/v1/tickets", "Bearer "+narrow, "", "")); len(list["items"].([]any)) != 0 {
		t.Errorf("agent key without tickets:all lists %#v, want nothing", list["items"])
	}
	if list := apiObject(t, f.request("GET", "/api/v1/tickets", "Bearer "+wide, "", "")); len(list["items"].([]any)) != 1 {
		t.Errorf("tickets:all key lists %#v, want the desk's ticket", list["items"])
	}
	if detail := apiObject(t, f.request("GET", path, "Bearer "+wide, "", "")); detail["title"] != "Production server down" {
		t.Fatalf("tickets:all key detail = %#v", detail)
	}
}
