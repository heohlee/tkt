package httpadapter

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/heohlee/tkt/internal/domain"
)

func TestAmendment3_CategoryIndexUsesAccessibleResponsiveTree(t *testing.T) {
	h := newHarness(t)
	category, err := h.categories.Create(t.Context(), "Long category name for a narrow layout")
	if err != nil {
		t.Fatal(err)
	}

	rec := h.get(t, "/categories", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /categories = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`data-catalog-id="` + strconv.FormatInt(category.ID, 10) + `" data-level="category"`,
		`href="/categories/` + strconv.FormatInt(category.ID, 10) + `/workflow">`,
		`/categories/` + strconv.FormatInt(category.ID, 10) + `/delete`, `category-menu-button`, `>Delete category</button>`, `Actions for ` + category.Name,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("category index missing %q", want)
		}
	}
}

func TestAmendment3_PinnedClaimUsesEligibleSidebarControl(t *testing.T) {
	h := newHarness(t)
	desk, err := h.desks.Create(t.Context(), *h.admin, "Network")
	if err != nil {
		t.Fatal(err)
	}
	ticket := seedClaimCategory(t, h, desk.ID, domain.StrategyClaim)
	h.staff(t, desk.ID)

	body := h.get(t, "/tickets/"+strconv.FormatInt(ticket.ID, 10), false).Body.String()
	for _, want := range []string{"Desk", "Network", "Assignee", ">Claim</button>", "/workflow/steps/1/complete"} {
		if !strings.Contains(body, want) {
			t.Errorf("eligible claim sidebar missing %q", want)
		}
	}
	if strings.Contains(body, "Current task") || strings.Contains(body, `id="current-task-title"`) {
		t.Errorf("claim must not render the old current-task card: %.500s", body)
	}
	for _, want := range []string{
		`id="workflow-pending"`,
		// Issue #438 (S7): the eligible member's claim is actionable, so the
		// Steps card carries the action state the acting viewer's card has.
		`class="timeline-entry workflow-pending workflow-pending-action"`,
		"A member of Network takes it",
		"Network has been asked to take it",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("claim step checklist missing %q: %.600s", want, body)
		}
	}

	nonmember := h.createUser(t, "Nonmember", "nonmember-amendment3@tkt.test", "s3cret-pass-12")
	session := h.sessionFor(t, nonmember.ID)
	req := httptest.NewRequest(http.MethodGet, "/tickets/"+strconv.FormatInt(ticket.ID, 10), nil)
	req.Header.Set("Cookie", sessionCookie+"="+session)
	rec := httptest.NewRecorder()
	h.mw.Wrap(h.mux).ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("nonmember claim read = %d, want scope denial", rec.Code)
	}
}

// GET /desks is the desks screen again (issue #484, S15) instead of a redirect
// to the unified catalog; an unknown desk_id in the query is ignored.
func TestAmendment3_DesksPageRendersForAnyQuery(t *testing.T) {
	h := newHarness(t)
	for _, target := range []string{"/desks", "/desks?desk_id=999999"} {
		t.Run(target, func(t *testing.T) {
			rec := h.get(t, target, false)
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `<h1 class="command-title">Desks</h1>`) {
				t.Fatalf("GET %s = %d, want the desks screen", target, rec.Code)
			}
		})
	}
}
