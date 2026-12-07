package httpadapter

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

func TestAgentQueueSectionsBatchesRowContextIntoWrapper(t *testing.T) {
	h := newHarness(t)
	agent := seedUserRole(t, h.store, "Ava", "ava@example.com", domain.RoleAgent)
	desk, err := h.desks.Create(t.Context(), *h.admin, "Queue desk")
	if err != nil {
		t.Fatalf("create desk: %v", err)
	}
	if err := h.desks.AddMember(t.Context(), *h.admin, desk.ID, agent.ID); err != nil {
		t.Fatalf("add desk member: %v", err)
	}
	cat, err := h.categories.Create(t.Context(), "Queue context")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.publishWorkflow(t, cat.ID, domain.WorkflowDefinition{{
		Type:         domain.StepAssignToDesk,
		AssignToDesk: &domain.AssignToDeskStep{DeskID: desk.ID, Strategy: domain.StrategyClaim},
	}})
	if _, err := h.tickets.Create(t.Context(), *h.admin, application.CreateTicketInput{
		Title: "Claimable row", CategoryID: cat.ID, Priority: domain.PriorityMedium,
	}); err != nil {
		t.Fatalf("create claimable ticket: %v", err)
	}
	assignedTicket := h.seedTicket(t, "Assigned row", nil)
	h.assignTicket(t, assignedTicket.ID, agent.ID)

	req := httptest.NewRequest(http.MethodGet, "/tickets", nil).
		WithContext(context.WithValue(context.Background(), ctxKeyUser{}, agent))
	queue := NewTicketHandlers(h.tickets, h.comments, h.search, h.categories, h.users,
		h.store.DeskStore(), h.workflows, application.NewWorkflowRunner(h.clock),
		h.store.WorkflowRunStore(), h.store.WorkflowUnitOfWork(), h.renderer)
	sections, err := queue.agentQueueSections(req, filterState{}, firstAgentPages)
	assigned, claimable, total := sections.Assigned, sections.Claimable, sections.Total
	if err != nil {
		t.Fatalf("agentQueueSections: %v", err)
	}
	if total != 2 {
		t.Errorf("total = %d, want 2", total)
	}
	if len(assigned.Tickets) != 1 || assigned.Tickets[0].Title != "Assigned row" {
		t.Fatalf("assigned rows = %+v, want the embedded assigned ticket", assigned.Tickets)
	}
	row := assigned.Tickets[0]
	if row.Context.DeskName != "" {
		t.Errorf("manually assigned desk = %q, want empty (no desk audit)", row.Context.DeskName)
	}
	if row.Context.CurrentTask != "handle" {
		t.Errorf("assigned current task = %q, want the pinned person-step instruction", row.Context.CurrentTask)
	}
	if row.Context.Position != nil {
		t.Errorf("assigned row must carry no claim position, got %d", *row.Context.Position)
	}
	if len(claimable.Tickets) != 1 || claimable.Tickets[0].Title != "Claimable row" {
		t.Fatalf("claimable rows = %+v, want the embedded claimable ticket", claimable.Tickets)
	}
	claim := claimable.Tickets[0]
	if claim.Context.DeskName != "Queue desk" {
		t.Errorf("claim desk = %q, want the current pinned claim desk", claim.Context.DeskName)
	}
	if claim.Context.Position == nil || *claim.Context.Position != 1 {
		t.Errorf("claim position = %v, want 1 (1-based current step)", claim.Context.Position)
	}
	if claim.Context.CurrentTask != "" {
		t.Errorf("claim current task = %q, want empty: a claim step's task is the desk's, and the row states it from the pinned desk", claim.Context.CurrentTask)
	}
}

// TestAgentQueueTaskWordingIsPlainAndLocalized locks L48 item 2 (S4/S8): the
// queue states the current task in the reader's own language and words. The
// rows carry language-neutral facts (a person step's own words, the pinned
// claim desk), and the two sentences come from the catalogue — never the
// internal step kind ("Form: …") and never an untranslated operational label.
func TestAgentQueueTaskWordingIsPlainAndLocalized(t *testing.T) {
	position := 1
	formRow := ticketRow{
		Ticket:  domain.Ticket{ID: 1, Number: 1, Title: "Access request", RequesterName: "Ana Torres", State: domain.StateInProgress, Priority: domain.PriorityMedium},
		Context: application.AgentTicketRowContext{CurrentStepKind: application.AgentStepPerson, CurrentTask: "Access granted"},
	}
	claimRow := ticketRow{
		Ticket:  domain.Ticket{ID: 2, Number: 2, Title: "Desk request", RequesterName: "Ana Torres", State: domain.StateNew, Priority: domain.PriorityMedium},
		Context: application.AgentTicketRowContext{CurrentStepKind: application.AgentStepClaim, Position: &position, DeskName: "Support One"},
	}
	// An ASSIGNED ticket whose run waits on a claim step (T11b, L49): no person
	// words, no claim control, and still a task line — someone in the desk has
	// to take it.
	assignedClaimRow := ticketRow{
		Ticket:  domain.Ticket{ID: 3, Number: 3, Title: "Reassigned request", RequesterName: "Ana Torres", State: domain.StateInProgress, Priority: domain.PriorityMedium},
		Context: application.AgentTicketRowContext{CurrentStepKind: application.AgentStepClaim, DeskName: "Support One"},
	}
	data := func() listData {
		return listData{
			pageData:  pageData{NavActive: "tickets", CurrentUser: domain.User{ID: 1, Name: "Ana Torres", Role: domain.RoleAgent, Active: true, CreatedAt: goldenT0}},
			AgentView: true,
			Assigned:  ticketListData{Tickets: []ticketRow{formRow, assignedClaimRow}, Total: 2, Now: goldenT0},
			Claimable: ticketListData{Tickets: []ticketRow{claimRow}, Total: 1, Now: goldenT0},
		}
	}
	for _, tc := range []struct {
		locale       string
		want         []string
		unwanted     []string
		wantAssigned string
	}{
		{
			locale:       "en",
			want:         []string{"Your step: Access granted", "Waiting for someone in Support One to take it"},
			unwanted:     []string{"Current task", "Form:", "Waiting for claim"},
			wantAssigned: "Waiting for someone in Support One to take it",
		},
		{
			locale:       "es",
			want:         []string{"Tu paso: Access granted", "Esperando que alguien de Support One lo tome"},
			unwanted:     []string{"Tarea actual", "Form:", "Waiting for claim"},
			wantAssigned: "Esperando que alguien de Support One lo tome",
		},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			body := renderLocalized(t, tc.locale, "tickets_index", "agent_ticket_list", data())
			for _, want := range tc.want {
				if !strings.Contains(body, want) {
					t.Errorf("queue missing %q: %.900s", want, body)
				}
			}
			for _, unwanted := range tc.unwanted {
				if strings.Contains(body, unwanted) {
					t.Errorf("queue must not read the internal %q: %.900s", unwanted, body)
				}
			}
			// The assigned-at-claim row states the claim case on its own row: the
			// sentence sits inside that row, which carries no claim control.
			row := assignedRow(t, body, 3, "Reassigned request")
			if !strings.Contains(row, `<span class="agent-task">`+tc.wantAssigned+`</span>`) {
				t.Errorf("assigned-at-claim row must state %q: %.900s", tc.wantAssigned, row)
			}
			if strings.Contains(row, "agent-claim-form") {
				t.Errorf("assigned-at-claim row must render no claim control: %.900s", row)
			}
		})
	}
}
