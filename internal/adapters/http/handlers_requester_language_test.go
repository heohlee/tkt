package httpadapter

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// requesterTicketFixture seeds a role-user requester and a ticket they own in
// the harness's default Bugs category (which carries the harness's published
// manual workflow), returning the requester, their live session and the ticket.
func requesterTicketFixture(t *testing.T, h *harness) (*domain.User, *domain.Session, *domain.Ticket) {
	t.Helper()
	requester := seedUserRole(t, h.store, "Requester Rae", "rae@tkt.test", domain.RoleUser)
	tkt, err := h.tickets.Create(t.Context(), *requester, application.CreateTicketInput{
		Title: "Requester language probe", Description: "d", CategoryID: h.bugCategory.ID, Priority: domain.PriorityMedium,
	})
	if err != nil {
		t.Fatalf("seed requester ticket: %v", err)
	}
	return requester, seedSession(t, h.store, requester.ID), tkt
}

// TestRequesterStateLabelSingleSource covers issue #542 (superseding #334 S2):
// one state vocabulary for every role. The requester reads "New" for a new
// ticket in their list AND their detail, and "In Progress" once it is worked,
// exactly as staff do; the retired "Received" and "In progress" never render.
func TestRequesterStateLabelSingleSource(t *testing.T) {
	h := newHarness(t)
	_, sess, tkt := requesterTicketFixture(t, h)
	detailPath := "/tickets/" + strconv.FormatInt(tkt.ID, 10)
	cookie := map[string]string{"Cookie": sessionCookie + "=" + sess.ID}
	expect := func(label, path string, body string, want string) {
		t.Helper()
		if !strings.Contains(body, want) {
			t.Errorf("%s %s must contain %s: %.600s", label, path, want, body)
		}
		for _, gone := range []string{">Received</span>", ">In progress</span>"} {
			if strings.Contains(body, gone) {
				t.Errorf("%s %s must not use the retired label %s", label, path, gone)
			}
		}
	}
	for _, step := range []struct {
		move domain.State
		want string
	}{
		{"", `<span class="badge new">New</span>`},
		{domain.StateInProgress, `<span class="badge in_progress">In Progress</span>`},
	} {
		if step.move != "" {
			if _, err := h.tickets.Transition(t.Context(), *h.admin, tkt.ID, step.move, ""); err != nil {
				t.Fatalf("transition ticket: %v", err)
			}
		}
		for _, path := range []string{"/tickets", detailPath} {
			rec := doRequest(h.mux, h.mw, http.MethodGet, path, cookie)
			if rec.Code != http.StatusOK {
				t.Fatalf("requester %s status = %d, want 200", path, rec.Code)
			}
			expect("requester", path, rec.Body.String(), step.want)
		}
		expect("staff", detailPath, h.get(t, detailPath, false).Body.String(), step.want)
	}
}

// TestRequesterBackLinkNamesOwnList covers issue #334 S3: the requester's back
// link names their own list, while staff keep the team's Queue label.
func TestRequesterBackLinkNamesOwnList(t *testing.T) {
	h := newHarness(t)
	_, sess, tkt := requesterTicketFixture(t, h)
	detailPath := "/tickets/" + strconv.FormatInt(tkt.ID, 10)

	requester := doRequest(h.mux, h.mw, http.MethodGet, detailPath, map[string]string{"Cookie": sessionCookie + "=" + sess.ID})
	if requester.Code != http.StatusOK {
		t.Fatalf("requester detail status = %d, want 200", requester.Code)
	}
	if !strings.Contains(requester.Body.String(), `>← My tickets</a>`) {
		t.Errorf("requester detail back link must name their own list: %.600s", requester.Body.String())
	}
	if strings.Contains(requester.Body.String(), `>← Queue</a>`) {
		t.Errorf("requester detail must not use the team's Queue label: %.600s", requester.Body.String())
	}

	staff := h.get(t, detailPath, false)
	if staff.Code != http.StatusOK {
		t.Fatalf("staff detail status = %d, want 200", staff.Code)
	}
	if !strings.Contains(staff.Body.String(), `>← Queue</a>`) {
		t.Errorf("staff detail must keep the Queue back link: %.600s", staff.Body.String())
	}
	if strings.Contains(staff.Body.String(), `>← My tickets</a>`) {
		t.Errorf("staff detail must not use the requester back link: %.600s", staff.Body.String())
	}
}
