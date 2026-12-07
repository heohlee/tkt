package sqlite

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// Desk visibility (issue #543) in the store: the desk arm of the agent read
// scope and the "Assigned to teammates" section. The ticket's desk is the one
// the ticket detail names (handledDeskFor): the desk of the routing step the run
// rests on, else the desk of the latest workflow routing. These tests arrange
// the facts through the real runner and unit of work where a workflow moves the
// ticket, and through plain rows where only the resulting facts matter.

// agentReads reports whether userID reads the ticket under the agent read scope
// the detail route applies.
func agentReads(t *testing.T, s *Store, ticketID, userID int64) bool {
	t.Helper()
	_, err := s.TicketStore().GetByID(context.Background(), ticketID,
		application.TicketQuery{Scope: application.ScopeAssignedOrClaimable, ActorID: userID})
	if err == nil {
		return true
	}
	if errors.Is(err, domain.ErrNotFound) {
		return false
	}
	t.Fatalf("read ticket %d as %d: %v", ticketID, userID, err)
	return false
}

// TestDeskTeammateReadScopeFollowsTheTicketsDesk walks one ticket through the
// shapes its desk can take and checks who reads it at each one.
func TestDeskTeammateReadScopeFollowsTheTicketsDesk(t *testing.T) {
	t.Run("a claim keeps the ticket on the claim desk for its other members", func(t *testing.T) {
		f := newClaimFollowersFixture(t, func(int64) []domain.WorkflowStep {
			return []domain.WorkflowStep{{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorAssignee, Instructions: "Handle it"}}}
		})
		if !agentReads(t, f.s, f.ticket.ID, f.mate) || agentReads(t, f.s, f.ticket.ID, f.stale) {
			t.Fatal("before the claim: the claim desk reads the ticket, an agent of no desk does not")
		}
		if _, err := f.s.WorkflowUnitOfWork().ApplyWorkflowPlan(context.Background(), f.plan); err != nil {
			t.Fatalf("apply claim: %v", err)
		}
		for _, id := range []int64{f.claimant, f.mate, f.both} {
			if !agentReads(t, f.s, f.ticket.ID, id) {
				t.Errorf("member %d of the claim desk lost the claimed ticket", id)
			}
		}
		if agentReads(t, f.s, f.ticket.ID, f.stale) {
			t.Error("an agent of no desk reads the claimed ticket")
		}

		t.Run("a manual reassignment outside the desk does not move the desk", func(t *testing.T) {
			mustExec(t, f.s, `UPDATE tickets SET user_id = ? WHERE id = ?`, f.stale, f.ticket.ID)
			if !agentReads(t, f.s, f.ticket.ID, f.stale) {
				t.Error("the new assignee must read the ticket as its assignee")
			}
			if !agentReads(t, f.s, f.ticket.ID, f.mate) || !agentReads(t, f.s, f.ticket.ID, f.claimant) {
				t.Error("the claim desk keeps reading a ticket handed to somebody outside it")
			}
		})
		t.Run("a reopen detaches the pin and keeps the desk", func(t *testing.T) {
			mustExec(t, f.s, `UPDATE tickets SET workflow_version_id = NULL WHERE id = ?`, f.ticket.ID)
			if !agentReads(t, f.s, f.ticket.ID, f.mate) {
				t.Error("a detached ticket must keep the desk its run routed it to")
			}
		})
		t.Run("leaving the desk or being deactivated ends the access at once", func(t *testing.T) {
			mustExec(t, f.s, `UPDATE users SET active = 0 WHERE id = ?`, f.both)
			if agentReads(t, f.s, f.ticket.ID, f.both) {
				t.Error("a deactivated member still reads the desk's ticket")
			}
			mustExec(t, f.s, `DELETE FROM desk_members WHERE user_id = ?`, f.mate)
			if agentReads(t, f.s, f.ticket.ID, f.mate) {
				t.Error("a member removed from the desk still reads its ticket")
			}
		})
	})

	t.Run("a step that routes the ticket to another desk takes it away", func(t *testing.T) {
		f := newClaimFollowersFixture(t, func(deskB int64) []domain.WorkflowStep {
			return []domain.WorkflowStep{{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: deskB, Strategy: domain.StrategyClaim}}}
		})
		if _, err := f.s.WorkflowUnitOfWork().ApplyWorkflowPlan(context.Background(), f.plan); err != nil {
			t.Fatalf("apply claim: %v", err)
		}
		if agentReads(t, f.s, f.ticket.ID, f.mate) {
			t.Error("a member of the departed desk only still reads the ticket")
		}
		if !agentReads(t, f.s, f.ticket.ID, f.both) || !agentReads(t, f.s, f.ticket.ID, f.claimant) {
			t.Error("the arriving desk's member and the holder must read the ticket")
		}
	})

	t.Run("a cancelled claim keeps the desk it waited on", func(t *testing.T) {
		f := newClaimFollowersFixture(t, func(int64) []domain.WorkflowStep { return nil })
		mustExec(t, f.s, `UPDATE tickets SET state = 'cancelled' WHERE id = ?`, f.ticket.ID)
		mustExec(t, f.s, `UPDATE ticket_workflow_runs SET status = 'completed', completed_at = ? WHERE ticket_id = ?`, formatTime(testClock), f.ticket.ID)
		if !agentReads(t, f.s, f.ticket.ID, f.mate) {
			t.Error("the claim desk must keep reading its cancelled ticket")
		}
		if agentReads(t, f.s, f.ticket.ID, f.stale) {
			t.Error("an agent of no desk reads the cancelled ticket")
		}
	})

	t.Run("a ticket no workflow routed has no desk", func(t *testing.T) {
		s := newTestDB(t)
		holder := seedUserRole(t, s, "Hola", "hola@example.com", true, domain.RoleAgent)
		member := seedUserRole(t, s, "Mema", "mema@example.com", true, domain.RoleAgent)
		seedDeskWithMember(t, s, member)
		cat := seedCategory(t, s, "Manual")
		tk := seedTicket(t, s, domain.Ticket{Number: 1, Title: "Manual", CategoryID: cat, Priority: domain.PriorityLow,
			State: domain.StateInProgress, UserID: &holder, CreatedAt: testClock, UpdatedAt: testClock})
		if !agentReads(t, s, tk.ID, holder) || agentReads(t, s, tk.ID, member) {
			t.Fatal("a ticket with no desk is read by its assignee only")
		}
	})
}

// teammateFixture is a set of tickets on two desks, routed by the audit row a
// claim or a least_loaded route writes, plus the agents around them.
type teammateFixture struct {
	s                   *Store
	eva, bruno, hugo    int64
	general, networking int64
	ids                 map[string]int64
}

func seedRoutedTicket(t *testing.T, f *teammateFixture, number int, title string, deskID int64, assignee *int64, state domain.State, priority domain.Priority, created time.Time) {
	t.Helper()
	cat := seedCategory(t, f.s, "Cat "+title)
	tk := seedTicket(t, f.s, domain.Ticket{Number: number, Title: title, CategoryID: cat, Priority: priority,
		State: state, UserID: assignee, CreatedAt: created, UpdatedAt: created})
	mustExec(t, f.s, `INSERT INTO audit_events (ticket_id, actor, action, field, from_value, to_value, desk_id, created_at) VALUES (?, 'workflow', 'workflow_assignment', 'user', '', '', ?, ?)`,
		tk.ID, deskID, formatTime(created))
	f.ids[title] = tk.ID
}

func newTeammateFixture(t *testing.T) *teammateFixture {
	t.Helper()
	s := newTestDB(t)
	f := &teammateFixture{s: s, ids: map[string]int64{}}
	f.eva = seedUserRole(t, s, "Eva", "eva@example.com", true, domain.RoleAgent)
	f.bruno = seedUserRole(t, s, "Bruno", "bruno@example.com", true, domain.RoleAgent)
	f.hugo = seedUserRole(t, s, "Hugo", "hugo@example.com", true, domain.RoleAgent)
	f.general = seedDeskWithMemberNamed(t, s, f.eva, "Front desk")
	addDeskMember(t, s, f.general, f.bruno)
	f.networking = seedDeskWithMemberNamed(t, s, f.hugo, "Networking")
	addDeskMember(t, s, f.networking, f.eva)
	base := testClock
	seedRoutedTicket(t, f, 1, "General low old", f.general, &f.bruno, domain.StateInProgress, domain.PriorityLow, base)
	seedRoutedTicket(t, f, 2, "Networking critical", f.networking, &f.hugo, domain.StateNew, domain.PriorityCritical, base.Add(time.Minute))
	seedRoutedTicket(t, f, 3, "General high new", f.general, &f.bruno, domain.StateInProgress, domain.PriorityHigh, base.Add(2*time.Minute))
	seedRoutedTicket(t, f, 4, "General resolved", f.general, &f.bruno, domain.StateResolved, domain.PriorityMedium, base.Add(3*time.Minute))
	seedRoutedTicket(t, f, 5, "Own ticket", f.general, &f.eva, domain.StateInProgress, domain.PriorityMedium, base.Add(4*time.Minute))
	seedRoutedTicket(t, f, 6, "General unassigned", f.general, nil, domain.StateNew, domain.PriorityMedium, base.Add(5*time.Minute))
	other := seedDeskWithMemberNamed(t, s, f.hugo, "Hidden")
	seedRoutedTicket(t, f, 7, "Hidden desk", other, &f.hugo, domain.StateInProgress, domain.PriorityMedium, base.Add(6*time.Minute))
	return f
}

func teammatesQuery(actor int64) application.TicketQuery {
	return application.TicketQuery{Scope: application.ScopeAssignedOrClaimable, ActorID: actor,
		Section: application.TicketSectionTeammates, States: []domain.State{domain.StateNew, domain.StateInProgress}}
}

func titlesOf(tickets []domain.Ticket) string {
	out := make([]string, 0, len(tickets))
	for _, tk := range tickets {
		out = append(out, tk.Title)
	}
	return strings.Join(out, ", ")
}

// TestTeammatesSectionListsTheOpenTicketsTeammatesHold: an agent in two desks
// sees the open tickets somebody else holds in both, newest first or by
// priority, never their own, an unassigned one, a finished one or another
// desk's; the count agrees with the rows; a third agent sees only their desk.
func TestTeammatesSectionListsTheOpenTicketsTeammatesHold(t *testing.T) {
	f := newTeammateFixture(t)
	ctx := context.Background()
	store := f.s.TicketStore()

	q := teammatesQuery(f.eva)
	got, err := store.List(ctx, q, application.Page{Limit: 10})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if want := "General high new, Networking critical, General low old"; titlesOf(got) != want {
		t.Fatalf("newest first = %q, want %q", titlesOf(got), want)
	}
	if n, err := store.Count(ctx, q); err != nil || n != 3 {
		t.Fatalf("Count = %d, %v, want 3", n, err)
	}
	q.SortByPriority = true
	got, err = store.List(ctx, q, application.Page{Limit: 10})
	if err != nil {
		t.Fatalf("List by priority: %v", err)
	}
	if want := "Networking critical, General high new, General low old"; titlesOf(got) != want {
		t.Fatalf("by priority = %q, want %q", titlesOf(got), want)
	}
	page2, err := store.List(ctx, teammatesQuery(f.eva), application.Page{Offset: 2, Limit: 2})
	if err != nil || titlesOf(page2) != "General low old" {
		t.Fatalf("second page = %q, %v, want the oldest row alone", titlesOf(page2), err)
	}

	hugo, err := store.List(ctx, teammatesQuery(f.hugo), application.Page{Limit: 10})
	if err != nil {
		t.Fatalf("List (Hugo): %v", err)
	}
	if titlesOf(hugo) != "" {
		t.Fatalf("Hugo holds every Networking ticket himself; teammates' section = %q, want none", titlesOf(hugo))
	}
	bruno, err := store.List(ctx, teammatesQuery(f.bruno), application.Page{Limit: 10})
	if err != nil {
		t.Fatalf("List (Bruno): %v", err)
	}
	if titlesOf(bruno) != "Own ticket" {
		t.Fatalf("Bruno's teammates' section = %q, want Eva's General ticket only", titlesOf(bruno))
	}

	// The finished and the unassigned tickets of the desk are still readable by
	// the teammate (the detail, the API), just not listed in this section.
	for _, title := range []string{"General resolved", "General unassigned"} {
		if !agentReads(t, f.s, f.ids[title], f.eva) {
			t.Errorf("Eva must read %q as a desk teammate", title)
		}
	}
	if agentReads(t, f.s, f.ids["Hidden desk"], f.eva) {
		t.Error("Eva reads a ticket of a desk she is not in")
	}
}

// TestAssignableScopeAdmitsOnlyActiveDeskTeammates proves the WRITE-side desk
// arm through ScopeAssignable, the read the assignment service runs before its
// own target rules: an active member of the ticket's desk reaches a teammate's
// ticket; an agent of another desk, a member removed from the desk, a
// deactivated member and the desk-mates of an assignee from outside the desk do
// not.
func TestAssignableScopeAdmitsOnlyActiveDeskTeammates(t *testing.T) {
	f := newTeammateFixture(t)
	reaches := func(title string, userID int64) bool {
		t.Helper()
		_, err := f.s.TicketStore().GetByID(context.Background(), f.ids[title],
			application.TicketQuery{Scope: application.ScopeAssignable, ActorID: userID})
		if err == nil {
			return true
		}
		if !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("assignable read of %q as %d: %v", title, userID, err)
		}
		return false
	}
	// Nina is in Networking only; the General ticket below is held by Hugo, who
	// is outside General, so Nina is a desk-mate of the assignee, not of the
	// ticket's desk.
	nina := seedUserRole(t, f.s, "Nina", "nina@example.com", true, domain.RoleAgent)
	addDeskMember(t, f.s, f.networking, nina)
	seedRoutedTicket(t, f, 8, "General held outside", f.general, &f.hugo, domain.StateInProgress, domain.PriorityMedium, testClock.Add(7*time.Minute))

	if !reaches("General low old", f.eva) {
		t.Error("an active desk member must reach a teammate's ticket")
	}
	if !reaches("General held outside", f.eva) || !reaches("General held outside", f.hugo) {
		t.Error("the desk member and the outside assignee must reach the ticket")
	}
	if reaches("General low old", f.hugo) {
		t.Error("an agent of another desk reaches the ticket")
	}
	if reaches("General held outside", nina) {
		t.Error("a desk-mate of an assignee from outside the desk reaches the ticket")
	}

	mustExec(t, f.s, `UPDATE users SET active = 0 WHERE id = ?`, f.bruno)
	if reaches("Own ticket", f.bruno) {
		t.Error("a deactivated member reaches a teammate's ticket")
	}
	mustExec(t, f.s, `DELETE FROM desk_members WHERE desk_id = ? AND user_id = ?`, f.general, f.eva)
	if reaches("General low old", f.eva) {
		t.Error("a member removed from the desk reaches its ticket")
	}
}

// TestTeammatesQueryPlanUsesIndexes reads the plan of the section's list query,
// newest first and by priority: the tickets are read through an index and every
// correlated lookup of the desk arm (the run, the version, the audit trail, the
// membership and the user) is a keyed SEARCH, never a per-ticket SCAN. Index
// names are not asserted: SQLite may rename its automatic indexes or pick
// another one without any change in behaviour.
func TestTeammatesQueryPlanUsesIndexes(t *testing.T) {
	f := newTeammateFixture(t)
	for _, sortByPriority := range []bool{false, true} {
		q := teammatesQuery(f.eva)
		q.SortByPriority = sortByPriority
		where, args := buildTicketWhere(q)
		rows, err := f.s.db.QueryContext(context.Background(), `EXPLAIN QUERY PLAN SELECT t.id FROM tickets t `+where+` `+orderBy(q)+` LIMIT 10`, args...)
		if err != nil {
			t.Fatalf("explain: %v", err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatalf("scan plan: %v", err)
			}
			plan = append(plan, detail)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("plan rows: %v", err)
		}
		rows.Close()
		t.Logf("query plan (by priority: %v):\n%s", sortByPriority, strings.Join(plan, "\n"))
		for _, alias := range []string{"t", "da", "tm", "tu", "dr", "dv"} {
			searched := false
			for _, line := range plan {
				searched = searched || strings.HasPrefix(line, "SEARCH "+alias+" ")
				if strings.HasPrefix(line, "SCAN "+alias+" ") || line == "SCAN "+alias {
					t.Errorf("by priority %v: the plan scans %s: %q", sortByPriority, alias, line)
				}
			}
			if !searched {
				t.Errorf("by priority %v: the plan has no keyed SEARCH of %s", sortByPriority, alias)
			}
		}
	}
}
