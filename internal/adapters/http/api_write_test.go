package httpadapter

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

func apiWriteObject(t *testing.T, w *httptest.ResponseRecorder, status int) map[string]any {
	t.Helper()
	if w.Code != status || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("response = %d %v %s", w.Code, w.Header(), w.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// assertAPIProblemDetail pins one problem kind AND the detail the reference
// documents for it, so a refusal cannot drift to another sentence or status
// while its kind stays right.
func assertAPIProblemDetail(t *testing.T, w *httptest.ResponseRecorder, kind apiProblemKind, path, detail string) {
	t.Helper()
	assertAPIProblem(t, w, kind, path)
	var p apiProblem
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Detail != detail {
		t.Fatalf("detail = %q, want %q", p.Detail, detail)
	}
}

func apiWriteKey(t *testing.T, f *apiFixture, user *domain.User, scopes ...string) (*domain.APIKey, string) {
	t.Helper()
	key, token, err := f.svc.CreateAPIKey(t.Context(), *f.root, application.CreateAPIKeyInput{ServiceUserID: user.ID, Name: "Write", Scopes: scopes})
	if err != nil {
		t.Fatal(err)
	}
	return key, token
}

// AuditStore does not expose api_key_id; inspect that fact through rawDB.
func apiAuditKey(t *testing.T, f *apiFixture, ticketID, keyID, actorID int64) {
	t.Helper()
	db := f.h.rawDB(t)
	got, valid := scanOneNullableInt(t, db, "SELECT api_key_id FROM audit_events WHERE ticket_id = ? ORDER BY id DESC LIMIT 1", ticketID)
	actor, actorValid := scanOneNullableInt(t, db, "SELECT actor_user_id FROM audit_events WHERE ticket_id = ? ORDER BY id DESC LIMIT 1", ticketID)
	if !valid || got != keyID || !actorValid || actor != actorID {
		t.Fatalf("audit key/actor = %d/%d (valid %v/%v), want %d/%d", got, actor, valid, actorValid, keyID, actorID)
	}
}

func TestAPIWriteCreateAndWorkflow(t *testing.T) {
	f := newAPIFixture(t)
	key, token := apiWriteKey(t, f, f.user, "tickets:write", "tickets:read")
	f.h.saveWorkflow(t, f.h.bugCategory.ID, domain.WorkflowDefinition{
		{Type: domain.StepForm, Form: &domain.FormStep{
			Actor: domain.FormActorRequester, Instructions: "Tell us which machine",
			Fields: []domain.FormField{{Key: "host", Label: "Host", Kind: domain.FieldShortText, Required: true}},
		}},
		{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorRequester, Instructions: "Bring it to the desk"}},
	}, domain.OnFinishResolve)
	body := fmt.Sprintf(`{"category_id":%d,"title":"API created","description":"Details","priority":"medium"}`, f.h.bugCategory.ID)
	w := f.request("POST", "/api/v1/tickets", "Bearer "+token, body, "application/json")
	out := apiWriteObject(t, w, 201)
	id := int64(out["id"].(float64))
	path := fmt.Sprintf("/api/v1/tickets/%d", id)
	if w.Header().Get("Location") != path || out["assignee"] != nil || out["requester"].(map[string]any)["id"] != float64(f.user.ID) {
		t.Fatalf("created = %#v, location %q", out, w.Header().Get("Location"))
	}
	apiAuditKey(t, f, id, key.ID, f.user.ID)
	if _, present := out["description"]; present {
		t.Fatal("create returned detail instead of summary")
	}
	detail := apiObject(t, f.request("GET", path, "Bearer "+token, "", ""))
	assertAPIWorkflow(t, detail, `{
		"current_position": 1,
		"on_finish": "resolve",
		"pending_step": {
			"position": 1,
			"actor": "requester",
			"instructions": "Tell us which machine",
			"fields": [{"name": "host", "label": "Host", "type": "short_text", "required": true, "options": []}]
		}
	}`)
	complete := path + "/workflow/steps/1/complete"
	before := f.domainCounts(t)
	for _, bad := range []string{`{"answers":[{"position":0,"values":["a","b"]}]}`, `{"answers":[{"position":0,"values":["a"]},{"position":0,"values":["b"]}]}`, `{"answers":[{"position":2,"values":["a"]}]}`, `{"answers":[]}`, `{"answers":[{"position":-1,"values":["a"]}]}`} {
		assertAPIProblem(t, f.request("POST", complete, "Bearer "+token, bad, "application/json"), problemValidation, complete)
		if f.domainCounts(t) != before {
			t.Fatal("invalid answers wrote data")
		}
	}
	out = apiObject(t, f.request("POST", complete, "Bearer "+token, `{"answers":[{"position":0,"values":["host01"]}]}`, "application/json"))
	assertAPIWorkflow(t, out, `{
		"current_position": 2,
		"on_finish": "resolve",
		"pending_step": {
			"position": 2,
			"actor": "requester",
			"instructions": "Bring it to the desk",
			"fields": []
		}
	}`)
	if out["assignee"] != nil {
		t.Fatalf("advanced = %#v", out)
	}
	// The form completion is attributed to the person and the key that made it.
	apiAuditKey(t, f, id, key.ID, f.user.ID)
	// The second step asks only for its instructions: no answers complete it, and
	// the version's on-finish setting then applies to the ticket.
	done := apiObject(t, f.request("POST", path+"/workflow/steps/2/complete", "Bearer "+token, `{}`, "application/json"))
	if done["state"] != "resolved" {
		t.Fatalf("on_finish should resolve the ticket: %#v", done)
	}
	assertAPIWorkflow(t, done, `{"current_position": 3, "on_finish": "resolve", "pending_step": null}`)
	before = f.domainCounts(t)
	w = f.request("POST", complete, "Bearer "+token, `{"answers":[{"position":0,"values":["host01"]}]}`, "application/json")
	assertAPIProblem(t, w, problemRejected, complete)
	if !strings.Contains(w.Body.String(), "workflow position conflict") || f.domainCounts(t) != before {
		t.Fatalf("stale completion = %s", w.Body.String())
	}
}

// TestAPIWriteCompleteInstructionsOnlyStep proves a person step that asks only
// for its instructions is completed with no answers at all, and that answers
// sent where there are no fields are refused before anything is written.
func TestAPIWriteCompleteInstructionsOnlyStep(t *testing.T) {
	f := newAPIFixture(t)
	_, token := apiWriteKey(t, f, f.user, "tickets:write", "tickets:read")
	f.h.saveWorkflow(t, f.h.bugCategory.ID, domain.WorkflowDefinition{{
		Type: domain.StepForm,
		Form: &domain.FormStep{Actor: domain.FormActorRequester, Instructions: "Drop the laptop at the front desk"},
	}}, domain.OnFinishResolve)
	body := fmt.Sprintf(`{"category_id":%d,"title":"Laptop return","priority":"medium"}`, f.h.bugCategory.ID)
	out := apiWriteObject(t, f.request("POST", "/api/v1/tickets", "Bearer "+token, body, "application/json"), 201)
	id := int64(out["id"].(float64))
	path := fmt.Sprintf("/api/v1/tickets/%d", id)
	complete := path + "/workflow/steps/1/complete"
	detail := apiObject(t, f.request("GET", path, "Bearer "+token, "", ""))
	assertAPIWorkflow(t, detail, `{
		"current_position": 1,
		"on_finish": "resolve",
		"pending_step": {
			"position": 1,
			"actor": "requester",
			"instructions": "Drop the laptop at the front desk",
			"fields": []
		}
	}`)
	before := f.domainCounts(t)
	assertAPIProblem(t, f.request("POST", complete, "Bearer "+token, `{"answers":[{"position":0,"values":["x"]}]}`, "application/json"), problemValidation, complete)
	if f.domainCounts(t) != before {
		t.Fatal("an answer to a step without fields wrote data")
	}
	done := apiObject(t, f.request("POST", complete, "Bearer "+token, `{}`, "application/json"))
	if done["state"] != "resolved" {
		t.Fatalf("the only step completed must apply the on-finish setting: %#v", done)
	}
	assertAPIWorkflow(t, done, `{"current_position": 2, "on_finish": "resolve", "pending_step": null}`)
	raw, err := json.Marshal(done["workflow"])
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"manual_task", "solution", "resolve_ticket", "close_ticket", `"kind"`} {
		if strings.Contains(string(raw), gone) {
			t.Fatalf("the workflow object still carries %q: %s", gone, raw)
		}
	}
}

// TestAPIWriteWorkflowStepNeedsThePersonItWaitsOn proves the completion route
// only accepts the person the pending step names: queue-wide access is not
// identity, so an agent who is neither the requester nor the assignee is
// refused with 403 and the ticket keeps its state and workflow.
func TestAPIWriteWorkflowStepNeedsThePersonItWaitsOn(t *testing.T) {
	for _, tc := range []struct {
		name   string
		step   domain.WorkflowStep
		assign bool
		detail string
	}{
		{
			name: "requester form",
			step: domain.WorkflowStep{Type: domain.StepForm, Form: &domain.FormStep{
				Actor:  domain.FormActorRequester,
				Fields: []domain.FormField{{Key: "summary", Label: "Summary", Kind: domain.FieldShortText}},
			}},
			detail: "form requires the ticket requester",
		},
		{
			name:   "assignee form",
			step:   personStep("Print the badge"),
			assign: true,
			detail: "form requires the current assignee",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAPIFixture(t)
			agent, _ := apiAgent(t, f)
			_, token := apiWriteKey(t, f, agent, "tickets:all", "tickets:read", "tickets:write")
			reporter := seedUserRole(t, f.h.store, "Rita", "rita@tkt.test", domain.RoleUser)
			f.h.saveWorkflow(t, f.h.bugCategory.ID, domain.WorkflowDefinition{tc.step}, domain.OnFinishLeaveOpen)
			ticket, err := f.h.tickets.Create(t.Context(), *reporter, application.CreateTicketInput{Title: "Waits on someone", CategoryID: f.h.bugCategory.ID, Priority: domain.PriorityMedium})
			if err != nil {
				t.Fatal(err)
			}
			if tc.assign {
				assignee := seedUserRole(t, f.h.store, "Ava", "ava@tkt.test", domain.RoleAgent)
				f.h.assignTicket(t, ticket.ID, assignee.ID)
			}
			path := fmt.Sprintf("/api/v1/tickets/%d", ticket.ID)
			detail := apiObject(t, f.request("GET", path, "Bearer "+token, "", ""))
			assertAPIWorkflow(t, detail, `{"current_position": 1, "on_finish": "leave_open", "pending_step": null}`)
			beforeBody := f.request("GET", path, "Bearer "+token, "", "").Body.String()
			before := f.domainCounts(t)
			complete := path + "/workflow/steps/1/complete"
			w := f.request("POST", complete, "Bearer "+token, `{}`, "application/json")
			assertAPIProblem(t, w, problemForbidden, complete)
			var p apiProblem
			if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || p.Detail != tc.detail || len(p.Errors) != 0 {
				t.Fatalf("refusal = %+v, %v", p, err)
			}
			if f.domainCounts(t) != before {
				t.Fatal("the refusal wrote data")
			}
			if after := f.request("GET", path, "Bearer "+token, "", "").Body.String(); after != beforeBody {
				t.Fatalf("the refusal changed the ticket:\nbefore %s\nafter  %s", beforeBody, after)
			}
		})
	}
}

// TestAPIWriteRemovedSolutionField pins the removal S6 allows: the completion
// body no longer has a solution member, so sending one is an unknown field and
// no step is completed.
func TestAPIWriteRemovedSolutionField(t *testing.T) {
	f := newAPIFixture(t)
	_, token := apiWriteKey(t, f, f.user, "tickets:write")
	body := fmt.Sprintf(`{"category_id":%d,"title":"Removed field","priority":"medium"}`, f.h.bugCategory.ID)
	out := apiWriteObject(t, f.request("POST", "/api/v1/tickets", "Bearer "+token, body, "application/json"), 201)
	path := fmt.Sprintf("/api/v1/tickets/%d/workflow/steps/1/complete", int64(out["id"].(float64)))
	before := f.domainCounts(t)
	assertAPIProblem(t, f.request("POST", path, "Bearer "+token, `{"solution":"Cleared the tray"}`, "application/json"), problemBadRequest, path)
	if f.domainCounts(t) != before {
		t.Fatal("a removed field completed a step")
	}
}

// TestAPIWriteWorkflowStepClaimGrammar proves a claim step is completed with no
// answers: answers are refused by the grammar, and the caller who never joined
// the step's desk cannot take its work: the refusal is the documented 403, not a
// 422 (A2), and it leaves the ticket exactly as it was.
func TestAPIWriteWorkflowStepClaimGrammar(t *testing.T) {
	f := newAPIFixture(t)
	agent, _ := apiAgent(t, f)
	_, token := apiWriteKey(t, f, agent, "tickets:all", "tickets:read", "tickets:write")
	desk, err := f.h.desks.Create(t.Context(), *f.h.admin, "Returns")
	if err != nil {
		t.Fatal(err)
	}
	f.h.staff(t, desk.ID)
	f.h.saveWorkflow(t, f.h.bugCategory.ID, domain.WorkflowDefinition{{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: desk.ID, Strategy: domain.StrategyClaim}}}, domain.OnFinishLeaveOpen)
	body := fmt.Sprintf(`{"category_id":%d,"title":"Return the laptop","priority":"medium"}`, f.h.bugCategory.ID)
	out := apiWriteObject(t, f.request("POST", "/api/v1/tickets", "Bearer "+token, body, "application/json"), 201)
	path := fmt.Sprintf("/api/v1/tickets/%d", int64(out["id"].(float64)))
	complete := path + "/workflow/steps/1/complete"
	before := f.domainCounts(t)
	assertAPIProblem(t, f.request("POST", complete, "Bearer "+token, `{"answers":[{"position":0,"values":["x"]}]}`, "application/json"), problemValidation, complete)
	if f.domainCounts(t) != before {
		t.Fatal("answers to a claim step wrote data")
	}
	assertAPIProblemDetail(t, f.request("POST", complete, "Bearer "+token, `{}`, "application/json"), problemForbidden, complete, claimRefusalMessage)
	if f.domainCounts(t) != before {
		t.Fatal("a non-member claimed desk work")
	}
	// The other arm of the same refusal: a caller whose account can never be the
	// claimant at all is refused the same way, not with the 422 a position
	// conflict answers. A user-role service user raises its own ticket and still
	// cannot take the desk's claim.
	_, userToken := apiWriteKey(t, f, f.user, "tickets:read", "tickets:write")
	limited := apiWriteObject(t, f.request("POST", "/api/v1/tickets", "Bearer "+userToken, fmt.Sprintf(`{"category_id":%d,"title":"Role limited","priority":"medium"}`, f.h.bugCategory.ID), "application/json"), 201)
	limitedComplete := fmt.Sprintf("/api/v1/tickets/%d/workflow/steps/1/complete", int64(limited["id"].(float64)))
	before = f.domainCounts(t)
	assertAPIProblemDetail(t, f.request("POST", limitedComplete, "Bearer "+userToken, `{}`, "application/json"), problemForbidden, limitedComplete, claimRefusalMessage)
	if f.domainCounts(t) != before {
		t.Fatal("a user-role account claimed desk work")
	}
	// A genuinely stale or out-of-range position keeps its 422: the classifier
	// takes only the two identity refusals.
	stale := path + "/workflow/steps/2/complete"
	assertAPIProblem(t, f.request("POST", stale, "Bearer "+token, `{}`, "application/json"), problemRejected, stale)
}

func TestAPIWriteTransitionCommentsAndAudit(t *testing.T) {
	f := newAPIFixture(t)
	ticket := apiOwnTicket(t, f, "Audit subject")
	agent, _ := apiAgent(t, f)
	key, token := apiWriteKey(t, f, agent, "tickets:all", "tickets:write", "comments:internal")
	path := fmt.Sprintf("/api/v1/tickets/%d", ticket.ID)
	out := apiObject(t, f.request("POST", path+"/transition", "Bearer "+token, `{"state":"in_progress"}`, "application/json"))
	if out["state"] != "in_progress" || out["assignee"] != nil {
		t.Fatalf("transition = %#v", out)
	}
	apiAuditKey(t, f, ticket.ID, key.ID, agent.ID)
	before := f.domainCounts(t)
	comment := apiWriteObject(t, f.request("POST", path+"/comments", "Bearer "+token, `{"body":"Staff note","visibility":"internal"}`, "application/json"), 201)
	if comment["author"].(map[string]any)["id"] != float64(agent.ID) || comment["visibility"] != "internal" || comment["body"] != "Staff note" {
		t.Fatalf("comment = %#v", comment)
	}
	after := f.domainCounts(t)
	if after[0] != before[0] || after[1] != before[1]+1 || after[2] != before[2] {
		t.Fatalf("ordinary comment counters %v -> %v", before, after)
	}
	userKey, userToken := apiWriteKey(t, f, f.user, "comments:write")
	before = f.domainCounts(t)
	comment = apiWriteObject(t, f.request("POST", path+"/comments", "Bearer "+userToken, `{"body":"Public reply","visibility":"public"}`, "application/json"), 201)
	if comment["author"].(map[string]any)["id"] != float64(f.user.ID) || f.domainCounts(t)[2] != before[2] {
		t.Fatalf("public comment = %#v", comment)
	}
	if _, err := f.h.tickets.PutOnHold(t.Context(), *f.h.admin, ticket.ID, "Waiting for requester"); err != nil {
		t.Fatal(err)
	}
	apiWriteObject(t, f.request("POST", path+"/comments", "Bearer "+userToken, `{"body":"Resume","visibility":"public"}`, "application/json"), 201)
	apiAuditKey(t, f, ticket.ID, userKey.ID, f.user.ID)
	w := f.h.postForm(t, path[len("/api/v1"):]+"/transition", url.Values{"to": {"resolved"}}, false)
	if w.Code != 303 {
		t.Fatalf("browser transition = %d %s", w.Code, w.Body.String())
	}
	if _, valid := scanOneNullableInt(t, f.h.rawDB(t), "SELECT api_key_id FROM audit_events WHERE ticket_id = ? ORDER BY id DESC LIMIT 1", ticket.ID); valid {
		t.Fatal("browser audit acquired an API key")
	}
}

func TestAPIWriteConfirmReject(t *testing.T) {
	for _, action := range []string{"confirm", "reject"} {
		t.Run(action, func(t *testing.T) {
			f := newAPIFixture(t)
			ticket := apiOwnTicket(t, f, "Resolution")
			f.h.seedTransition(t, ticket.ID, domain.StateInProgress, "")
			f.h.seedTransition(t, ticket.ID, domain.StateResolved, "")
			key, token := apiWriteKey(t, f, f.user, "tickets:write")
			path := fmt.Sprintf("/api/v1/tickets/%d/%s", ticket.ID, action)
			out := apiObject(t, f.request("POST", path, "Bearer "+token, `{}`, "application/json"))
			want := "closed"
			if action == "reject" {
				want = "in_progress"
				if out["workflow"] != nil {
					t.Fatal("rejection did not detach workflow")
				}
			}
			if out["state"] != want || out["assignee"] != nil {
				t.Fatalf("resolution = %#v", out)
			}
			apiAuditKey(t, f, ticket.ID, key.ID, f.user.ID)
		})
	}
}

// TestAPIWriteRejectRequiresResolved pins issue #494 at the API: rejecting a
// ticket that was never resolved answers 422 rejected and writes nothing, so
// the ticket keeps its state and its workflow.
func TestAPIWriteRejectRequiresResolved(t *testing.T) {
	for _, state := range []domain.State{domain.StateNew, domain.StateInProgress} {
		t.Run(string(state), func(t *testing.T) {
			f := newAPIFixture(t)
			ticket := apiOwnTicket(t, f, "Never resolved")
			if state != domain.StateNew {
				f.h.seedTransition(t, ticket.ID, state, "")
			}
			_, token := apiWriteKey(t, f, f.user, "tickets:write", "tickets:read")
			path := fmt.Sprintf("/api/v1/tickets/%d", ticket.ID)
			before := f.request("GET", path, "Bearer "+token, "", "").Body.String()
			counts := f.domainCounts(t)

			w := f.request("POST", path+"/reject", "Bearer "+token, `{}`, "application/json")
			assertAPIProblem(t, w, problemRejected, path+"/reject")
			if after := f.request("GET", path, "Bearer "+token, "", "").Body.String(); after != before {
				t.Fatalf("refused reject changed the ticket:\nbefore %s\nafter  %s", before, after)
			}
			if got := f.domainCounts(t); got != counts {
				t.Fatalf("refused reject wrote rows: %v -> %v", counts, got)
			}
		})
	}
}

func TestAPIWriteScopeAndTransportRejections(t *testing.T) {
	for _, endpoint := range []string{"", "/transition", "/comments", "/confirm", "/reject", "/workflow/steps/1/complete"} {
		name := endpoint
		if name == "" {
			name = "create"
		}
		t.Run(name, func(t *testing.T) {
			f := newAPIFixture(t)
			ticket := apiOwnTicket(t, f, "No writes")
			path := fmt.Sprintf("/api/v1/tickets/%d%s", ticket.ID, endpoint)
			if endpoint == "" {
				path = "/api/v1/tickets"
			}
			before := f.domainCounts(t)
			assertAPIProblem(t, f.request("POST", path, "Bearer "+f.token, `{"visibility":"public"}`, "application/json"), problemScopeMissing, path)
			_, token := apiWriteKey(t, f, f.user, "tickets:write", "comments:write")
			for _, tc := range []struct {
				body, media string
				kind        apiProblemKind
			}{{`{`, "application/json", problemBadRequest}, {`{"unknown":true}`, "application/json", problemBadRequest}, {`{}`, "text/plain", problemUnsupportedMedia}} {
				assertAPIProblem(t, f.request("POST", path, "Bearer "+token, tc.body, tc.media), tc.kind, path)
			}
			if f.domainCounts(t) != before {
				t.Fatal("rejected write changed domain counters")
			}
		})
	}
}

func TestAPIWriteAgentCreateWithoutAll(t *testing.T) {
	f := newAPIFixture(t)
	agent, _ := apiAgent(t, f)
	_, token := apiWriteKey(t, f, agent, "tickets:write", "tickets:read")
	body := fmt.Sprintf(`{"category_id":%d,"title":"Agent requester","description":"d","priority":"medium"}`, f.h.bugCategory.ID)
	before := f.domainCounts(t)
	w := f.request("POST", "/api/v1/tickets", "Bearer "+token, body, "application/json")
	out := apiWriteObject(t, w, 201)
	if out["requester"].(map[string]any)["id"] != float64(agent.ID) || out["assignee"] != nil || len(out) != 10 {
		t.Fatalf("summary = %#v", out)
	}
	after := f.domainCounts(t)
	if after != [3]int64{before[0] + 1, before[1], before[2] + 1} {
		t.Fatalf("create counters %v -> %v", before, after)
	}
	path := fmt.Sprintf("/api/v1/tickets/%d", int64(out["id"].(float64)))
	if w.Header().Get("Location") != path {
		t.Fatalf("Location = %q", w.Header().Get("Location"))
	}
	assertAPIProblem(t, f.request("GET", path, "Bearer "+token, "", ""), problemNotFound, path)
	if f.domainCounts(t) != after {
		t.Fatal("rejected detail read wrote domain data")
	}
}

func TestAPIWriteCreateValidationAndServiceAssignment(t *testing.T) {
	f := newAPIFixture(t)
	agent, _ := apiAgent(t, f)
	_, token := apiWriteKey(t, f, agent, "tickets:all", "tickets:write", "tickets:read")
	unpublished, err := f.h.categories.Create(t.Context(), "No workflow")
	if err != nil {
		t.Fatal(err)
	}
	before := f.domainCounts(t)
	for _, tc := range []struct {
		category int64
		priority string
		status   int
	}{{999999, "medium", 404}, {unpublished.ID, "medium", 422}, {f.h.bugCategory.ID, "bogus", 422}} {
		body := fmt.Sprintf(`{"category_id":%d,"title":"Invalid","description":"d","priority":%q}`, tc.category, tc.priority)
		w := f.request("POST", "/api/v1/tickets", "Bearer "+token, body, "application/json")
		if w.Code != tc.status || w.Header().Get("Content-Type") != problemContentType || f.domainCounts(t) != before {
			t.Fatalf("create rejection = %d %s, counts %v -> %v", w.Code, w.Body.String(), before, f.domainCounts(t))
		}
	}
	desk, err := f.h.desks.Create(t.Context(), *f.h.admin, "Claim desk")
	if err != nil {
		t.Fatal(err)
	}
	f.h.publishWorkflow(t, f.h.bugCategory.ID, domain.WorkflowDefinition{{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: desk.ID, Strategy: domain.StrategyClaim}}})
	body := fmt.Sprintf(`{"category_id":%d,"title":"Cannot claim","description":"d","priority":"medium"}`, f.h.bugCategory.ID)
	out := apiWriteObject(t, f.request("POST", "/api/v1/tickets", "Bearer "+token, body, "application/json"), 201)
	if out["assignee"] != nil {
		t.Fatalf("service acquired assignment: %#v", out)
	}
	id := int64(out["id"].(float64))
	path := fmt.Sprintf("/api/v1/tickets/%d/workflow/steps/1/complete", id)
	before = f.domainCounts(t)
	// A claim step is completed with no answers at all: answers are refused by
	// the grammar, and a service user cannot take the desk's work either.
	assertAPIProblem(t, f.request("POST", path, "Bearer "+token, `{"answers":[{"position":0,"values":["x"]}]}`, "application/json"), problemValidation, path)
	if f.domainCounts(t) != before {
		t.Fatal("answers to a claim step wrote data")
	}
	assertAPIProblemDetail(t, f.request("POST", path, "Bearer "+token, `{}`, "application/json"), problemForbidden, path, claimRefusalMessage)
	if f.domainCounts(t) != before {
		t.Fatal("service claim wrote data")
	}
	for _, endpoint := range []string{"", "/transition", "/comments", "/confirm", "/reject", "/workflow/steps/1/complete"} {
		path := fmt.Sprintf("/api/v1/tickets/%d%s", id, endpoint)
		if endpoint == "" {
			path = "/api/v1/tickets"
		}
		w := f.request("POST", path, "Bearer "+token, fmt.Sprintf(`{"assignee_id":%d}`, agent.ID), "application/json")
		if w.Code < 400 || f.domainCounts(t) != before {
			t.Fatalf("assignment injection %s = %d %s", path, w.Code, w.Body.String())
		}
	}
	view, err := f.h.tickets.GetByID(t.Context(), *f.h.admin, id)
	if err != nil || view.Ticket.UserID != nil {
		t.Fatalf("service acquired assignment: %+v, %v", view, err)
	}
}

func TestAPIWriteRoleAndTicketScope(t *testing.T) {
	f := newAPIFixture(t)
	ticket := apiOwnTicket(t, f, "Scoped")
	agent, _ := apiAgent(t, f)
	_, limited := apiWriteKey(t, f, agent, "tickets:write", "comments:internal")
	_, userToken := apiWriteKey(t, f, f.user, "tickets:write", "comments:write")
	before := f.domainCounts(t)
	for _, endpoint := range []string{"transition", "comments", "confirm", "reject", "workflow/steps/1/complete"} {
		path := fmt.Sprintf("/api/v1/tickets/%d/%s", ticket.ID, endpoint)
		body := `{}`
		if endpoint == "transition" {
			body = `{"state":"in_progress"}`
		}
		if endpoint == "comments" {
			body = `{"body":"secret","visibility":"internal"}`
		}
		assertAPIProblem(t, f.request("POST", path, "Bearer "+limited, body, "application/json"), problemNotFound, path)
	}
	path := fmt.Sprintf("/api/v1/tickets/%d/comments", ticket.ID)
	assertAPIProblem(t, f.request("POST", path, "Bearer "+userToken, `{"body":"secret","visibility":"internal"}`, "application/json"), problemScopeMissing, path)
	if _, _, err := f.svc.CreateAPIKey(t.Context(), *f.root, application.CreateAPIKeyInput{ServiceUserID: f.user.ID, Name: "Forbidden scope", Scopes: []string{"comments:internal"}}); err == nil {
		t.Fatal("user key accepted internal scope")
	}
	path = fmt.Sprintf("/api/v1/tickets/%d/transition", ticket.ID)
	assertAPIProblem(t, f.request("POST", path, "Bearer "+userToken, `{"state":"in_progress"}`, "application/json"), problemForbidden, path)
	if f.domainCounts(t) != before {
		t.Fatal("scope or role rejection wrote domain data")
	}
}

// TestAPIWriteOnFinishClose pins the close setting end to end: the run ends, the
// ticket is closed and current_position is one past the authored steps.
func TestAPIWriteOnFinishClose(t *testing.T) {
	f := newAPIFixture(t)
	_, token := apiWriteKey(t, f, f.user, "tickets:write", "tickets:read")
	f.h.saveWorkflow(t, f.h.bugCategory.ID, domain.WorkflowDefinition{{
		Type: domain.StepForm,
		Form: &domain.FormStep{Actor: domain.FormActorRequester, Instructions: "Drop the laptop at the front desk"},
	}}, domain.OnFinishClose)
	body := fmt.Sprintf(`{"category_id":%d,"title":"Close me","priority":"medium"}`, f.h.bugCategory.ID)
	out := apiWriteObject(t, f.request("POST", "/api/v1/tickets", "Bearer "+token, body, "application/json"), 201)
	path := fmt.Sprintf("/api/v1/tickets/%d/workflow/steps/1/complete", int64(out["id"].(float64)))
	done := apiObject(t, f.request("POST", path, "Bearer "+token, `{}`, "application/json"))
	if done["state"] != "closed" {
		t.Fatalf("on_finish close must close the ticket: %#v", done)
	}
	assertAPIWorkflow(t, done, `{"current_position": 2, "on_finish": "close", "pending_step": null}`)
}

// TestAPIWriteReopenRequiresReason pins issue #542 at the API: every reopen
// needs a nonblank reason, the one from resolved included. A blank reason is
// 422 rejected with nothing written; a reason reopens the ticket, detaches its
// workflow (no workflow member) and keeps the timeline's machine fields.
func TestAPIWriteReopenRequiresReason(t *testing.T) {
	f := newAPIFixture(t)
	ticket := apiOwnTicket(t, f, "Reopen me")
	f.h.seedTransition(t, ticket.ID, domain.StateInProgress, "")
	f.h.seedTransition(t, ticket.ID, domain.StateResolved, "")
	agent, _ := apiAgent(t, f)
	_, token := apiWriteKey(t, f, agent, "tickets:all", "tickets:write")
	path := fmt.Sprintf("/api/v1/tickets/%d/transition", ticket.ID)
	for _, body := range []string{`{"state":"in_progress"}`, `{"state":"in_progress","reason":"   "}`} {
		before := f.domainCounts(t)
		assertAPIProblem(t, f.request("POST", path, "Bearer "+token, body, "application/json"), problemRejected, path)
		if f.domainCounts(t) != before || mustTicket(t, f.h, ticket.ID).State != domain.StateResolved {
			t.Fatalf("a refused reopen (%s) must write nothing", body)
		}
	}
	out := apiObject(t, f.request("POST", path, "Bearer "+token, `{"state":"in_progress","reason":"Still failing"}`, "application/json"))
	if out["state"] != "in_progress" || out["workflow"] != nil {
		t.Fatalf("reopen = %#v, want in_progress with the workflow detached", out)
	}
	found := false
	for _, item := range out["timeline"].([]any) {
		e := item.(map[string]any)
		if e["action"] == "transition" && e["field"] == "state" && e["from"] == "resolved" && e["to"] == "in_progress" && e["actor"] != nil {
			found = true
		}
	}
	if !found {
		t.Fatalf("the reopen keeps its machine fields in the timeline, got %#v", out["timeline"])
	}
}
