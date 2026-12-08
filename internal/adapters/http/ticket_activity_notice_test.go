package httpadapter

import (
	"context"
	"errors"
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
	answer := pollActivity(t, h, carol, carolMark)
	wantNotice(t, answer, tkt.ID, true, "a public comment by staff")
	// The answer names the mark it was computed for, so the page can drop it
	// when the slot it lands on was re-rendered meanwhile.
	echo := fmt.Sprintf(`<div class="activity-notice" data-activity-ticket="%d" data-activity-audit="%s" data-activity-comment="%s">`, tkt.ID, carolMark.Get("activity_audit"), carolMark.Get("activity_comment"))
	if !strings.Contains(answer, echo) {
		t.Fatalf("the notice does not carry the mark it answers (%s): %s", echo, answer)
	}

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

// The ticket page shows a resolution that left a closing note as the note's
// entry alone (application.WithoutNotedResolutions), the only audit event the
// timeline hides from any reader. That hidden automatic transition must not
// announce itself: the agent who resolved with a note is told nothing, while
// the requester is told about the note they have not seen.
func TestTicketActivityNoticeSkipsTheResolutionItsClosingNoteShows(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	requester := seedUserRole(t, h.store, "Carol", "carol@activity.test", domain.RoleUser)
	cat, err := h.categories.Create(ctx, "Resolving workflow")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.saveWorkflow(t, cat.ID, domain.WorkflowDefinition{personStep("Handle the ticket")}, domain.OnFinishResolve)
	tkt, err := h.tickets.Create(ctx, *requester, application.CreateTicketInput{
		Title: "ERP down", Description: "since 9", CategoryID: cat.ID, Priority: domain.PriorityMedium,
	})
	if err != nil {
		t.Fatalf("create ticket as requester: %v", err)
	}
	h.assignTicket(t, tkt.ID, h.admin.ID)
	path := ticketPath(tkt.ID)
	carol := h.sessionFor(t, requester.ID)
	staffMark := activityMark(t, h.get(t, path, false))
	carolMark := activityMark(t, h.getAs(t, path, carol))

	if rec := h.postForm(t, path+"/workflow/steps/1/complete", url.Values{"closing_note": {"Restarted the ERP service."}}, true); rec.Code != http.StatusOK {
		t.Fatalf("resolving step = %d: %.400s", rec.Code, rec.Body.String())
	}
	wantNotice(t, pollActivity(t, h, h.adminSession.ID, staffMark), tkt.ID, false, "the resolver's own note and the resolution it stands for")
	wantNotice(t, pollActivity(t, h, carol, carolMark), tkt.ID, true, "the closing note, requester")
}

// A bell poll whose activity lookup fails still answers the unread count: the
// notice is a hint, and losing it must not stop the badge from updating.
func TestTicketActivityLookupFailureKeepsTheBellCount(t *testing.T) {
	h := newHarness(t)
	_, session := assignedNotificationFixture(t, h)
	mux := http.NewServeMux()
	failing := failingActivityStore{TicketStore: h.store.TicketStore()}
	NewNotificationHandlers(h.store.NotificationStore(), failing, h.store.UserStore(), h.renderer, h.clock).Register(mux)
	req := httptest.NewRequest(http.MethodGet, "/notifications/count?activity_ticket=1&activity_audit=0&activity_comment=0", nil)
	req.Header.Set("Cookie", sessionCookie+"="+session)
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	h.mw.Wrap(mux).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `<span class="bell-badge" aria-hidden="true">1</span>`) {
		t.Fatalf("bell poll with a failing activity lookup = %d: %s", rec.Code, rec.Body.String())
	}
	wantNotice(t, rec.Body.String(), 1, false, "a failing activity lookup")
}

// failingActivityStore is the operational-failure seam of the activity lookup:
// every other ticket read is the real store's.
type failingActivityStore struct{ application.TicketStore }

func (failingActivityStore) ActivitySince(context.Context, int64, application.TicketQuery, application.VisitMark, int64, bool) (bool, error) {
	return false, errors.New("activity lookup down")
}

var hxTriggerPattern = regexp.MustCompile(`hx-trigger="([^"]*)"`)

// The signal rides the bell's existing poll: the detail adds no polling loop
// of its own, and its slot renders empty, so a page without scripts shows
// nothing.
func TestTicketActivityNoticeAddsNoPollingLoop(t *testing.T) {
	h := newHarness(t)
	tkt := h.seedTicket(t, "printer jams", nil)
	body := h.get(t, fmt.Sprintf("/tickets/%d", tkt.ID), false).Body.String()
	var polling []string
	for _, m := range hxTriggerPattern.FindAllStringSubmatch(body, -1) {
		if strings.Contains(m[1], "every ") {
			polling = append(polling, m[1])
		}
	}
	if len(polling) != 1 || !strings.Contains(polling[0], "notifications:changed") {
		t.Fatalf("the detail page polls with %q, want only the bell's trigger", polling)
	}
	m := activityMarkPattern.FindStringIndex(body)
	if m == nil {
		t.Fatalf("no activity notice slot: %.400s", body)
	}
	if rest := body[m[1]:]; !strings.HasPrefix(rest, "></div>") {
		t.Fatalf("the slot is not empty on render: %.120s", rest)
	}
}

var noticeUnderHeaderPattern = regexp.MustCompile(`<div class="cards">\s*<div class="conversation">\s*<div id="activity-notice" role="status"[^>]*></div>\s*<div class="card">\s*<h2>Description</h2>`)

// The slot sits directly under the ticket header, first in the main column
// above Description, so the notice shows without scrolling: the same place for
// the administrator, the assignee reading Activity oldest first, a desk
// teammate and the requester.
func TestTicketActivityNoticeSlotSitsUnderTheHeader(t *testing.T) {
	d := newDeskHTTP(t)
	if err := d.h.store.TimelineOrderPreferences().SetTimelineOrder(t.Context(), d.people["assignee"].ID, application.TimelineOrderOldest); err != nil {
		t.Fatalf("assignee reads oldest first: %v", err)
	}
	for _, kind := range []string{"admin", "assignee", "teammate", "requester"} {
		rec := d.get(t, kind, d.path(""))
		activityMark(t, rec)
		body := rec.Body.String()
		if !noticeUnderHeaderPattern.MatchString(body) {
			t.Errorf("%s: the notice slot is not first in the main column, above Description: %.300s", kind, between(t, body, `<div class="cards">`, `<h2>`))
		}
		if n := strings.Count(body, `id="activity-notice"`); n != 1 {
			t.Errorf("%s: %d notice slots, want 1", kind, n)
		}
	}
}
