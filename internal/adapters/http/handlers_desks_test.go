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

func TestDeskHandlersCreateListAndManageMembership(t *testing.T) {
	h := newHarness(t)
	desks := application.NewDeskService(h.store.DeskStore(), h.store.UserStore(), h.clock)
	mux := http.NewServeMux()
	NewDeskHandlers(desks, h.renderer).Register(mux)

	createdDesk, err := desks.Create(context.Background(), *h.admin, "Support")
	if err != nil {
		t.Fatalf("create desk through service: %v", err)
	}
	// GET /desks is its own screen again (issue #484); handlers_desks_page_test.go
	// covers it. A no-script membership change returns to the desks page,
	// where the desk drawer lives.

	agent := seedUserRole(t, h.store, "Agent", "agent@tkt.test", domain.RoleAgent)
	deskList, err := desks.List(context.Background(), *h.admin)
	if err != nil || len(deskList) != 2 {
		t.Fatalf("list stored desks = %+v, %v", deskList, err)
	}
	var desk *domain.Desk
	for i := range deskList {
		if deskList[i].ID == createdDesk.ID {
			desk = &deskList[i]
			break
		}
	}
	if desk == nil {
		t.Fatalf("created Support desk missing from %+v", deskList)
	}
	member := httptest.NewRecorder()
	mux.ServeHTTP(member, deskRequest(http.MethodPost, "/desks/"+itoa(desk.ID)+"/members", url.Values{"user_id": {itoa(agent.ID)}}, *h.admin))
	wantRedirect(t, member, http.StatusSeeOther, "/desks")
	members, err := desks.ListMembers(context.Background(), *h.admin, desk.ID)
	if err != nil || len(members) != 1 || members[0].ID != agent.ID {
		t.Fatalf("stored membership = %+v, %v", members, err)
	}
}

func TestDeskHandlersHTMXMembershipRendersDrawer(t *testing.T) {
	h := newHarness(t)
	desks := application.NewDeskService(h.store.DeskStore(), h.store.UserStore(), h.clock)
	mux := http.NewServeMux()
	NewDeskHandlers(desks, h.renderer).Register(mux)

	desk, err := desks.Create(context.Background(), *h.admin, "Support")
	if err != nil {
		t.Fatal(err)
	}
	agent := seedUserRole(t, h.store, "Agent", "agent@tkt.test", domain.RoleAgent)
	contextValues := url.Values{"view": {"structure"}, "department_id": {"unassigned"}, "desk_id": {itoa(desk.ID)}}

	add := deskRequest(http.MethodPost, "/desks/"+itoa(desk.ID)+"/members", url.Values{
		"user_id":       {itoa(agent.ID)},
		"view":          {"structure"},
		"department_id": {"unassigned"},
		"desk_id":       {itoa(desk.ID)},
	}, *h.admin)
	add.Header.Set("HX-Request", "true")
	addRec := httptest.NewRecorder()
	mux.ServeHTTP(addRec, add)
	if addRec.Code != http.StatusOK || addRec.Header().Get("HX-Retarget") != "#category-drawer-host" || addRec.Header().Get("HX-Reswap") != "outerHTML" {
		t.Fatalf("HTMX add response = %d/%q/%q", addRec.Code, addRec.Header().Get("HX-Retarget"), addRec.Header().Get("HX-Reswap"))
	}
	if addRec.Header().Get("Location") != "" || !strings.Contains(addRec.Body.String(), agent.Name) {
		t.Fatalf("HTMX add response did not keep drawer context: location=%q body=%s", addRec.Header().Get("Location"), addRec.Body.String())
	}

	remove := deskRequest(http.MethodPost, "/desks/"+itoa(desk.ID)+"/members/"+itoa(agent.ID)+"/delete", contextValues, *h.admin)
	remove.Header.Set("HX-Request", "true")
	removeRec := httptest.NewRecorder()
	mux.ServeHTTP(removeRec, remove)
	if removeRec.Code != http.StatusOK || removeRec.Header().Get("HX-Retarget") != "#category-drawer-host" || removeRec.Header().Get("HX-Reswap") != "outerHTML" {
		t.Fatalf("HTMX remove response = %d/%q/%q", removeRec.Code, removeRec.Header().Get("HX-Retarget"), removeRec.Header().Get("HX-Reswap"))
	}
	memberList := removeRec.Body.String()
	if start := strings.Index(memberList, `<ul class="desk-member-list">`); start >= 0 {
		memberList = memberList[start:]
		if end := strings.Index(memberList, `</ul>`); end >= 0 {
			memberList = memberList[:end]
		}
	}
	if removeRec.Header().Get("Location") != "" || strings.Contains(memberList, agent.Name) {
		t.Fatalf("HTMX remove response did not refresh members: location=%q member list=%s", removeRec.Header().Get("Location"), memberList)
	}
}

func TestDeskHandlersDenyAgentBeforeRenderingData(t *testing.T) {
	h := newHarness(t)
	desks := application.NewDeskService(h.store.DeskStore(), h.store.UserStore(), h.clock)
	mux := http.NewServeMux()
	NewDeskHandlers(desks, h.renderer).Register(mux)

	agent := seedUserRole(t, h.store, "Agent", "agent@tkt.test", domain.RoleAgent)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, deskRequest(http.MethodGet, "/desks", nil, *agent))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("agent GET /desks = %d, want 403", rec.Code)
	}
}

func TestTicketAssignmentRejectsForgedDeskTarget(t *testing.T) {
	h := newHarness(t)
	desks := application.NewDeskService(h.store.DeskStore(), h.store.UserStore(), h.clock)
	desk, err := desks.Create(context.Background(), *h.admin, "Support")
	if err != nil {
		t.Fatal(err)
	}
	ticket := h.seedTicket(t, "Desk target must not assign", nil)

	rec := h.postForm(t, "/tickets/"+itoa(ticket.ID)+"/assign", url.Values{"desk_id": {itoa(desk.ID)}}, false)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("forged desk assignment status = %d, want 422", rec.Code)
	}
	stored, err := h.store.TicketStore().GetByID(context.Background(), ticket.ID, application.TicketQuery{Scope: application.ScopeAll})
	if err != nil {
		t.Fatal(err)
	}
	if stored.UserID != nil {
		t.Fatalf("desk assignment must not assign a person, got user %d", *stored.UserID)
	}
}

func deskRequest(method, target string, values url.Values, actor domain.User) *http.Request {
	var body *strings.Reader
	if values == nil {
		body = strings.NewReader("")
	} else {
		body = strings.NewReader(values.Encode())
	}
	req := httptest.NewRequest(method, target, body)
	if values != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return req.WithContext(context.WithValue(req.Context(), ctxKeyUser{}, &actor))
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }

// TestDeskDrawerExplainsWhoCanBeAMember (T7, S8): a new account still has the
// user role, and a user-role account can never join a desk — the save path
// refuses it with error.desk_members_role. So the drawer offers ONLY the
// accounts that can be members and states, in the same place, how to fix the
// one that is missing: change the role in Users. New users keep their role; this
// screen never changes it.
func TestDeskDrawerExplainsWhoCanBeAMember(t *testing.T) {
	h := newHarness(t)
	desk, err := h.desks.Create(t.Context(), *h.admin, "Facilities")
	if err != nil {
		t.Fatalf("create desk: %v", err)
	}
	requestingOnly := seedUserRole(t, h.store, "Rita Requester", "rita@tkt.test", domain.RoleUser)
	agent := seedUserRole(t, h.store, "Ana Agent", "ana@tkt.test", domain.RoleAgent)

	rec := h.get(t, "/desks/"+itoa(desk.ID)+"/edit", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("desk drawer status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()

	// The rule and the way to fix it, with the link that reaches the screen.
	want := `Only agents and admins can join a desk. Change the role in <a href="/users">Users</a>.`
	if !strings.Contains(body, want) {
		t.Errorf("the member section must state who can join and where to fix it, missing %q in: %.3000s", want, body)
	}

	// The picker offers the agent and never the user-role account.
	selectBody := body
	if start := strings.Index(selectBody, `id="desk-member"`); start >= 0 {
		selectBody = selectBody[start:]
		if end := strings.Index(selectBody, `</select>`); end >= 0 {
			selectBody = selectBody[:end]
		}
	}
	if !strings.Contains(selectBody, agent.Name) {
		t.Errorf("the member picker must offer the agent, got: %.600s", selectBody)
	}
	if strings.Contains(selectBody, requestingOnly.Name) {
		t.Errorf("the member picker must not offer a user-role account, got: %.600s", selectBody)
	}

	// The role is never changed for the administrator.
	stored, err := h.store.UserStore().GetByID(t.Context(), requestingOnly.ID)
	if err != nil {
		t.Fatalf("read user: %v", err)
	}
	if stored.Role != domain.RoleUser {
		t.Errorf("opening the desk drawer changed a user role to %q, want %q", stored.Role, domain.RoleUser)
	}
}
