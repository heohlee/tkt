package httpadapter

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// The open ticket's "New activity · Refresh" notice (issue #545, S5). The
// detail renders the newest audit event and comment it shows; the detail script
// adds that mark to the bell's own poll, and the count answer carries the
// notice out of band only when something the reader may see changed since,
// made by somebody else. These cases drive the poll exactly as the browser
// sends it, through the real routes, services and store.

var activityMarkPattern = regexp.MustCompile(`id="activity-notice" role="status" data-activity-ticket="(\d+)" data-activity-audit="(\d+)" data-activity-comment="(\d+)"`)

// activityMark reads the mark one render of the detail carries, as the query
// the bell's poll sends.
func activityMark(t *testing.T, rec *httptest.ResponseRecorder) url.Values {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("detail status = %d: %.300s", rec.Code, rec.Body.String())
	}
	m := activityMarkPattern.FindStringSubmatch(rec.Body.String())
	if m == nil {
		t.Fatalf("the detail renders no activity notice slot: %.400s", rec.Body.String())
	}
	return url.Values{"activity_ticket": {m[1]}, "activity_audit": {m[2]}, "activity_comment": {m[3]}}
}

// pollActivity sends the bell's poll with the page's mark as the given session.
func pollActivity(t *testing.T, h *harness, session string, mark url.Values) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/notifications/count?"+mark.Encode(), nil)
	req.Header.Set("Cookie", sessionCookie+"="+session)
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	h.mw.Wrap(h.mux).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("bell poll status = %d: %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func wantNotice(t *testing.T, body string, ticketID int64, want bool, why string) {
	t.Helper()
	got := strings.Contains(body, `<div id="activity-notice" hx-swap-oob="innerHTML">`)
	if got != want {
		t.Fatalf("%s: notice = %v, want %v: %s", why, got, want, body)
	}
	if !want {
		if strings.Contains(body, "New activity") {
			t.Fatalf("%s: the poll names activity without the notice: %s", why, body)
		}
		return
	}
	for _, part := range []string{`<b>New activity</b>`, fmt.Sprintf(`hx-get="/tickets/%d"`, ticketID), `hx-target="#ticket-detail"`, `hx-swap="outerHTML"`, `>Refresh</button>`} {
		if !strings.Contains(body, part) {
			t.Errorf("%s: the notice lacks %q: %s", why, part, body)
		}
	}
}

// A requester is told about what they can see and never about an internal
// comment or their own reply; staff are told about the internal comment.
func TestTicketActivityNoticeFollowsWhatTheReaderMaySee(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	requester := seedUserRole(t, h.store, "Carol", "carol@activity.test", domain.RoleUser)
	other := seedUserRole(t, h.store, "Ada", "ada@activity.test", domain.RoleAdmin)
	tkt, err := h.tickets.Create(ctx, *requester, application.CreateTicketInput{
		Title: "VPN drops", Description: "every morning", CategoryID: h.bugCategory.ID, Priority: domain.PriorityMedium,
	})
	if err != nil {
		t.Fatalf("create ticket as requester: %v", err)
	}
	path := fmt.Sprintf("/tickets/%d", tkt.ID)
	carol := h.sessionFor(t, requester.ID)

	carolMark := activityMark(t, h.getAs(t, path, carol))
	staffMark := activityMark(t, h.get(t, path, false))
	wantNotice(t, pollActivity(t, h, carol, carolMark), tkt.ID, false, "nothing changed")

	if _, err := h.comments.Add(ctx, *other, tkt.ID, "staff only", "internal"); err != nil {
		t.Fatalf("add internal comment: %v", err)
	}
	wantNotice(t, pollActivity(t, h, carol, carolMark), tkt.ID, false, "an internal comment, requester")
	wantNotice(t, pollActivity(t, h, h.adminSession.ID, staffMark), tkt.ID, true, "an internal comment, staff")
	// The requester's own page never carries the internal comment's id either.
	if again := activityMark(t, h.getAs(t, path, carol)); again.Get("activity_comment") != carolMark.Get("activity_comment") {
		t.Fatalf("the requester's mark moved with an internal comment: %v -> %v", carolMark, again)
	}

	if _, err := h.comments.Add(ctx, *requester, tkt.ID, "my own reply", "public"); err != nil {
		t.Fatalf("add requester comment: %v", err)
	}
	wantNotice(t, pollActivity(t, h, carol, carolMark), tkt.ID, false, "the requester's own reply")

	if _, err := h.comments.Add(ctx, *other, tkt.ID, "looking into it", "public"); err != nil {
		t.Fatalf("add public comment: %v", err)
	}
	wantNotice(t, pollActivity(t, h, carol, carolMark), tkt.ID, true, "a public comment by staff")

	// Refresh renders a fresh mark, which ends the notice.
	carolMark = activityMark(t, h.getAs(t, path, carol))
	wantNotice(t, pollActivity(t, h, carol, carolMark), tkt.ID, false, "after a refresh")

	// An assignment is an audit event the requester reads on the timeline.
	if _, err := h.tickets.Assign(ctx, *other, tkt.ID, &other.ID, ""); err != nil {
		t.Fatalf("assign: %v", err)
	}
	wantNotice(t, pollActivity(t, h, carol, carolMark), tkt.ID, true, "an assignment by staff")
}

// The viewer's own actions never raise the notice, even against a mark taken
// before them (another tab of the same reader), and a malformed or absent mark
// leaves the bell's answer as it always was.
func TestTicketActivityNoticeIgnoresTheViewersOwnActions(t *testing.T) {
	h := newHarness(t)
	tkt := h.seedTicket(t, "printer jams", nil)
	path := fmt.Sprintf("/tickets/%d", tkt.ID)
	mark := activityMark(t, h.get(t, path, false))

	if rec := h.postForm(t, path+"/edit", url.Values{"priority": {"high"}}, true); rec.Code != http.StatusOK {
		t.Fatalf("own priority change: status = %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := h.comments.Add(context.Background(), *h.admin, tkt.ID, "note to self", "internal"); err != nil {
		t.Fatalf("own comment: %v", err)
	}
	wantNotice(t, pollActivity(t, h, h.adminSession.ID, mark), tkt.ID, false, "the viewer's own changes")

	bad := url.Values{"activity_ticket": {mark.Get("activity_ticket")}, "activity_audit": {"x"}, "activity_comment": {"0"}}
	wantNotice(t, pollActivity(t, h, h.adminSession.ID, bad), tkt.ID, false, "a malformed mark")
	plain := pollActivity(t, h, h.adminSession.ID, url.Values{})
	if strings.Contains(plain, "activity-notice") {
		t.Fatalf("a poll without a mark answered a notice: %s", plain)
	}
}

// A reader who lost access to the ticket, and one who never had it, learn
// nothing from the poll, whatever mark they send.
func TestTicketActivityNoticeSaysNothingWithoutAccess(t *testing.T) {
	h := newHarness(t)
	agent := seedUserRole(t, h.store, "Ana", "ana@activity.test", domain.RoleAgent)
	stranger := seedUserRole(t, h.store, "Sam", "sam@activity.test", domain.RoleUser)
	other := seedUserRole(t, h.store, "Ada", "ada@activity.test", domain.RoleAgent)
	tkt := h.seedTicket(t, "login page down", nil)
	h.assignTicket(t, tkt.ID, agent.ID)
	path := fmt.Sprintf("/tickets/%d", tkt.ID)
	ana := h.sessionFor(t, agent.ID)
	mark := activityMark(t, h.getAs(t, path, ana))

	if _, err := h.tickets.Assign(context.Background(), *h.admin, tkt.ID, &other.ID, "Ada takes it"); err != nil {
		t.Fatalf("reassign: %v", err)
	}
	if _, err := h.comments.Add(context.Background(), *h.admin, tkt.ID, "moved on", "public"); err != nil {
		t.Fatalf("add comment: %v", err)
	}
	if rec := h.getAs(t, path, ana); rec.Code != http.StatusNotFound {
		t.Fatalf("the former assignee still opens the ticket: status = %d", rec.Code)
	}
	wantNotice(t, pollActivity(t, h, ana, mark), tkt.ID, false, "a reader who lost access")
	zero := url.Values{"activity_ticket": {mark.Get("activity_ticket")}, "activity_audit": {"0"}, "activity_comment": {"0"}}
	wantNotice(t, pollActivity(t, h, h.sessionFor(t, stranger.ID), zero), tkt.ID, false, "a requester of another ticket")
}

// The signal rides the bell's existing poll: the detail adds no polling loop
// of its own, and its slot renders empty, so a page without scripts shows
// nothing.
func TestTicketActivityNoticeAddsNoPollingLoop(t *testing.T) {
	h := newHarness(t)
	tkt := h.seedTicket(t, "printer jams", nil)
	body := h.get(t, fmt.Sprintf("/tickets/%d", tkt.ID), false).Body.String()
	if n := strings.Count(body, "every "); n != 1 {
		t.Fatalf("the detail page has %d polling triggers, want only the bell's", n)
	}
	m := activityMarkPattern.FindStringIndex(body)
	if m == nil {
		t.Fatalf("no activity notice slot: %.400s", body)
	}
	if rest := body[m[1]:]; !strings.HasPrefix(rest, "></div>") {
		t.Fatalf("the slot is not empty on render: %.120s", rest)
	}
}
