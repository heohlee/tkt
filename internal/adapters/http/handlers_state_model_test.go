package httpadapter

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// Issue #542: one state model. These tests drive the real routes over the real
// database: every reopen voids the workflow and the Steps panel says so, a
// cancelled ticket stops being open work and stops its SLA clocks, a held
// ticket waits for the requester, and Activity names who did what.

// stateModelFixture files a ticket for a requester account in a category whose
// workflow asks the General desk to take it and then the assignee to handle it,
// resolving when the last step completes. The admin is a member of the desk.
type stateModelFixture struct {
	h         *harness
	requester *domain.User
	session   *domain.Session
	ticket    *domain.Ticket
	path      string
}

func newStateModelFixture(t *testing.T) *stateModelFixture {
	t.Helper()
	h := newHarness(t)
	deskID := h.seededDesk(t)
	cat, err := h.categories.Create(t.Context(), "Access")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.saveWorkflow(t, cat.ID, domain.WorkflowDefinition{
		{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: deskID, Strategy: domain.StrategyClaim}},
		personStep("Handle the ticket"),
	}, domain.OnFinishResolve)
	requester := seedUserRole(t, h.store, "Dani Usuario", "dani-542@tkt.test", domain.RoleUser)
	tkt, err := h.tickets.Create(t.Context(), *requester, application.CreateTicketInput{
		Title: "Shared folder access", Description: "Read access", CategoryID: cat.ID, Priority: domain.PriorityMedium,
	})
	if err != nil {
		t.Fatalf("create ticket: %v", err)
	}
	return &stateModelFixture{h: h, requester: requester, session: seedSession(t, h.store, requester.ID), ticket: tkt, path: ticketPath(tkt.ID)}
}

// post sends one staff form to the ticket and requires it to succeed: the
// redirect back to it, or the detail a completed step renders in place.
func (f *stateModelFixture) post(t *testing.T, suffix string, form url.Values) {
	t.Helper()
	rec := f.h.postForm(t, f.path+suffix, form, false)
	if (rec.Code != http.StatusSeeOther && rec.Code != http.StatusOK) || strings.Contains(rec.Body.String(), `class="error-banner"`) {
		t.Fatalf("POST %s%s = %d: %.600s", f.path, suffix, rec.Code, rec.Body.String())
	}
}

func (f *stateModelFixture) claim(t *testing.T) {
	f.post(t, "/workflow/steps/1/complete", url.Values{})
}
func (f *stateModelFixture) complete(t *testing.T) {
	f.post(t, "/workflow/steps/2/complete", url.Values{})
}

func (f *stateModelFixture) staffBody(t *testing.T) string {
	t.Helper()
	rec := f.h.get(t, f.path, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("staff detail = %d", rec.Code)
	}
	return rec.Body.String()
}

// stepsSection cuts the Steps card out of a detail page.
func stepsSection(t *testing.T, body string) string {
	t.Helper()
	start := strings.Index(body, `<section class="timeline-entry workflow-pending`)
	if start < 0 {
		t.Fatalf("the Steps panel must render: %s", body)
	}
	end := strings.Index(body[start:], `</section>`)
	return body[start : start+end]
}

// deskValue reads the Desk property of a detail page.
func deskValue(body string) string {
	m := regexp.MustCompile(`(?s)<span class="prop-label">Desk</span>\s*<span class="prop-value[^"]*">([^<]*)</span>`).FindStringSubmatch(body)
	if m == nil {
		return ""
	}
	return m[1]
}

// TestEveryReopenVoidsTheWorkflow pins acceptance criterion 2: a reopen from
// resolved, from closed, after a rejected resolution or from cancelled detaches
// the ticket from its workflow, and the Steps panel reads "Workflow ended ·
// handled manually" with the steps that ran ticked and no progress bar, the
// ticket keeps its desk, and Resolve, Put on hold, Cancel ticket and comments
// stay available.
func TestEveryReopenVoidsTheWorkflow(t *testing.T) {
	for _, tc := range []struct {
		name    string
		reopen  func(t *testing.T, f *stateModelFixture)
		allRan  bool
		comment string
	}{
		{"from resolved", func(t *testing.T, f *stateModelFixture) {
			f.claim(t)
			f.complete(t)
			f.post(t, "/transition", url.Values{"to": {"in_progress"}, "reason": {"Still denied"}})
		}, true, ""},
		{"after a rejected resolution", func(t *testing.T, f *stateModelFixture) {
			f.claim(t)
			f.complete(t)
			rec := f.h.postFormAs(t, f.path+"/confirmation", url.Values{"decision": {"reject"}}, f.session.ID)
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("reject = %d: %.400s", rec.Code, rec.Body.String())
			}
		}, true, ""},
		{"from closed", func(t *testing.T, f *stateModelFixture) {
			f.claim(t)
			f.complete(t)
			rec := f.h.postFormAs(t, f.path+"/confirmation", url.Values{"decision": {"confirm"}}, f.session.ID)
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("confirm = %d: %.400s", rec.Code, rec.Body.String())
			}
			f.post(t, "/transition", url.Values{"to": {"in_progress"}, "reason": {"Broke again"}})
		}, true, ""},
		{"from cancelled", func(t *testing.T, f *stateModelFixture) {
			f.claim(t)
			f.post(t, "/transition", url.Values{"to": {"cancelled"}, "reason": {"Duplicate"}})
			f.post(t, "/transition", url.Values{"to": {"in_progress"}, "reason": {"Not a duplicate"}})
		}, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStateModelFixture(t)
			tc.reopen(t, f)
			stored := mustTicket(t, f.h, f.ticket.ID)
			if stored.State != domain.StateInProgress || stored.WorkflowVersionID != nil {
				t.Fatalf("reopened ticket = state %s pin %v, want in_progress and detached", stored.State, stored.WorkflowVersionID)
			}
			body := f.staffBody(t)
			steps := stepsSection(t, body)
			if !strings.Contains(steps, `<span class="workflow-checklist-count">Workflow ended · handled manually</span>`) {
				t.Errorf("Steps must read the workflow ended and is handled manually: %s", steps)
			}
			for _, gone := range []string{`role="progressbar"`, "of 2 done", "workflow-checklist-badge", "workflow-pending-form"} {
				if strings.Contains(steps, gone) {
					t.Errorf("a voided workflow shows no %q: %s", gone, steps)
				}
			}
			ticked := strings.Count(steps, `<span class="workflow-checklist-glyph" aria-hidden="true">✓</span>`)
			if want := map[bool]int{true: 2, false: 1}[tc.allRan]; ticked != want {
				t.Errorf("Steps must tick the %d steps that ran, ticked %d: %s", want, ticked, steps)
			}
			if !strings.Contains(steps, "Handle the ticket") || !strings.Contains(steps, "workflow-pending-ended") {
				t.Errorf("Steps keeps the run's steps as history: %s", steps)
			}
			if got := deskValue(body); got != "General" {
				t.Errorf("Desk = %q, want the desk the ticket had (General)", got)
			}
			for _, want := range []string{
				`<input type="hidden" name="to" value="resolved"><button`,
				`aria-controls="ticket-hold-dialog"`,
				`aria-controls="ticket-cancel-dialog"`,
				`action="` + f.path + `/comments"`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("a reopened ticket keeps %q available", want)
				}
			}
		})
	}
}

// TestManualResolveOfAVoidedWorkflow pins what Resolve does once a reopen
// voided the workflow: no workflow is left to finish, so the ticket resolves
// by hand and asks its requester to confirm, as any manual resolution does.
func TestManualResolveOfAVoidedWorkflow(t *testing.T) {
	f := newStateModelFixture(t)
	f.claim(t)
	f.complete(t)
	f.post(t, "/transition", url.Values{"to": {"in_progress"}, "reason": {"Still denied"}})
	f.h.clock.Advance(time.Minute)
	f.post(t, "/transition", url.Values{"to": {"resolved"}})

	if stored := mustTicket(t, f.h, f.ticket.ID); stored.State != domain.StateResolved || stored.WorkflowVersionID != nil {
		t.Fatalf("manual resolve = state %s pin %v, want resolved and still detached", stored.State, stored.WorkflowVersionID)
	}
	rows, err := f.h.store.NotificationStore().ListForUser(t.Context(), f.requester.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	asked := 0
	for _, n := range rows {
		if n.Kind == domain.NotificationResolvedAwaitingConfirmation {
			asked++
		}
	}
	if asked != 2 {
		t.Fatalf("the requester must be asked to confirm each resolution (workflow and manual), got %d rows: %+v", asked, rows)
	}
	requesterBody := getDetailAs(t, f.h, f.path, f.session.ID, false).Body.String()
	if !strings.Contains(requesterBody, `name="decision" value="confirm"`) {
		t.Errorf("the requester must be offered the confirmation: %.2000s", requesterBody)
	}
	if !strings.Contains(stepsSection(t, f.staffBody(t)), "Workflow ended · handled manually") {
		t.Error("the resolved ticket keeps the voided workflow panel")
	}
}

// TestCancelledTicketIsNotOpenWork pins acceptance criterion 4: a cancelled
// ticket leaves the Unassigned tab and its count, both SLA clocks read Stopped
// and never turn breached however late it gets, and its Steps panel says the
// workflow ended because the ticket was cancelled, with the unrun steps
// unticked.
func TestCancelledTicketIsNotOpenWork(t *testing.T) {
	f := newStateModelFixture(t)
	form := slaPanelForm("80")
	form.Set("sla_enabled", "1")
	if rec := f.h.postForm(t, "/settings/sla", form, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("enable SLA: status = %d", rec.Code)
	}
	cancelled, err := f.h.tickets.Create(t.Context(), *f.requester, application.CreateTicketInput{
		Title: "VPN drops every ten minutes", Description: "From home", CategoryID: f.ticket.CategoryID, Priority: domain.PriorityHigh,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := ticketPath(cancelled.ID)
	if rec := f.h.postForm(t, path+"/transition", url.Values{"to": {"cancelled"}, "reason": {"Duplicate"}}, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("cancel = %d", rec.Code)
	}

	queue := f.h.get(t, "/tickets?view=unassigned", false).Body.String()
	if strings.Contains(queue, cancelled.Title) || !strings.Contains(queue, f.ticket.Title) {
		t.Errorf("the Unassigned tab lists open unassigned work only: %s", queue)
	}
	if !regexp.MustCompile(`(?s)view=unassigned"[^>]*>[^<]*Unassigned\s*<span[^>]*>1</span>`).MatchString(queue) {
		t.Errorf("the Unassigned tab must count 1 (the cancelled ticket is not open work): %s", queue)
	}
	all := f.h.get(t, "/tickets", false).Body.String()
	if !strings.Contains(all, cancelled.Title) {
		t.Errorf("the cancelled ticket stays under All: %s", all)
	}

	f.h.clock.Advance(30 * 24 * time.Hour)
	body := f.h.get(t, path, false).Body.String()
	steps := stepsSection(t, body)
	if !strings.Contains(steps, `<span class="workflow-checklist-count">Workflow ended · ticket cancelled</span>`) || strings.Contains(steps, `role="progressbar"`) {
		t.Errorf("a cancelled ticket's Steps panel says the workflow ended: %s", steps)
	}
	if n := strings.Count(steps, `<span class="workflow-checklist-glyph" aria-hidden="true">○</span>`); n != 2 {
		t.Errorf("the unrun steps stay unticked, got %d rings: %s", n, steps)
	}
	if n := strings.Count(body, `<span class="sla-state-word">Stopped</span>`); n != 2 {
		t.Errorf("both SLA clocks read Stopped, got %d: %s", n, body)
	}
	for _, gone := range []string{"Breached", "data-sla-countdown>", "overdue"} {
		if strings.Contains(body, gone) {
			t.Errorf("a stopped SLA shows no %q", gone)
		}
	}
	queue = f.h.get(t, "/tickets?sort=urgency", false).Body.String()
	if strings.Contains(queue, `<span class="sla-state-word">Breached</span>`) {
		t.Errorf("no milestone of the cancelled ticket is reported breached later: %s", queue)
	}
}

// TestCancelledTicketKeepsAMissedSLA pins the cancellation verdict (issue
// #542): cancelling never erases a missed commitment. A ticket cancelled after
// its first-response deadline but within its resolution target shows the first
// response Breached and the resolution Stopped in its SLA panel, with no
// countdown, however late it gets, and its queue row reads Breached.
func TestCancelledTicketKeepsAMissedSLA(t *testing.T) {
	f := newStateModelFixture(t)
	form := slaPanelForm("80")
	form.Set("sla_enabled", "1")
	if rec := f.h.postForm(t, "/settings/sla", form, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("enable SLA: status = %d", rec.Code)
	}
	tkt, err := f.h.tickets.Create(t.Context(), *f.requester, application.CreateTicketInput{
		Title: "Printer jams on every page", Description: "Third floor", CategoryID: f.ticket.CategoryID, Priority: domain.PriorityHigh,
	})
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := f.h.store.SLAStore().TicketSLA(t.Context(), tkt.ID)
	if err != nil || frozen == nil {
		t.Fatalf("frozen SLA = %v, %v", frozen, err)
	}
	f.h.clock.Advance(frozen.DueFirstResponseAt.Sub(f.h.clock.Now()) + time.Minute)
	if !f.h.clock.Now().Before(frozen.DueResolveAt) {
		t.Fatalf("fixture: cancellation %v must fall before the resolution due %v", f.h.clock.Now(), frozen.DueResolveAt)
	}
	path := ticketPath(tkt.ID)
	if rec := f.h.postForm(t, path+"/transition", url.Values{"to": {"cancelled"}, "reason": {"Replaced the printer"}}, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("cancel = %d", rec.Code)
	}

	f.h.clock.Advance(30 * 24 * time.Hour)
	body := f.h.get(t, path, false).Body.String()
	firstResponse := regexp.MustCompile(`(?s)<span class="prop-label">First response</span>\s*<span class="prop-value sla-value">(.*?)</span>\s*</div>`).FindStringSubmatch(body)
	resolve := regexp.MustCompile(`(?s)<span class="prop-label">Resolve</span>\s*<span class="prop-value sla-value">(.*?)</span>\s*</div>`).FindStringSubmatch(body)
	if firstResponse == nil || resolve == nil {
		t.Fatalf("the SLA panel lists both milestones: %s", body)
	}
	if !strings.Contains(firstResponse[1], `<span class="sla-state-word">Breached</span>`) {
		t.Errorf("the missed first response reads Breached: %s", firstResponse[1])
	}
	if !strings.Contains(resolve[1], `<span class="sla-state-word">Stopped</span>`) {
		t.Errorf("the pending resolution reads Stopped: %s", resolve[1])
	}
	if strings.Contains(body, "data-sla-countdown>") {
		t.Errorf("a cancelled ticket's SLA never ticks: %s", body)
	}
	queue := f.h.get(t, "/tickets?sort=urgency", false).Body.String()
	if !strings.Contains(queue, `<span class="sla-state-word">Breached</span>`) {
		t.Errorf("the queue's SLA column keeps the breach of the cancelled ticket: %s", queue)
	}
}

// TestReopenedTicketResolveSLACountsAgain pins the reopened SLA: the resolution
// that met the commitment no longer stands, so the Resolve clock counts down
// again toward the commitment made at creation instead of reading Met.
func TestReopenedTicketResolveSLACountsAgain(t *testing.T) {
	f := newStateModelFixture(t)
	form := slaPanelForm("80")
	form.Set("sla_enabled", "1")
	if rec := f.h.postForm(t, "/settings/sla", form, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("enable SLA: status = %d", rec.Code)
	}
	tkt, err := f.h.tickets.Create(t.Context(), *f.requester, application.CreateTicketInput{
		Title: "Reopen me", Description: "d", CategoryID: f.ticket.CategoryID, Priority: domain.PriorityMedium,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := ticketPath(tkt.ID)
	frozen, err := f.h.store.SLAStore().TicketSLA(t.Context(), tkt.ID)
	if err != nil || frozen == nil {
		t.Fatalf("frozen SLA = %v, %v", frozen, err)
	}
	for _, form := range []url.Values{{"to": {"resolved"}}, {"to": {"in_progress"}, "reason": {"Still denied"}}} {
		if rec := f.h.postForm(t, path+"/transition", form, false); rec.Code != http.StatusSeeOther {
			t.Fatalf("transition %v = %d", form, rec.Code)
		}
	}
	body := f.h.get(t, path, false).Body.String()
	if !strings.Contains(body, `<time datetime="`+formatDatetime(frozen.DueResolveAt)+`" data-sla-countdown>`) {
		t.Errorf("the reopened ticket's Resolve clock counts down again: %s", body)
	}
	if strings.Contains(body, `<span class="sla-state-word">Met</span>`) {
		t.Errorf("a voided resolution no longer reads Met: %s", body)
	}
}

// TestHeldTicketStepsWaitForTheRequester pins acceptance criterion 5: while the
// ticket is on hold the Steps panel reads "Waiting for the requester" in the
// grey chip and on the step itself, for the assignee and for other staff, with
// no "Your turn" call to act, while Complete stays available to the assignee.
func TestHeldTicketStepsWaitForTheRequester(t *testing.T) {
	f := newStateModelFixture(t)
	f.claim(t)
	f.post(t, "/hold", url.Values{"reason": {"Send the server serial number"}})
	other := seedUserRole(t, f.h.store, "Eva Admin", "eva-542@tkt.test", domain.RoleAdmin)
	otherSession := seedSession(t, f.h.store, other.ID)
	for name, body := range map[string]string{
		"assignee":    f.staffBody(t),
		"other staff": getDetailAs(t, f.h, f.path, otherSession.ID, false).Body.String(),
	} {
		steps := stepsSection(t, body)
		for _, want := range []string{
			`<span class="chip">Waiting for the requester</span>`,
			`<span class="workflow-checklist-meta">Waiting for the requester</span>`,
			`workflow-pending-info`,
		} {
			if !strings.Contains(steps, want) {
				t.Errorf("%s: held Steps must contain %q: %s", name, want, steps)
			}
		}
		for _, gone := range []string{"Your turn", "Waiting on you", "workflow-pending-action", "workflow-checklist-badge"} {
			if strings.Contains(steps, gone) {
				t.Errorf("%s: held Steps must not say %q: %s", name, gone, steps)
			}
		}
		if hasComplete := strings.Contains(steps, `workflow-pending-complete`); hasComplete != (name == "assignee") {
			t.Errorf("%s: Complete offered = %v", name, hasComplete)
		}
	}
}

// TestActivityNamesEveryActor pins acceptance criterion 6: the automatic moves
// a workflow makes are signed "System", the assignee's form reads "completed
// the step", and the state inside a sentence is emphasised.
func TestActivityNamesEveryActor(t *testing.T) {
	f := newStateModelFixture(t)
	f.claim(t)
	f.complete(t)
	body := f.staffBody(t)
	timeline := body[strings.Index(body, `<div id="timeline">`):]
	for _, want := range []string{
		`<strong class="timeline-actor">System</strong> <span class="timeline-action">moved the ticket to <strong class="timeline-value">resolved</strong></span>`,
		`<strong class="timeline-actor">System</strong> <span class="timeline-action">moved the ticket to <strong class="timeline-value">in progress</strong></span>`,
		`<strong class="timeline-actor">You</strong> <span class="timeline-action">completed the step</span>`,
	} {
		if !strings.Contains(timeline, want) {
			t.Errorf("Activity must contain %q: %.4000s", want, timeline)
		}
	}
	if strings.Contains(timeline, "submitted work details") {
		t.Error("the assignee's form no longer reads submitted work details")
	}
	if regexp.MustCompile(`<div class="narrative"><span class="timeline-action">`).MatchString(timeline) {
		t.Errorf("every Activity entry names an actor: %.4000s", timeline)
	}
	requester := getDetailAs(t, f.h, f.path, f.session.ID, false).Body.String()
	if !strings.Contains(requester, `<strong class="timeline-actor">Admin</strong> <span class="timeline-action">completed the step</span>`) {
		t.Errorf("another reader sees the person who completed the step: %.4000s", requester)
	}
}

// TestReopenWithoutReasonIsRefused pins acceptance criterion 3 on the HTML
// path: a reopen from resolved with no reason (the browser check bypassed) is
// refused, the ticket stays resolved, and the Reopen dialog comes back open
// with the server's message; a reopen with a reason shows it in Activity.
func TestReopenWithoutReasonIsRefused(t *testing.T) {
	f := newStateModelFixture(t)
	f.claim(t)
	f.complete(t)
	for _, hx := range []bool{false, true} {
		rec := f.h.postForm(t, f.path+"/transition", url.Values{"to": {"in_progress"}, "reason": {"  "}}, hx)
		body := rec.Body.String()
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("hx=%v reopen without reason = %d, want 422", hx, rec.Code)
		}
		if !strings.Contains(body, `<dialog id="ticket-transition-dialog" aria-labelledby="ticket-transition-dialog-title" aria-describedby="ticket-transition-dialog-copy" open data-open-on-load>`) ||
			!strings.Contains(body, `<p class="hold-dialog-error" role="alert">A reason is required to reopen the ticket.</p>`) {
			t.Errorf("hx=%v the Reopen dialog must come back open with the refusal: %s", hx, body)
		}
	}
	if stored := mustTicket(t, f.h, f.ticket.ID); stored.State != domain.StateResolved || stored.WorkflowVersionID == nil {
		t.Fatalf("a refused reopen changes nothing: state %s pin %v", stored.State, stored.WorkflowVersionID)
	}
	f.post(t, "/transition", url.Values{"to": {"in_progress"}, "reason": {"Access still denied"}})
	if body := f.staffBody(t); !strings.Contains(body, `<div class="timeline-body">Access still denied</div>`) {
		t.Errorf("Activity shows the reopen reason: %.3000s", body)
	}
}

// TestTicketKeepsItsDesk pins the Desk property through the lifecycle (issue
// #542): a ticket waiting at a desk that is assigned by hand, resolved without
// the claim, reopened or cancelled keeps the desk its run reached instead of
// falling back to "—".
func TestTicketKeepsItsDesk(t *testing.T) {
	f := newStateModelFixture(t)
	f.post(t, "/assign", url.Values{"user_id": {itoa(f.h.admin.ID)}})
	for _, step := range []struct {
		name string
		form url.Values
	}{
		{"waiting at the desk", nil},
		{"resolved by hand", url.Values{"to": {"resolved"}}},
		{"reopened", url.Values{"to": {"in_progress"}, "reason": {"Still denied"}}},
		{"cancelled", url.Values{"to": {"cancelled"}, "reason": {"Duplicate"}}},
	} {
		if step.form != nil {
			f.post(t, "/transition", step.form)
		}
		if got := deskValue(f.staffBody(t)); got != "General" {
			t.Errorf("%s: Desk = %q, want General", step.name, got)
		}
	}
}

// TestRequesterNotificationSpeaksTheOneVocabulary pins acceptance criterion 1 in
// the requester's bell: the state change reads with the same labels the
// requester's list and pill use ("New", "In Progress"), each emphasised.
func TestRequesterNotificationSpeaksTheOneVocabulary(t *testing.T) {
	f := newStateModelFixture(t)
	f.claim(t)
	rec := notificationPanelAs(t, f.h, f.session.ID, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("panel = %d", rec.Code)
	}
	want := `<span class="notification-what">State changed from <strong class="timeline-value">New</strong> to <strong class="timeline-value">In Progress</strong></span>`
	if !strings.Contains(rec.Body.String(), want) {
		t.Errorf("the requester's notification must read %s: %s", want, rec.Body.String())
	}
	list := doRequest(f.h.mux, f.h.mw, http.MethodGet, "/tickets", map[string]string{"Cookie": sessionCookie + "=" + f.session.ID}).Body.String()
	if !strings.Contains(list, `<span class="badge in_progress">In Progress</span>`) {
		t.Errorf("the requester's list names the state the notification names: %s", list)
	}
}
