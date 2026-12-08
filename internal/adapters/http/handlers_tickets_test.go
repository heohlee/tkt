package httpadapter

import (
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// ticketForm builds a valid create-ticket form; mod may override fields.
func ticketForm(mod func(url.Values)) url.Values {
	f := url.Values{
		"title":           {"Login page down"},
		"description":     {"The login form 500s on submit"},
		"requester_name":  {"Ana Torres"},
		"requester_email": {"ana@example.com"},
		"category_id":     {"1"},
		"priority":        {"high"},
	}
	if mod != nil {
		mod(f)
	}
	return f
}

// Amendment 2 (WB): creation is strictly unassigned. The mere PRESENCE of a
// user_id or assignee_id parameter — ANY value, including the empties a stale
// cached form submits — must be rejected with the typed assignee validation
// error through renderCreateError (422) with ZERO ticket/pin/run/audit rows,
// for every role. No silent drop, no normalization, no hidden direct path.
func TestCreateTicket_UnassignedOnly(t *testing.T) {
	const wantMsg = "tickets are created unassigned — assignment happens later through the category flow"

	roles := []struct {
		name string
		role domain.Role
	}{
		{"user", domain.RoleUser},
		{"agent", domain.RoleAgent},
		{"admin", domain.RoleAdmin},
		{"root", domain.RoleRoot},
	}
	params := []string{"user_id", "assignee_id"}
	values := []struct {
		name  string
		value func(h *harness) string
	}{
		{"empty value (stale cached form)", func(*harness) string { return "" }},
		{"populated valid staff id", func(h *harness) string { return strconv.FormatInt(h.admin.ID, 10) }},
		{"populated unknown id", func(*harness) string { return "9999" }},
	}

	for _, role := range roles {
		t.Run("role="+role.name, func(t *testing.T) {
			for _, param := range params {
				for _, v := range values {
					t.Run(param+"/"+v.name, func(t *testing.T) {
						h := newHarness(t)
						actor := seedUserRole(t, h.store, role.name, role.name+"-creator@tkt.test", role.role)
						sess := seedSession(t, h.store, actor.ID)

						form := ticketForm(func(f url.Values) {
							f.Set("category_id", strconv.FormatInt(h.bugCategory.ID, 10))
							f.Set(param, v.value(h))
						})
						rec := h.postFormAs(t, "/tickets", form, sess.ID)

						if rec.Code != http.StatusUnprocessableEntity {
							t.Errorf("status = %d, want 422 (body %.300s)", rec.Code, rec.Body.String())
						}
						if !strings.Contains(rec.Body.String(), wantMsg) {
							t.Errorf("re-render must carry the typed assignee message %q, got: %.400s", wantMsg, rec.Body.String())
						}

						// A rejected creation persists NOTHING: no ticket, no pin
						// (tickets row), no run, no audit of any kind.
						db := h.rawDB(t)
						for _, probe := range []struct {
							what  string
							query string
						}{
							{"tickets", "SELECT COUNT(*) FROM tickets"},
							{"workflow runs", "SELECT COUNT(*) FROM ticket_workflow_runs"},
							{"audit events", "SELECT COUNT(*) FROM audit_events"},
						} {
							if n := scanOneInt(t, db, probe.query); n != 0 {
								t.Errorf("%s rows = %d, want 0 (rejected creation must write nothing)", probe.what, n)
							}
						}
					})
				}
			}
		})
	}
}

// TestCreateTicket_UnassignedOnly_Precedence proves the assignee presence
// check runs BEFORE any other binding/validation: an assignee-carrying form
// that ALSO lacks a title answers the assignee message, not the title one.
func TestCreateTicket_UnassignedOnly_Precedence(t *testing.T) {
	h := newHarness(t)
	form := ticketForm(func(f url.Values) {
		f.Set("title", "   ")
		f.Set("user_id", strconv.FormatInt(h.admin.ID, 10))
	})
	rec := h.postForm(t, "/tickets", form, false)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "tickets are created unassigned") {
		t.Errorf("assignee presence must win over later validation, got: %.400s", rec.Body.String())
	}
}

// TestCreateTicket_UnassignedOnly_PositiveControl proves the rejection is not
// over-broad: the same form WITHOUT any assignee parameter still creates an
// unassigned ticket with its active pinned run.
func TestCreateTicket_UnassignedOnly_PositiveControl(t *testing.T) {
	h := newHarness(t)
	rec := h.postForm(t, "/tickets", ticketForm(func(f url.Values) {
		f.Set("category_id", strconv.FormatInt(h.bugCategory.ID, 10))
	}), false)
	wantRedirect(t, rec, http.StatusSeeOther, "/tickets")

	view, err := h.tickets.GetByID(t.Context(), *h.admin, 1)
	if err != nil {
		t.Fatalf("created ticket must be readable: %v", err)
	}
	if view.Ticket.UserID != nil {
		t.Errorf("every created ticket starts unassigned, got assignee %d", *view.Ticket.UserID)
	}
	db := h.rawDB(t)
	if n := scanOneInt(t, db, "SELECT COUNT(*) FROM ticket_workflow_runs WHERE ticket_id=1"); n != 1 {
		t.Errorf("workflow runs for created ticket = %d, want 1 active run", n)
	}
}

// TestRenderNewTicketFormNoAssigneeControl proves the create form renders NO
// assignee selector or input for ANY role (Amendment 2 WB.3), while the
// detail-page assignment control keeps its own separate plumbing.
func TestRenderNewTicketFormNoAssigneeControl(t *testing.T) {
	roles := []domain.Role{domain.RoleUser, domain.RoleAgent, domain.RoleAdmin, domain.RoleRoot}
	for _, role := range roles {
		t.Run(string(role), func(t *testing.T) {
			h := newHarness(t)
			if role != domain.RoleAdmin {
				actor := seedUserRole(t, h.store, string(role), string(role)+"@tkt.test", role)
				sess := seedSession(t, h.store, actor.ID)
				req := httptest.NewRequest(http.MethodGet, "/tickets/new", nil)
				req.Header.Set("Cookie", sessionCookie+"="+sess.ID)
				rec := httptest.NewRecorder()
				h.mw.Wrap(h.mux).ServeHTTP(rec, req)
				assertNewFormHasNoAssignee(t, rec)
				return
			}
			assertNewFormHasNoAssignee(t, h.get(t, "/tickets/new", false))
		})
	}

	// The detail-page assignment flow keeps its own select (POST
	// /tickets/{id}/assign plumbing stays untouched).
	h := newHarness(t)
	tkt := h.seedTicket(t, "detail assign control", nil)
	detail := h.get(t, "/tickets/"+strconv.FormatInt(tkt.ID, 10), false)
	if detail.Code != http.StatusOK || !strings.Contains(detail.Body.String(), `id="assign-user"`) {
		t.Errorf("detail-page assignment UI must stay unaffected (status %d)", detail.Code)
	}
}

func assertNewFormHasNoAssignee(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, absent := range []string{`Assigned user`, `id="user_id"`, `name="user_id"`} {
		if strings.Contains(body, absent) {
			t.Errorf("create form must not render assignee control %q for any role, got: %.500s", absent, body)
		}
	}
}

// TestRootRedirectsToTickets proves GET / redirects 303 to /tickets.
func TestRootRedirectsToTickets(t *testing.T) {
	h := newHarness(t)
	rec := h.get(t, "/", false)
	wantRedirect(t, rec, http.StatusSeeOther, "/tickets")
}

// TestTicketsIndexEmpty proves the empty list renders the index page with
// the empty state.
func TestTicketsIndexEmpty(t *testing.T) {
	h := newHarness(t)
	rec := h.get(t, "/tickets", false)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "<!DOCTYPE html>") {
		t.Error("full page must include the shell")
	}
	for _, want := range []string{"No tickets yet", "0 tickets"} {
		if !strings.Contains(body, want) {
			t.Errorf("unfiltered empty list must show %q, got: %s", want, body)
		}
	}
	if strings.Contains(body, `class="pagination"`) {
		t.Errorf("unfiltered empty list must hide pagination, got: %s", body)
	}
}

// TestTicketsIndexRows proves seeded tickets render with readable numbers
// (TKT-N) and titles in newest-first order.
func TestTicketsIndexFilteredEmpty(t *testing.T) {
	h := newHarness(t)
	rec := h.get(t, "/tickets?q=absent", false)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"No tickets match your filters", `href="/tickets"`, `aria-label="Clear filters"`} {
		if !strings.Contains(body, want) {
			t.Errorf("filtered empty list must contain %q, got: %s", want, body)
		}
	}
	if strings.Contains(body, "No tickets yet") {
		t.Errorf("filtered empty list must not use the unfiltered copy, got: %s", body)
	}
}

func TestTicketsPaginationHiddenForSingleResult(t *testing.T) {
	h := newHarness(t)
	h.seedTicket(t, "Only ticket", nil)

	body := h.get(t, "/tickets", false).Body.String()
	if !strings.Contains(body, "1 ticket") {
		t.Errorf("single result must use singular scoped total, got: %s", body)
	}
	if strings.Contains(body, `class="pagination"`) {
		t.Errorf("single result must hide pagination, got: %s", body)
	}
}

func TestTicketsPaginationHrefPreservesQuery(t *testing.T) {
	f := filterState{
		State:      domain.StateInProgress,
		Priority:   domain.PriorityHigh,
		CategoryID: "12",
		UserID:     "34",
		Q:          "network outage",
	}
	want := "/tickets?category_id=12&page=3&priority=high&q=network+outage&state=in_progress&user_id=34"
	if got := listHref(f, 3); got != want {
		t.Errorf("listHref = %q, want %q", got, want)
	}
}

// TestParseFiltersSort (issue #211, PR 4, T5) proves each accepted sort value
// sets exactly its query flag and that an unknown, empty, or absent value
// silently selects the default newest-first order: a sort is not a filter, so
// it never produces a 422 or an error page (threat matrix).
func TestParseFiltersSort(t *testing.T) {
	for _, tc := range []struct {
		name         string
		query        string
		wantSort     string
		wantPriority bool
		wantUrgency  bool
	}{
		{name: "newest", query: "?sort=newest", wantSort: sortNewest},
		{name: "priority", query: "?sort=priority", wantSort: sortPriority, wantPriority: true},
		{name: "urgency", query: "?sort=urgency", wantSort: sortUrgency, wantUrgency: true},
		{name: "unknown", query: "?sort=bogus", wantSort: sortNewest},
		{name: "empty", query: "?sort=", wantSort: sortNewest},
		{name: "absent", query: "", wantSort: sortNewest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := parseFilters(httptest.NewRequest(http.MethodGet, "/tickets"+tc.query, nil))
			if f.Sort != tc.wantSort {
				t.Errorf("Sort = %q, want %q", f.Sort, tc.wantSort)
			}
			q := f.query()
			if q.SortByPriority != tc.wantPriority || q.SortByUrgency != tc.wantUrgency {
				t.Errorf("query flags = (priority %t, urgency %t), want (priority %t, urgency %t)",
					q.SortByPriority, q.SortByUrgency, tc.wantPriority, tc.wantUrgency)
			}
		})
	}
}

// TestTicketHrefsPreserveSort (issue #211, PR 4, T5) proves both href
// builders keep an explicit non-default ordering so paging and the agent
// queue preserve the chosen order, while the default newest-first order is
// never written into a URL — no explicit choice keeps generated URLs
// byte-identical to before.
func TestTicketHrefsPreserveSort(t *testing.T) {
	f := filterState{Sort: sortUrgency}
	if got, want := listHref(f, 2), "/tickets?page=2&sort=urgency"; got != want {
		t.Errorf("listHref = %q, want %q", got, want)
	}
	if got, want := agentListHref(f, agentPages{Assigned: 2, Done: 1, Claimable: 1, Teammates: 1}), "/tickets?assigned_page=2&sort=urgency"; got != want {
		t.Errorf("agentListHref = %q, want %q", got, want)
	}
	if got := ticketFilterValues(f).Get("sort"); got != sortUrgency {
		t.Errorf("ticketFilterValues sort = %q, want %q", got, sortUrgency)
	}

	for _, tc := range []struct {
		name string
		sort string
	}{
		{name: "empty default", sort: ""},
		{name: "explicit newest", sort: sortNewest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := filterState{Sort: tc.sort}
			if got := listHref(f, 1); got != "/tickets" {
				t.Errorf("listHref = %q, want /tickets (default must not write sort)", got)
			}
			if got := ticketFilterValues(f).Get("sort"); got != "" {
				t.Errorf("ticketFilterValues sort = %q, want empty", got)
			}
		})
	}
}

// TestTicketsIndexSortRoundTrip (issue #211, PR 4, T5) proves the visible
// order control round-trips: ?sort=urgency selects the Urgency option and
// survives into the pagination hrefs, an unknown value is silently ignored
// (never echoed as a selected option), and no explicit sort keeps the default
// newest-first selection with clean hrefs.
func TestTicketsIndexSortRoundTrip(t *testing.T) {
	h := newHarness(t)
	for i := 0; i < 11; i++ {
		h.seedTicket(t, "Paged ticket "+string(rune('A'+i)), nil)
	}

	urgency := h.get(t, "/tickets?sort=urgency", false).Body.String()
	if !strings.Contains(urgency, `<option value="urgency" selected>Urgency</option>`) {
		t.Errorf("sort=urgency must mark the Urgency option selected, got: %s", urgency)
	}
	if !strings.Contains(urgency, `page=2&amp;sort=urgency`) {
		t.Errorf("pagination hrefs must carry sort=urgency, got: %s", urgency)
	}

	unknown := h.get(t, "/tickets?sort=bogus", false).Body.String()
	for _, absent := range []string{`value="bogus"`, `sort=bogus`} {
		if strings.Contains(unknown, absent) {
			t.Errorf("unknown sort must be ignored, not echoed as %q, got: %s", absent, unknown)
		}
	}
	if !strings.Contains(unknown, `<option value="newest" selected>Newest first</option>`) {
		t.Errorf("unknown sort must select the default newest-first option, got: %s", unknown)
	}

	plain := h.get(t, "/tickets", false).Body.String()
	if !strings.Contains(plain, `<option value="newest" selected>Newest first</option>`) {
		t.Errorf("default sort must mark Newest first selected, got: %s", plain)
	}
	if strings.Contains(plain, "sort=urgency") || strings.Contains(plain, "sort=priority") {
		t.Errorf("no explicit sort must not write a sort into any URL, got: %s", plain)
	}
}

// TestTicketsIndexSortByUrgency (issue #211, PR 4, T5) proves the parsed sort
// reaches the query layer. SLA is enabled through the real settings route so
// each create freezes a real commitment (a fresh commitment is on_track with
// a pending milestone). The high-priority ticket with a PENDING response is
// due before the critical ticket whose response was MET (it then waits on its
// resolve deadline), so the urgency order is the reverse of both the
// newest-first order and the priority order.
func TestTicketsIndexSortByUrgency(t *testing.T) {
	h := newHarness(t)
	form := slaPanelForm("80")
	form.Set("sla_enabled", "1")
	if rec := h.postForm(t, "/settings/sla", form, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("enable SLA: status = %d, want %d", rec.Code, http.StatusSeeOther)
	}

	urgent := h.seedTicket(t, "Urgent pending response", func(in *application.CreateTicketInput) {
		in.Priority = domain.PriorityHigh
	})
	relaxed := h.seedTicket(t, "Relaxed met response", func(in *application.CreateTicketInput) {
		in.Priority = domain.PriorityCritical
	})
	if _, err := h.comments.Add(t.Context(), *h.admin, relaxed.ID, "On it", "public"); err != nil {
		t.Fatalf("freeze a met first response: %v", err)
	}

	ordered := func(body string, first, second *domain.Ticket) bool {
		i, j := strings.Index(body, first.Title), strings.Index(body, second.Title)
		if i < 0 || j < 0 {
			t.Fatalf("list must render %q and %q, got: %s", first.Title, second.Title, body)
		}
		return i < j
	}

	urgency := h.get(t, "/tickets?sort=urgency", false).Body.String()
	// Both tickets must carry a frozen commitment for the ordering to be about
	// the SLA at all. An on_track ticket renders NO signal — the quiet default
	// is silence — so the commitment is proven against the store, where it is a
	// fact rather than a rendering choice.
	for _, tk := range []*domain.Ticket{urgent, relaxed} {
		frozen, err := h.store.SLAStore().TicketSLA(t.Context(), tk.ID)
		if err != nil || frozen == nil {
			t.Fatalf("ticket %d must carry a frozen commitment, got %v (err %v)", tk.ID, frozen, err)
		}
	}
	if !ordered(urgency, urgent, relaxed) {
		t.Errorf("?sort=urgency must return the urgent-first order, got: %s", urgency)
	}
	if body := h.get(t, "/tickets", false).Body.String(); !ordered(body, relaxed, urgent) {
		t.Errorf("no sort must keep the newest-first order, got: %s", body)
	}
}

func TestTicketsIndexRows(t *testing.T) {
	h := newHarness(t)
	first := h.seedTicket(t, "First ticket", nil)
	second := h.seedTicket(t, "Second ticket", nil)
	_ = first
	_ = second

	rec := h.get(t, "/tickets", false)
	body := rec.Body.String()

	if !strings.Contains(body, "First ticket") || !strings.Contains(body, "Second ticket") {
		t.Errorf("list must show both tickets, got: %s", body)
	}
	if !strings.Contains(body, "TKT-1") || !strings.Contains(body, "TKT-2") {
		t.Errorf("list must render readable TKT-N numbers, got: %s", body)
	}
	// Newest first (id DESC tiebreak).
	if strings.Index(body, "Second ticket") > strings.Index(body, "First ticket") {
		t.Errorf("newest ticket must sort first, got: %s", body)
	}
}

// TestTicketsIndexHXFragment proves GET /tickets with HX-Request returns only
// the canonical filtered list fragment, without obsolete OOB summary chips.
func TestTicketsIndexHXFragment(t *testing.T) {
	h := newHarness(t)
	h.seedTicket(t, "First ticket", nil)

	rec := h.get(t, "/tickets", true)

	body := rec.Body.String()
	if strings.Contains(body, "<html>") {
		t.Errorf("HX list must not contain <html>, got: %s", body)
	}
	if !strings.Contains(body, "First ticket") {
		t.Errorf("fragment must render the rows, got: %s", body)
	}
	if strings.Contains(body, `hx-swap-oob`) || strings.Contains(body, `id="chips"`) {
		t.Errorf("HX list must not carry obsolete summary chip markup, got: %s", body)
	}
}

// TestTicketsIndexStateFilter proves state filtering (ticket-search spec):
// only matching tickets render and the filter bar remains the active surface.
func TestTicketsIndexStateFilter(t *testing.T) {
	h := newHarness(t)
	a := h.seedTicket(t, "Resolved one", nil)
	h.seedTransition(t, a.ID, domain.StateResolved, "")
	b := h.seedTicket(t, "Cancelled one", nil)
	h.seedTransition(t, b.ID, domain.StateCancelled, "duplicate request")
	h.seedTicket(t, "Fresh one", nil)

	rec := h.get(t, "/tickets?state=resolved", false)
	body := rec.Body.String()

	if !strings.Contains(body, "Resolved one") {
		t.Errorf("filtered list must include the resolved ticket, got: %s", body)
	}
	if strings.Contains(body, "Fresh one") || strings.Contains(body, "Cancelled one") {
		t.Errorf("filtered list must exclude non-matching tickets, got: %s", body)
	}
	if !strings.Contains(body, `<option value="resolved" selected>Resolved</option>`) {
		t.Errorf("state filter must remain selected with a human label, got: %s", body)
	}
}

func TestTicketsIndexUsesHumanLabelsAndIDHeading(t *testing.T) {
	h := newHarness(t)
	tkt := h.seedTicket(t, "Login page down", nil)
	h.seedTransition(t, tkt.ID, domain.StateInProgress, "")

	body := h.get(t, "/tickets", false).Body.String()
	for _, want := range []string{"<th>ID</th>", ">In Progress</span>", `<span class="ticket-priority-value">Medium</span>`} {
		if !strings.Contains(body, want) {
			t.Errorf("ticket list must contain %q, got: %s", want, body)
		}
	}
	if strings.Contains(body, ">in_progress<") {
		t.Errorf("ticket list must not expose internal enum labels, got: %s", body)
	}
}

// TestTicketsSearchText proves the FTS text filter (q) narrows the list.
func TestTicketsSearchText(t *testing.T) {
	h := newHarness(t)
	h.seedTicket(t, "Network outage", nil)
	h.seedTicket(t, "Printer jam", nil)

	rec := h.get(t, "/tickets?q=network", false)
	body := rec.Body.String()

	if !strings.Contains(body, "Network outage") {
		t.Errorf("search must match the title, got: %s", body)
	}
	if strings.Contains(body, "Printer jam") {
		t.Errorf("search must exclude non-matching tickets, got: %s", body)
	}
}

// TestTicketsIndexRoleSearchControls proves the S2 compact search is the
// single visible text-search control for every role. Admin/root retain advanced
// filters while agent/user role actors receive only the compact control.
func TestTicketsIndexRoleSearchControls(t *testing.T) {
	h := newHarness(t)

	tests := []struct {
		name                string
		role                domain.Role
		wantAdvancedFilters bool
	}{
		{name: "agent", role: domain.RoleAgent, wantAdvancedFilters: false},
		{name: "admin", role: domain.RoleAdmin, wantAdvancedFilters: true},
		{name: "root", role: domain.RoleRoot, wantAdvancedFilters: true},
		{name: "user", role: domain.RoleUser, wantAdvancedFilters: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			actor := seedUserRole(t, h.store, tt.name, tt.name+"@example.com", tt.role)
			session := seedSession(t, h.store, actor.ID)
			rec := doRequest(h.mux, h.mw, http.MethodGet, "/tickets?q=printer", map[string]string{
				"Cookie": sessionCookie + "=" + session.ID,
			})
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}

			body := rec.Body.String()
			if got := strings.Count(body, `class="ticket-search search-field"`); got != 1 {
				t.Errorf("compact search controls = %d, want 1, got: %s", got, body)
			}
			if !strings.Contains(body, `<svg class="search-icon" viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">`) {
				t.Errorf("compact search must render the shared decorative search icon, got: %s", body)
			}
			if got := strings.Count(body, `type="search"`); got != 1 {
				t.Errorf("visible q controls = %d, want 1, got: %s", got, body)
			}
			gotAdvancedFilters := strings.Contains(body, `name="state"`)
			if gotAdvancedFilters != tt.wantAdvancedFilters {
				t.Errorf("advanced filters = %t, want %t, got: %s", gotAdvancedFilters, tt.wantAdvancedFilters, body)
			}
		})
	}
}

// TestTicketsSearchUserRoleDoesNotLeakMatchingTickets proves compact searches
// preserve the existing server-side own-ticket scope for user-role actors.
func TestTicketsSearchUserRoleDoesNotLeakMatchingTickets(t *testing.T) {
	h := newHarness(t)
	user := seedUserRole(t, h.store, "Ula", "ula@example.com", domain.RoleUser)
	session := seedSession(t, h.store, user.ID)

	if _, err := h.tickets.Create(t.Context(), *user, application.CreateTicketInput{
		Title: "Shared printer issue", CategoryID: h.bugCategory.ID, Priority: domain.PriorityMedium,
	}); err != nil {
		t.Fatalf("create user ticket: %v", err)
	}
	if _, err := h.tickets.Create(t.Context(), *h.admin, application.CreateTicketInput{
		Title: "Shared printer issue for admin", CategoryID: h.bugCategory.ID, Priority: domain.PriorityMedium,
	}); err != nil {
		t.Fatalf("create other ticket: %v", err)
	}

	rec := doRequest(h.mux, h.mw, http.MethodGet, "/tickets?q=shared+printer", map[string]string{
		"Cookie": sessionCookie + "=" + session.ID,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Shared printer issue") {
		t.Errorf("user search must include own matching ticket, got: %s", body)
	}
	if strings.Contains(body, "Shared printer issue for admin") {
		t.Errorf("user search must exclude another user's matching ticket, got: %s", body)
	}
	if !strings.Contains(body, `id="open-tickets-title">Open · 1</h2>`) {
		t.Errorf("user scoped result count must describe only the visible ticket, got: %s", body)
	}
}

// TestTicketsSearchByNumber proves the search box matches the ticket ID
// (TKT-N) as well as the title.
func TestTicketsSearchByNumber(t *testing.T) {
	h := newHarness(t)
	h.seedTicket(t, "Network outage", nil)
	h.seedTicket(t, "Printer jam", nil)

	body := h.get(t, "/tickets?q=TKT-2", false).Body.String()
	if !strings.Contains(body, "Printer jam") {
		t.Errorf("search by TKT-2 must match the ticket, got: %s", body)
	}
	if strings.Contains(body, "Network outage") {
		t.Errorf("search by TKT-2 must exclude other tickets, got: %s", body)
	}
}

// TestTicketsSearchSpecialCharsNo500 proves FTS syntax characters in q never
// error (threat matrix): invalid input degrades to no text filter.
func TestTicketsSearchSpecialCharsNo500(t *testing.T) {
	h := newHarness(t)
	h.seedTicket(t, "Network outage", nil)

	for _, q := range []string{`"`, `(`, `*`, `:`, `a OR b`} {
		rec := h.get(t, "/tickets?q="+url.QueryEscape(q), false)
		if rec.Code != http.StatusOK {
			t.Errorf("q=%q status = %d, want 200", q, rec.Code)
		}
	}
}

// TestTicketsPaginationProves stable pagination: 25 tickets → page 1 has 10,
// page 3 has 5, and the page footer reports "Page X of 3" (D2).
func TestTicketsPagination(t *testing.T) {
	h := newHarness(t)
	for i := 0; i < 25; i++ {
		h.seedTicket(t, "Ticket "+string(rune('A'+i)), nil)
	}

	page1 := h.get(t, "/tickets", false)
	if !strings.Contains(page1.Body.String(), "Page 1 of 3") {
		t.Errorf("page footer must read Page 1 of 3, got: %s", page1.Body.String())
	}
	// 10 rows on page 1: rows are <tr> inside .queue; count occurrences of
	// the class="num" cell.
	if got := strings.Count(page1.Body.String(), `class="num"`); got != 10 {
		t.Errorf("page 1 must show 10 tickets, got %d", got)
	}

	page3 := h.get(t, "/tickets?page=3", false)
	if !strings.Contains(page3.Body.String(), "Page 3 of 3") {
		t.Errorf("page footer must read Page 3 of 3, got: %s", page3.Body.String())
	}
	if got := strings.Count(page3.Body.String(), `class="num"`); got != 5 {
		t.Errorf("page 3 must show 5 tickets, got %d", got)
	}

	// Pages do not overlap: the newest ticket (Ticket Y) appears only on
	// page 1, the oldest (Ticket A) only on page 3.
	if strings.Contains(page3.Body.String(), "Ticket Y") {
		t.Errorf("page 3 must not repeat page-1 tickets, got: %s", page3.Body.String())
	}
	if !strings.Contains(page3.Body.String(), "Ticket A") {
		t.Errorf("page 3 must hold the oldest tickets, got: %s", page3.Body.String())
	}
}

// TestTicketsNewFormRenders proves GET /tickets/new serves the create form
// with category options.
// TestTicketsIndexUserScopeOwnOnly proves a user-role actor's list shows
// ONLY their own tickets, never another requester's (ticket-access spec:
// user SHALL access only tickets they created).
func TestTicketsIndexUserScopeOwnOnly(t *testing.T) {
	h := newHarness(t)
	user := seedUserRole(t, h.store, "Ula", "ula@example.com", domain.RoleUser)
	sess := seedSession(t, h.store, user.ID)

	// Ula's own ticket via the real service (session requester persisted).
	if _, err := h.tickets.Create(t.Context(), *user, application.CreateTicketInput{
		Title: "Ula's ticket", CategoryID: h.bugCategory.ID, Priority: domain.PriorityMedium,
	}); err != nil {
		t.Fatalf("create ula ticket: %v", err)
	}
	// Admin's ticket — must never appear in Ula's list.
	if _, err := h.tickets.Create(t.Context(), *h.admin, application.CreateTicketInput{
		Title: "Admin's ticket", CategoryID: h.bugCategory.ID, Priority: domain.PriorityMedium,
	}); err != nil {
		t.Fatalf("create admin ticket: %v", err)
	}

	rec := doRequest(h.mux, h.mw, "GET", "/tickets", map[string]string{"Cookie": sessionCookie + "=" + sess.ID})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Ula&#39;s ticket") {
		t.Errorf("Ula's list must show her own ticket, got: %s", body)
	}
	if strings.Contains(body, "Admin&#39;s ticket") {
		t.Errorf("Ula's list must NOT show the admin's ticket, got: %s", body)
	}
}

// TestTicketsIndexAgentScopeAssignedOnly proves an agent-role actor's list
// shows ONLY their assigned tickets — never unassigned ones and never
// another agent's (ticket-access spec: agent SHALL access only assigned).
func TestTicketsIndexAgentScopeAssignedOnly(t *testing.T) {
	h := newHarness(t)
	agent := seedUserRole(t, h.store, "Xylo", "xylo@example.com", domain.RoleAgent)
	sess := seedSession(t, h.store, agent.ID)

	if _, err := h.tickets.Create(t.Context(), *h.admin, application.CreateTicketInput{
		Title: "Mine", CategoryID: h.bugCategory.ID, Priority: domain.PriorityMedium,
	}); err != nil {
		t.Fatalf("create unassigned ticket: %v", err)
	}
	h.assignTicket(t, 1, agent.ID)
	if _, err := h.tickets.Create(t.Context(), *h.admin, application.CreateTicketInput{
		Title: "Not mine", CategoryID: h.bugCategory.ID, Priority: domain.PriorityMedium,
	}); err != nil {
		t.Fatalf("create unassigned ticket: %v", err)
	}

	rec := doRequest(h.mux, h.mw, "GET", "/tickets", map[string]string{"Cookie": sessionCookie + "=" + sess.ID})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Mine") {
		t.Errorf("agent's list must show their assigned ticket, got: %s", body)
	}
	if strings.Contains(body, "Not mine") {
		t.Errorf("agent's list must NOT show unassigned tickets, got: %s", body)
	}
}

// TestTicketsIndexRootFullQueue proves a root-role actor sees the full
// queue like admin (ticket-access spec: admin/root full queue).
func TestTicketsIndexRootFullQueue(t *testing.T) {
	h := newHarness(t)
	root := seedUserRole(t, h.store, "Root", "root@example.com", domain.RoleRoot)
	sess := seedSession(t, h.store, root.ID)
	h.seedTicket(t, "seed one", nil)
	h.seedTicket(t, "seed two", nil)

	rec := doRequest(h.mux, h.mw, "GET", "/tickets", map[string]string{"Cookie": sessionCookie + "=" + sess.ID})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "seed one") || !strings.Contains(body, "seed two") {
		t.Errorf("root must see the full queue, got: %s", body)
	}
}

// TestTicketShowUserDeniedOthersTicket proves the detail route is scoped:
// a user-role actor requesting another user's ticket gets 404 — the ticket
// is indistinguishable from a missing one (ticket-access spec: direct
// request for another's ticket is denied). The refusal is the app's own
// not-found PAGE, not a bare sentence (S2): the reader keeps the shell,
// reads the message in the instance language and is offered the way back to
// their tickets, while nothing about the ticket appears in it.
func TestTicketShowUserDeniedOthersTicket(t *testing.T) {
	for _, tc := range []struct {
		name     string
		language string
		title    string
		back     string
	}{
		{name: "english", language: application.InterfaceLanguageEnglish, title: "Page not found", back: "Back to tickets"},
		{name: "spanish", language: application.InterfaceLanguageSpanish, title: "Página no encontrada", back: "Volver a los tickets"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			if err := h.store.SettingsStore().SetInterfaceLanguage(t.Context(), tc.language); err != nil {
				t.Fatalf("set interface language: %v", err)
			}
			user := seedUserRole(t, h.store, "Ula", "ula@example.com", domain.RoleUser)
			sess := seedSession(t, h.store, user.ID)

			// Admin creates the ticket; it is NOT Ula's.
			if _, err := h.tickets.Create(t.Context(), *h.admin, application.CreateTicketInput{
				Title: "Admin's private ticket", CategoryID: h.bugCategory.ID, Priority: domain.PriorityMedium,
			}); err != nil {
				t.Fatalf("create ticket: %v", err)
			}

			rec := doRequest(h.mux, h.mw, "GET", "/tickets/1", map[string]string{"Cookie": sessionCookie + "=" + sess.ID})
			if rec.Code != http.StatusNotFound {
				t.Errorf("status = %d, want 404 (out-of-scope detail must be denied)", rec.Code)
			}
			if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
				t.Errorf("Content-Type = %q, want the not-found page", got)
			}
			body := rec.Body.String()
			// The shell: the rail every page carries, in the instance language.
			for _, want := range []string{
				`<aside class="sidebar" id="sidebar"`,
				`lang="` + tc.language + `"`,
				`<h1 class="command-title">` + tc.title + `</h1>`,
				`href="/tickets"`,
				tc.back,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("the not-found page must render %q, got: %.1200s", want, body)
				}
			}
			// Revealing nothing: the ticket's own facts stay out of the refusal.
			for _, leak := range []string{"Admin's private ticket", "TKT-1"} {
				if strings.Contains(body, leak) {
					t.Errorf("the not-found page leaks %q: %.1200s", leak, body)
				}
			}
			// Indistinguishable from a ticket that does not exist (S2): the same
			// page, byte for byte, or the refusal itself would tell the reader the
			// ticket is there and theirs to open.
			missing := doRequest(h.mux, h.mw, "GET", "/tickets/999", map[string]string{"Cookie": sessionCookie + "=" + sess.ID})
			if missing.Code != http.StatusNotFound {
				t.Fatalf("status for a missing ticket = %d, want 404", missing.Code)
			}
			if missingBody := missing.Body.String(); missingBody != body {
				t.Errorf("the out-of-scope and the missing ticket must answer the same page, got: %.1200s != %.1200s", body, missingBody)
			}
		})
	}
}

// TestTicketShowAgentDeniedUnassigned proves an agent cannot open an
// unassigned ticket by direct lookup (agent scope = assigned only).
func TestTicketShowAgentDeniedUnassigned(t *testing.T) {
	h := newHarness(t)
	agent := seedUserRole(t, h.store, "Xylo", "xylo@example.com", domain.RoleAgent)
	sess := seedSession(t, h.store, agent.ID)

	if _, err := h.tickets.Create(t.Context(), *h.admin, application.CreateTicketInput{
		Title: "Unassigned", CategoryID: h.bugCategory.ID, Priority: domain.PriorityMedium,
	}); err != nil {
		t.Fatalf("create ticket: %v", err)
	}

	rec := doRequest(h.mux, h.mw, "GET", "/tickets/1", map[string]string{"Cookie": sessionCookie + "=" + sess.ID})
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404 (unassigned ticket out of agent scope)", rec.Code)
	}
}

func TestTicketsNewFormRenders(t *testing.T) {
	h := newHarness(t)
	rec := h.get(t, "/tickets/new", false)

	body := rec.Body.String()
	if !strings.Contains(body, "New ticket") {
		t.Errorf("new form must render, got: %s", body)
	}
	if !strings.Contains(body, "Bugs") {
		t.Errorf("form must offer the category options, got: %s", body)
	}
}

// TestTicketCreateSuccessFullPage proves POST /tickets (full request) stores
// the ticket with a readable number, state new, and redirects 303 to the
// detail page (create-ticket spec).
func TestTicketCreateSuccessFullPage(t *testing.T) {
	h := newHarness(t)
	form := ticketForm(func(f url.Values) { f.Set("category_id", strconv.FormatInt(h.bugCategory.ID, 10)) })

	rec := h.postForm(t, "/tickets", form, false)

	wantRedirect(t, rec, http.StatusSeeOther, "/tickets")

	view, err := h.tickets.GetByID(t.Context(), *h.admin, 1)
	if err != nil {
		t.Fatalf("created ticket must be readable: %v", err)
	}
	if view.Ticket.Number != 1 {
		t.Errorf("number = %d, want 1 (first ticket)", view.Ticket.Number)
	}
	if view.Ticket.State != domain.StateNew {
		t.Errorf("state = %q, want new", view.Ticket.State)
	}
	if view.Ticket.Title != "Login page down" {
		t.Errorf("title = %q, want Login page down", view.Ticket.Title)
	}
}

// TestTicketCreateNormalisesTheTitle is issue #544: creation stores a title
// the way the detail edit does, line breaks as spaces, edges trimmed and runs
// of spaces collapsed.
func TestTicketCreateNormalisesTheTitle(t *testing.T) {
	h := newHarness(t)
	form := ticketForm(func(f url.Values) {
		f.Set("category_id", strconv.FormatInt(h.bugCategory.ID, 10))
		f.Set("title", "  Padded\ntitle  \n")
	})

	rec := h.postForm(t, "/tickets", form, false)

	wantRedirect(t, rec, http.StatusSeeOther, "/tickets")
	view, err := h.tickets.GetByID(t.Context(), *h.admin, 1)
	if err != nil {
		t.Fatalf("created ticket must be readable: %v", err)
	}
	if view.Ticket.Title != "Padded title" {
		t.Errorf("title = %q, want %q", view.Ticket.Title, "Padded title")
	}
}

// TestTicketCreateHXFragment proves the HX create path returns the
// ticket_list fragment instead of redirecting.
func TestTicketCreateHXFragment(t *testing.T) {
	h := newHarness(t)
	form := ticketForm(func(f url.Values) { f.Set("category_id", strconv.FormatInt(h.bugCategory.ID, 10)) })

	rec := h.postForm(t, "/tickets", form, true)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "<html>") {
		t.Errorf("HX create must return the fragment, got: %s", body)
	}
	if !strings.Contains(body, "Login page down") {
		t.Errorf("fragment must show the refreshed list with the new ticket, got: %s", body)
	}
	if strings.Contains(body, `hx-swap-oob`) {
		t.Errorf("fragment must not carry obsolete OOB markup, got: %s", body)
	}
}

// TestTicketCreateMissingTitle422 proves the empty-title rejection: 422 with
// the English message re-rendered on the form, no ticket stored.
func TestTicketCreateMissingTitle422(t *testing.T) {
	h := newHarness(t)
	form := ticketForm(func(f url.Values) { f.Set("title", "   ") })

	rec := h.postForm(t, "/tickets", form, false)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want 422", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, domain.ErrMsgTitleRequired) {
		t.Errorf("re-render must show %q, got: %s", domain.ErrMsgTitleRequired, body)
	}
	for _, want := range []string{`name="title" value="   "`, `The login form 500s on submit`, `<option value="high" selected>High</option>`} {
		if !strings.Contains(body, want) {
			t.Errorf("422 re-render must preserve submitted value %q, got: %s", want, body)
		}
	}
	_, err := h.tickets.GetByID(t.Context(), *h.admin, 1)
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("no ticket may be stored, GetByID err = %v (want ErrNotFound)", err)
	}
}

// TestTicketCreateInvalidCategory422 proves a missing/non-numeric category
// is a 422 (validation), not a 404.
func TestTicketCreateInvalidCategory422(t *testing.T) {
	h := newHarness(t)
	for _, cat := range []string{"", "abc"} {
		form := ticketForm(func(f url.Values) { f.Set("category_id", cat) })
		rec := h.postForm(t, "/tickets", form, false)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("category_id=%q status = %d, want 422", cat, rec.Code)
		}
	}
}

// TestTicketCreateInvalidPriority422 proves an unsupported priority value is
// rejected with 422 (invalid-priority spec).
func TestTicketCreateInvalidPriority422(t *testing.T) {
	h := newHarness(t)
	form := ticketForm(func(f url.Values) {
		f.Set("category_id", strconv.FormatInt(h.bugCategory.ID, 10))
		f.Set("priority", "urgent")
	})

	rec := h.postForm(t, "/tickets", form, false)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want 422", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), domain.ErrMsgInvalidPriority) {
		t.Errorf("re-render must show %q, got: %s", domain.ErrMsgInvalidPriority, rec.Body.String())
	}
}

// TestTicketNewFormHasNoRequesterFields proves the create form does not
// expose requester inputs at all (ticket-management spec: requester is
// always the session operator — no impersonation vector).
func TestTicketNewFormHasNoRequesterFields(t *testing.T) {
	h := newHarness(t)
	rec := h.get(t, "/tickets/new", false)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "requester_name") || strings.Contains(body, "requester_email") {
		t.Errorf("create form must not expose requester fields, got: %s", body)
	}
}

// TestTicketCreateDerivesRequesterFromSession proves a ticket created via
// the form stores the SESSION operator as requester, even when a forged
// request posts requester_* values (ticket-management spec: derived from
// session, never caller-supplied).
func TestTicketCreateDerivesRequesterFromSession(t *testing.T) {
	h := newHarness(t)
	rec := h.postForm(t, "/tickets", url.Values{
		"title":           {"Forged requester attempt"},
		"category_id":     {"1"},
		"priority":        {"medium"},
		"requester_name":  {"Evil Mallory"},
		"requester_email": {"mallory@example.com"},
	}, false)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	detail := h.get(t, "/tickets/1", false).Body.String()
	if !strings.Contains(detail, `>Requester</span>`) || !strings.Contains(detail, "Admin") {
		t.Errorf("requester must be the session operator shown in the sidebar, got: %s", detail)
	}
	if strings.Contains(detail, "Evil Mallory") {
		t.Errorf("requester must NOT be the forged value, got: %s", detail)
	}
}

// TestTicketCreateIgnoresForgedRequesterUserID proves a forged
// requester_user_id form value is ignored: the stored requester user id is
// the session user's, never the caller-supplied one (ticket-access spec:
// requester identity MUST NOT be supplied by any caller).
func TestTicketCreateIgnoresForgedRequesterUserID(t *testing.T) {
	h := newHarness(t)
	user := seedUserRole(t, h.store, "Ula", "ula@example.com", domain.RoleUser)
	sess := seedSession(t, h.store, user.ID)

	rec := h.postFormAs(t, "/tickets", url.Values{
		"title":             {"Forged requester id"},
		"category_id":       {strconv.FormatInt(h.bugCategory.ID, 10)},
		"priority":          {"medium"},
		"requester_user_id": {strconv.FormatInt(h.admin.ID, 10)},
	}, sess.ID)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	view, err := h.tickets.GetByID(t.Context(), *h.admin, 1)
	if err != nil {
		t.Fatalf("created ticket must be readable: %v", err)
	}
	if view.Ticket.RequesterUserID == nil || *view.Ticket.RequesterUserID != user.ID {
		t.Errorf("requester_user_id = %v, want session user %d (forged value ignored)", view.Ticket.RequesterUserID, user.ID)
	}
}

// TestTicketCreateUserRoleRejectsAssignment proves a user-role actor
// posting an assignee gets 422 and no ticket is stored (ticket-management
// spec: assignment inputs rejected for role user).
func TestTicketCreateUserRoleRejectsAssignment(t *testing.T) {
	h := newHarness(t)
	user := seedUserRole(t, h.store, "Ula", "ula@example.com", domain.RoleUser)
	sess := seedSession(t, h.store, user.ID)
	beto := h.createUser(t, "Beto", "beto@example.com", "s3cret-pass-12")

	form := ticketForm(func(f url.Values) {
		f.Set("category_id", strconv.FormatInt(h.bugCategory.ID, 10))
		f.Set("user_id", strconv.FormatInt(beto.ID, 10))
	})
	rec := h.postFormAs(t, "/tickets", form, sess.ID)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want 422", rec.Code)
	}
	_, err := h.tickets.GetByID(t.Context(), *h.admin, 1)
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("no ticket may be stored, GetByID err = %v (want ErrNotFound)", err)
	}
}

// --- Issue #382: the weekly strip left the queue; the metrics page owns the KPIs ---

// TestTicketsIndexCarriesNoSummaryStrip proves no role's queue renders the
// operational summary any more, in the full page or the HX fragment.
func TestTicketsIndexCarriesNoSummaryStrip(t *testing.T) {
	h := newHarness(t)
	for _, role := range []domain.Role{domain.RoleAdmin, domain.RoleRoot, domain.RoleAgent, domain.RoleUser} {
		actor := seedUserRole(t, h.store, string(role), string(role)+"-strip@example.com", role)
		for _, hx := range []bool{false, true} {
			headers := map[string]string{"Cookie": sessionCookie + "=" + seedSession(t, h.store, actor.ID).ID}
			if hx {
				headers["HX-Request"] = "true"
			}
			rec := doRequest(h.mux, h.mw, http.MethodGet, "/tickets", headers)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s hx=%t status = %d", role, hx, rec.Code)
			}
			body := rec.Body.String()
			for _, gone := range []string{`id="ticket-metrics"`, "ticket-metrics-cards", "/static/ticket_metrics.css", "/static/ticket_metrics.js"} {
				if strings.Contains(body, gone) {
					t.Errorf("%s hx=%t queue must not carry %q", role, hx, gone)
				}
			}
		}
	}
}

// TestTicketMetricsPageRendersTheKPIRow proves the metrics page shows the
// five headline cards of the selected period above the charts.
func TestTicketMetricsPageRendersTheKPIRow(t *testing.T) {
	h := newHarness(t)
	h.seedTicket(t, "week ticket", nil)
	body := h.get(t, "/tickets/metrics", false).Body.String()
	kpis := strings.Index(body, `class="ticket-metrics-cards ticket-metrics-kpis"`)
	grid := strings.Index(body, `class="ticket-metrics-grid"`)
	if kpis < 0 || grid < 0 || kpis > grid {
		t.Fatalf("KPI row must render above the charts (%d < %d): %.600s", kpis, grid, body)
	}
	row := body[kpis:grid]
	// Five cards remain present; unavailable duration and SLA figures use prose.
	if got := strings.Count(row, `class="ticket-metrics-card"`); got != 5 {
		t.Errorf("KPI cards = %d, want 5: %s", got, row)
	}
	for _, label := range []string{"Created", "Resolved", "Pending", "Mean resolution", "SLA"} {
		if !strings.Contains(row, label) {
			t.Errorf("KPI row must carry %q: %s", label, row)
		}
	}
	if !strings.Contains(row, "Not enough historical data to calculate resolution times.") {
		t.Errorf("unavailable mean must use prose instead of a fabricated duration: %s", row)
	}
}

// TestMetricsReturnHrefSafety proves the return URL only carries recognized, safely re-encoded parameters.
func TestMetricsReturnHrefSafety(t *testing.T) {
	for _, tt := range []struct{ raw, want string }{
		{"/tickets", "/tickets"},
		{"/tickets?state=new&q=printer&hack=<script>", "/tickets?q=printer&state=new"},
		{"/tickets?priority=high", "/tickets?priority=high"},
		{"/tickets?state=nope", "/tickets"},
		{"/tickets?page=3", "/tickets?page=3"},
		{"/tickets?page=1", "/tickets"},
		{"/users?state=new", "/tickets"},
		{"https://evil.example/tickets?state=new", "/tickets"},
		{"//evil.example/tickets?state=new", "/tickets"},
		{"/tickets?state=new&%zz", "/tickets?state=new"}, // malformed pair silently dropped
	} {
		if got := metricsReturnHref(tt.raw); got != tt.want {
			t.Errorf("metricsReturnHref(%q) = %q, want %q", tt.raw, got, tt.want)
		}
	}
}

// TestTicketMetricsStaticAsset proves the summary stylesheet is served as CSS.
func TestTicketMetricsStaticAsset(t *testing.T) {
	h := newHarness(t)
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/ticket_metrics.css", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/css; charset=utf-8" {
		t.Errorf("Content-Type = %q, want text/css; charset=utf-8", got)
	}
	for _, want := range []string{".ticket-metrics-kpis", ".ticket-metrics-cards", "@media(max-width:640px)"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("stylesheet must contain %q, got: %s", want, rec.Body.String())
		}
	}
}

// TestTicketMetricsStaticScript proves the summary sync script is served as
// JavaScript and mirrors the current list query into the View metrics link.
func TestTicketMetricsStaticScript(t *testing.T) {
	h := newHarness(t)
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/ticket_metrics.js", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/javascript; charset=utf-8" {
		t.Errorf("Content-Type = %q, want text/javascript; charset=utf-8", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache", got)
	}
	for _, want := range []string{"syncViewMetricsLink", "/tickets/metrics?return=", "htmx:afterSwap", "htmx:pushedIntoHistory", "htmx:historyRestore"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("script must contain %q, got: %s", want, rec.Body.String())
		}
	}
}

// TestTicketListSLACellMarkup (issue #211, PR 4) pins the SLA cell shapes in
// the plain staff table: an at_risk row renders the badge plus the pending
// response deadline, and a row whose ticket has no frozen commitment renders
// an EMPTY cell — never a "no SLA" badge. The on_track silence needs a real
// commitment, so TestTicketsIndexSLAIsStaffOnly proves it, not this fixture.
func TestTicketListSLACellMarkup(t *testing.T) {
	body := renderGolden(t, "tickets_index", "ticket_list", fixtureListData(), true)

	atRisk := `<td data-label="SLA"><span class="sla-state"><span class="sla-dot at_risk" aria-hidden="true"></span><span class="sla-state-word">At Risk</span></span> </td>`
	if !strings.Contains(body, atRisk) {
		t.Errorf("at_risk row must render the badge and pending deadline %q, got: %s", atRisk, body)
	}
	if !strings.Contains(body, `<td data-label="SLA"></td>`) {
		t.Errorf("a ticket with no frozen SLA must render an empty SLA cell, got: %s", body)
	}
	for _, absent := range []string{`>No SLA<`, `badge none`} {
		if strings.Contains(body, absent) {
			t.Errorf("no-SLA row must not render %q, got: %s", absent, body)
		}
	}
}

// TestTicketsIndexSLABadgeIsStaffOnly (issue #211, PR 4) proves the SLA badge
// and the outstanding deadline render in the two STAFF ticket lists (the
// admin table and the assigned agent queue) and are ABSENT from the requester
// list, which must stay SLA-blind. The harness enables SLA and creates a
// frozen commitment through the real service, so the projection comes from a
// real commitment, not a hand-built store.
func TestTicketsIndexSLAIsStaffOnly(t *testing.T) {
	h := newHarness(t)

	// Enable SLA through the real settings route so the create path freezes
	// the commitment against the category matrix the migration materialized.
	form := slaPanelForm("80")
	form.Set("sla_enabled", "1")
	if rec := h.postForm(t, "/settings/sla", form, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("enable SLA: status = %d, want %d", rec.Code, http.StatusSeeOther)
	}

	// A staff ticket that the admin table and the assigned agent queue render.
	staffTicket := h.seedTicket(t, "Freeze me", nil)
	agent := seedUserRole(t, h.store, "Ava", "ava-sla@example.com", domain.RoleAgent)
	agentSession := seedSession(t, h.store, agent.ID)
	h.assignTicket(t, staffTicket.ID, agent.ID)

	// A requester-owned ticket so the requester list is non-empty.
	requester := seedUserRole(t, h.store, "Rosa", "rosa-sla@example.com", domain.RoleUser)
	requesterSession := seedSession(t, h.store, requester.ID)
	requesterTicket, err := h.tickets.Create(t.Context(), *requester, application.CreateTicketInput{
		Title: "Requester request", CategoryID: h.bugCategory.ID, Priority: domain.PriorityMedium,
	})
	if err != nil {
		t.Fatalf("create requester ticket: %v", err)
	}

	// A fresh commitment is on_track, and on_track renders NO badge: the
	// pending response deadline is what proves the SLA reached the row.

	adminBody := h.get(t, "/tickets", false).Body.String()
	if !strings.Contains(adminBody, "<th>SLA</th>") {
		t.Errorf("admin list must render the SLA column header, got: %s", adminBody)
	}
	if !strings.Contains(adminBody, `class="sla-dot on_track"`) {
		t.Errorf("the admin list must name the on_track state, got: %s", adminBody)
	}
	// Silence is the quiet default for an on_track commitment, so the proof
	// that the SLA reaches the staff row is the frozen commitment itself.
	if frozen, err := h.store.SLAStore().TicketSLA(t.Context(), staffTicket.ID); err != nil || frozen == nil {
		t.Fatalf("the staff ticket must carry a frozen commitment, got %v (err %v)", frozen, err)
	}

	agentRec := doRequest(h.mux, h.mw, http.MethodGet, "/tickets", map[string]string{
		"Cookie": sessionCookie + "=" + agentSession.ID,
	})
	if agentRec.Code != http.StatusOK {
		t.Fatalf("agent tickets status = %d, want 200", agentRec.Code)
	}
	agentBody := agentRec.Body.String()
	if !strings.Contains(agentBody, `class="sla-dot on_track"`) {
		t.Errorf("the agent list must name the on_track state, got: %s", agentBody)
	}

	requesterRec := doRequest(h.mux, h.mw, http.MethodGet, "/tickets", map[string]string{
		"Cookie": sessionCookie + "=" + requesterSession.ID,
	})
	if requesterRec.Code != http.StatusOK {
		t.Fatalf("requester tickets status = %d, want 200", requesterRec.Code)
	}
	requesterBody := requesterRec.Body.String()
	if !strings.Contains(requesterBody, requesterTicket.Title) {
		t.Fatalf("requester list must render its own ticket, got: %s", requesterBody)
	}
	for _, absent := range []string{
		"<th>SLA</th>",
		`class="sla-state"`,
		`class="sla-dot at_risk"`,
		`class="sla-dot breached"`,
		`class="sla-dot met"`,
	} {
		if strings.Contains(requesterBody, absent) {
			t.Errorf("LEAK: requester list must not render SLA markup %q, got: %s", absent, requesterBody)
		}
	}
}

// TestTicketDetailQueueLinkCarriesValidatedListContext proves the detail's
// "← Queue" link returns to the source list with search, filters and order
// preserved on initial navigation (issue #265) and whole-detail HTMX swaps
// (issue #324). Both the Referer and explicit mutation context are untrusted:
// only the existing list path, host and query whitelist may reach the link.
func TestTicketDetailQueueLinkCarriesValidatedListContext(t *testing.T) {
	h := newHarness(t)
	tkt := h.seedTicket(t, "return context", nil)
	target := "/tickets/" + strconv.FormatInt(tkt.ID, 10)

	detailWithReferer := func(referer string) string {
		hdr := map[string]string{"Cookie": sessionCookie + "=" + h.adminSession.ID}
		if referer != "" {
			hdr["Referer"] = referer
		}
		rec := doRequest(h.mux, h.mw, http.MethodGet, target, hdr)
		if rec.Code != http.StatusOK {
			t.Fatalf("detail status = %d, want 200 (referer %q)", rec.Code, referer)
		}
		return rec.Body.String()
	}

	// The browser's same-origin Referer carries the whole filtered list URL;
	// every whitelisted parameter survives and unknown ones do not. The href is
	// read back through html.UnescapeString because html/template encodes the
	// query separators and the `+` in the attribute.
	queueHref := func(t *testing.T, body string) string {
		t.Helper()
		m := regexp.MustCompile(`<a href="([^"]*)">← Queue</a>`).FindStringSubmatch(body)
		if m == nil {
			t.Fatalf("detail must render the Queue link, got: %.500s", body)
		}
		return html.UnescapeString(m[1])
	}
	body := detailWithReferer("http://example.com/tickets?q=Prueba+UX&state=new&priority=low&category_id=2&user_id=3&sort=priority&page=2&evil=1")
	if got, want := queueHref(t, body), "/tickets?category_id=2&page=2&priority=low&q=Prueba+UX&sort=priority&state=new&user_id=3"; got != want {
		t.Errorf("Queue link = %q, want %q", got, want)
	}
	if strings.Contains(body, "evil=1") {
		t.Error("unknown parameter must not survive into the Queue link")
	}

	// A cross-origin Referer, a scheme-relative host, a foreign path, and an
	// absent Referer all fall back to the plain queue; none can smuggle a host
	// or scheme into the href.
	for _, tc := range []struct{ name, referer string }{
		{"cross-origin", "https://evil.example/tickets?q=x"},
		{"scheme-relative", "//evil.example/tickets?q=x"},
		{"foreign path", "http://example.com/users?q=x"},
		{"subpath", "http://example.com/tickets/12?q=x"},
		{"ordinary queue", "http://example.com/tickets"},
		{"no referer", ""},
	} {
		body := detailWithReferer(tc.referer)
		if got := queueHref(t, body); got != "/tickets" {
			t.Errorf("%s: Queue link = %q, want /tickets", tc.name, got)
		}
		if strings.Contains(body, "evil.example") {
			t.Errorf("%s: hostile host leaked into the Queue link", tc.name)
		}
	}

	// One inherited header on the detail root carries the validated origin to
	// every whole-detail action. Read it from each response so repeated requests
	// exercise the re-rendered context, not a test-only copy of the initial URL.
	const contextHeader = "X-TKT-Queue-Return"
	mutationContext := func(t *testing.T, body string) string {
		t.Helper()
		root := regexp.MustCompile(`<div\b[^>]*\bid="ticket-detail"[^>]*>`).FindString(body)
		attr := regexp.MustCompile(`hx-headers="([^"]*)"`).FindStringSubmatch(root)
		if attr == nil {
			t.Errorf("detail root must carry inherited queue context, got %q", root)
			return ""
		}
		var headers map[string]string
		if err := json.Unmarshal([]byte(html.UnescapeString(attr[1])), &headers); err != nil {
			t.Fatalf("detail hx-headers must be valid JSON: %v", err)
		}
		got := headers[contextHeader]
		if want := queueHref(t, body); got != want {
			t.Errorf("inherited queue context = %q, want Queue href %q", got, want)
		}
		return got
	}
	postDetail := func(t *testing.T, path string, form url.Values, context string, wantStatus int) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, target+path, strings.NewReader(form.Encode()))
		req.Header.Set("Cookie", sessionCookie+"="+h.adminSession.ID)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		// After opening a ticket, the browser refers to the DETAIL, not the queue.
		req.Header.Set("Referer", "http://example.com"+target)
		if context != "" {
			req.Header.Set(contextHeader, context)
		}
		rec := httptest.NewRecorder()
		h.mw.Wrap(h.mux).ServeHTTP(rec, req)
		if rec.Code != wantStatus {
			t.Fatalf("POST %s status = %d, want %d (body %.500s)", path, rec.Code, wantStatus, rec.Body.String())
		}
		return rec.Body.String()
	}

	for _, action := range []string{"priority", "assignee"} {
		t.Run(action+"-swap", func(t *testing.T) {
			const want = "/tickets?q=return+context&sort=priority&state=new"
			initial := detailWithReferer("http://example.com" + want)
			if got := queueHref(t, initial); got != want {
				t.Fatalf("initial Queue href = %q, want %q", got, want)
			}
			var swapped string
			if action == "priority" {
				swapped = postDetail(t, "/edit", url.Values{"priority": {"critical"}}, want, http.StatusOK)
			} else {
				swapped = postDetail(t, "/assign", url.Values{"user_id": {strconv.FormatInt(h.admin.ID, 10)}}, want, http.StatusOK)
			}
			if got := queueHref(t, swapped); got != want {
				t.Errorf("Queue href after %s swap = %q, want %q", action, got, want)
			}
			mutationContext(t, swapped)
			view, err := h.tickets.GetByID(t.Context(), *h.admin, tkt.ID)
			if err != nil {
				t.Fatal(err)
			}
			if action == "priority" && view.Ticket.Priority != domain.PriorityCritical {
				t.Errorf("priority mutation did not persist: %s", view.Ticket.Priority)
			}
			if action == "assignee" && (view.Ticket.UserID == nil || *view.Ticket.UserID != h.admin.ID) {
				t.Error("assignment mutation did not persist")
			}
		})
	}

	t.Run("repeated-whole-detail-swaps", func(t *testing.T) {
		const want = "/tickets?q=return+context&sort=priority"
		context := mutationContext(t, detailWithReferer("http://example.com"+want))
		for _, step := range []struct {
			path   string
			form   url.Values
			status int
		}{
			{"/edit", url.Values{"priority": {"low"}}, http.StatusOK},
			{"/assign", url.Values{"user_id": {""}}, http.StatusOK},
			{"/edit", url.Values{"title": {"return context renamed"}}, http.StatusOK},
			{"/edit", url.Values{"priority": {"not-a-priority"}}, http.StatusUnprocessableEntity},
			{"/transition", url.Values{"to": {"in_progress"}}, http.StatusOK},
		} {
			swapped := postDetail(t, step.path, step.form, context, step.status)
			if got := queueHref(t, swapped); got != want {
				t.Errorf("Queue href after %s (%d) = %q, want %q", step.path, step.status, got, want)
			}
			context = mutationContext(t, swapped)
		}
	})

	for _, tc := range []struct{ name, context, want string }{
		{"ordinary-queue", "/tickets", "/tickets"},
		{"absent-context", "", "/tickets"},
		{"cross-origin-context", "https://evil.example/tickets?q=x", "/tickets"},
		{"scheme-relative-context", "//evil.example/tickets?q=x", "/tickets"},
		{"foreign-path-context", "/users?q=x", "/tickets"},
		{"detail-path-context", target + "?q=x", "/tickets"},
		{"malformed-context", "%", "/tickets"},
		{"userinfo-context", "http://attacker@example.com/tickets?q=x", "/tickets"},
		{"same-origin-context", "http://example.com/tickets?q=return+context&evil=1", "/tickets?q=return+context"},
		{"whitelisted-context", "/tickets?q=Prueba+UX&state=new&priority=low&category_id=2&user_id=3&sort=priority&page=2&evil=1", "/tickets?category_id=2&page=2&priority=low&q=Prueba+UX&sort=priority&state=new&user_id=3"},
		{"invalid-filter-context", "/tickets?q=safe&state=bogus&priority=bogus&category_id=-1&user_id=bogus&sort=bogus&page=1&evil=1", "/tickets?q=safe"},
		{"quoted-search-context", "/tickets?q=%22%3E%3Cscript%3Ealert%281%29%3C%2Fscript%3E", "/tickets?q=%22%3E%3Cscript%3Ealert%281%29%3C%2Fscript%3E"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			swapped := postDetail(t, "/edit", url.Values{"priority": {"high"}}, tc.context, http.StatusOK)
			if got := queueHref(t, swapped); got != tc.want {
				t.Errorf("Queue href = %q, want %q", got, tc.want)
			}
			mutationContext(t, swapped)
			for _, forbidden := range []string{"evil.example", "evil=1", "<script>alert(1)</script>"} {
				if strings.Contains(swapped, forbidden) {
					t.Errorf("unvalidated context leaked into markup: %q", forbidden)
				}
			}
		})
	}
}

// TestSLARowCarriesTheWorstMilestoneState (issue #211) pins the decision that
// the list answers ONE question — is this ticket still standing — with the
// worst of the two milestone states. The milestone, its due instant and the
// time left live in the ticket's own panel, where there is room to name them,
// so the row carries no deadline and nothing in it can contradict the state.
func TestSLARowCarriesTheWorstMilestoneState(t *testing.T) {
	late := time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC)
	due := time.Date(2026, 8, 6, 10, 0, 0, 0, time.UTC)

	p := domain.SLAProjection{
		Frozen:        &domain.TicketSLA{},
		FirstResponse: domain.SLAMilestoneStatus{DueAt: due, AchievedAt: &late, State: domain.SLABreached},
		Resolve:       domain.SLAMilestoneStatus{DueAt: due.Add(4 * time.Hour), State: domain.SLAOnTrack},
		Overall:       domain.SLABreached,
	}
	row := slaRowFor(p)
	if row == nil {
		t.Fatalf("a frozen commitment must yield a row")
	}
	if row.State != domain.SLABreached {
		t.Errorf("the row must carry the worst milestone state (breached), got %q", row.State)
	}
	if slaRowFor(domain.SLAProjection{}) != nil {
		t.Errorf("a ticket with no frozen commitment must yield no row")
	}
}

// TestWorkflowChecklist_AttributionUsesTheCompletingActionAndEarliestTie pins
// the checklist attribution contract (issue #290): a done row is attributed by
// the event that actually COMPLETES that step type, not by the first event that
// merely bears its index, and only when several completing events tie does the
// earliest win. The fixture drives one step index (0, an assign_to_desk
// least_loaded step) to carry three events: an even-earlier wrong-action
// workflow_requester_form, an earlier retry workflow_assignment, and the
// automatic least_loaded assignment written at create. Pre-change attribution
// took the first row by occurrence order and so rendered the wrong-action event
// ("Ghost"); the completing-action rule must instead pick the earliest
// workflow_assignment ("Retry") over the later automatic one.
func TestWorkflowChecklist_AttributionUsesTheCompletingActionAndEarliestTie(t *testing.T) {
	h := newHarness(t)
	desk, err := h.desks.Create(t.Context(), *h.admin, "Network")
	if err != nil {
		t.Fatalf("create desk: %v", err)
	}
	h.staff(t, desk.ID)
	cat, err := h.categories.Create(t.Context(), "ChecklistAttribution")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.publishWorkflow(t, cat.ID, domain.WorkflowDefinition{
		{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: desk.ID, Strategy: domain.StrategyLeastLoaded}},
		personStep("Handle the ticket"),
	})
	tkt := h.seedTicket(t, "checklist attribution", func(in *application.CreateTicketInput) { in.CategoryID = cat.ID })

	// The create path already completed step index 0 automatically (the
	// least_loaded assignment) and moved the cursor to step 1, so its row is now
	// done. Inject two extra events on that SAME index, both earlier than the
	// automatic completion: a wrong-action form completion, then a retry
	// workflow_assignment.
	db := h.rawDB(t)
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO audit_events (ticket_id, actor, action, step_index, created_at) VALUES (?, 'Ghost', ?, 0, ?)`,
		tkt.ID, domain.ActionWorkflowRequesterForm, fixedNow.Add(-2*time.Hour).UTC().Format(time.RFC3339)); err != nil {
		t.Fatalf("insert wrong-action audit: %v", err)
	}
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO audit_events (ticket_id, actor, action, step_index, created_at) VALUES (?, 'Retry', ?, 0, ?)`,
		tkt.ID, domain.ActionWorkflowAssignment, fixedNow.Add(-time.Hour).UTC().Format(time.RFC3339)); err != nil {
		t.Fatalf("insert retry assignment audit: %v", err)
	}

	body := h.get(t, "/tickets/"+strconv.FormatInt(tkt.ID, 10), false).Body.String()
	if !strings.Contains(body, `class="workflow-checklist-count">1 of 2 done</span>`) {
		t.Errorf("the active run must still render exactly one row per step: %.900s", body)
	}
	if !strings.Contains(body, `class="workflow-checklist-meta">Retry · `) {
		t.Errorf("done row must attribute the earliest COMPLETING workflow_assignment: %.900s", body)
	}
	if strings.Contains(body, `class="workflow-checklist-meta">Ghost · `) {
		t.Errorf("a wrong-action event must never complete the step: %.900s", body)
	}
	if strings.Contains(body, `class="workflow-checklist-meta">Completed automatically · `) {
		t.Errorf("the earlier retry must win over the later automatic completion: %.900s", body)
	}
}
