package sqlite

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// TestWorkflowUoW_LeastLoadedConcurrentCreatesStayBalancedAndEligible is the
// durable least_loaded race case (follow-up to the T9 verify, which observed it
// as a probe): six ticket creations racing on the SAME desk. Because selection
// shares the create's immediate transaction (leastLoadedAssigneeTx), every
// winner must observe the committed load of the previous commit, so the work is
// still spread over the two ACTIVE agents within one ticket of each other, the
// inactive member is never selected, and each create leaves one completed run at
// cursor 1 with its exact ordered audit rows.
//
// It uses the package's per-test database (newTestDB), whose single-connection
// pool serializes the immediate transactions: the creates interleave as
// concurrent callers without the unbounded SQLITE_LOCKED_SHAREDCACHE contention
// an in-memory shared-cache DSN cannot absorb. What the test pins is the
// least_loaded invariant across those interleaved commits, not lock throughput.
func TestWorkflowUoW_LeastLoadedConcurrentCreatesStayBalancedAndEligible(t *testing.T) {
	s := newTestDB(t)
	ctx := context.Background()

	cat := seedCategory(t, s, "Race")
	req := seedUserRole(t, s, "Req", "r@x", true, domain.RoleUser)
	agentA := seedUserRole(t, s, "AgA", "a@x", true, domain.RoleAgent)
	agentB := seedUserRole(t, s, "AgB", "b@x", true, domain.RoleAgent)
	inactive := seedUserRole(t, s, "Inac", "in@x", false, domain.RoleAgent) // inactive member: never a candidate
	deskID := seedDeskWithMember(t, s, agentA)
	addMemberRaw(t, s, deskID, agentB)
	addMemberRaw(t, s, deskID, inactive)
	def := leastLoadedDef(deskID)
	vid := seedPublished(t, s, cat, def)
	now := testClock

	const creates = 6
	inputs := make([]application.CreateTicketWithRunInput, creates)
	for i := range inputs {
		inputs[i] = buildCreateInput(cat, vid, req, def, leastLoadedCreateOps(deskID, now), 1, "completed", domain.StateInProgress, &now)
	}

	uow := newWorkflowUnitOfWork(s.db)
	tickets := make([]*domain.Ticket, creates)
	errs := make([]error, creates)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < creates; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			tickets[i], errs[i] = uow.CreateTicketWithRun(ctx, inputs[i])
		}(i)
	}
	close(start)
	wg.Wait()

	perAgent := map[int64]int{}
	for i := 0; i < creates; i++ {
		if errs[i] != nil {
			t.Fatalf("create %d: %v (every racing create must commit)", i, errs[i])
		}
		id := tickets[i].ID
		state, assignee, wid := ticketRow(t, s, id)
		if state != "in_progress" {
			t.Errorf("ticket %d state = %s want in_progress", id, state)
		}
		if wid != vid {
			t.Errorf("ticket %d pinned to version %d, want %d", id, wid, vid)
		}
		if assignee == nil || (*assignee != agentA && *assignee != agentB) {
			t.Fatalf("ticket %d assignee = %v, want one of the active agents %d/%d (inactive %d excluded)", id, assignee, agentA, agentB, inactive)
		}
		perAgent[*assignee]++

		cur, status, comp := runRow(t, s, id)
		if cur != 1 || status != "completed" || comp == nil {
			t.Errorf("ticket %d run = cur %d status %s completed %v, want 1/completed/non-nil", id, cur, status, comp)
		}
		want := []string{"created||", "workflow_assignment||" + strconv.FormatInt(*assignee, 10), "transition|new|in_progress"}
		if got := auditActionOrder(t, s, id); strings.Join(got, ";") != strings.Join(want, ";") {
			t.Errorf("ticket %d audit order = %v want %v", id, got, want)
		}
	}

	// The load the next selection reads is the balanced assignment itself: the two
	// active agents split six tickets within one, and no inactive member owns any.
	if diff := perAgent[agentA] - perAgent[agentB]; diff < -1 || diff > 1 {
		t.Errorf("least_loaded spread = agent %d: %d, agent %d: %d (difference %d), want at most 1", agentA, perAgent[agentA], agentB, perAgent[agentB], diff)
	}
	if total := perAgent[agentA] + perAgent[agentB]; total != creates {
		t.Errorf("assigned tickets = %d, want all %d", total, creates)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT user_id, COUNT(*) FROM tickets WHERE user_id IS NOT NULL GROUP BY user_id`)
	if err != nil {
		t.Fatalf("count assigned tickets: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var userID int64
		var count int
		if err := rows.Scan(&userID, &count); err != nil {
			t.Fatalf("scan assigned count: %v", err)
		}
		if userID != agentA && userID != agentB {
			t.Errorf("tickets assigned to %d, want only the active agents %d/%d", userID, agentA, agentB)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("count assigned tickets: %v", err)
	}
}
