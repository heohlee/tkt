package sqlite

import (
	"strings"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// createdTiebreak is the shared D2 created/id tiebreak: newest first by
// creation with a stable id DESC so page boundaries never overlap.
// created_at is ISO-8601 UTC TEXT (D7), which sorts lexicographically in
// chronological order. Every ordering composes this one fragment so the
// tiebreak cannot drift between paths.
const createdTiebreak = "t.created_at DESC, t.id DESC"

// orderByCreatedDesc is the deterministic list ordering (D2).
const orderByCreatedDesc = "ORDER BY " + createdTiebreak

// orderByPriorityDesc is the D11 priority ordering: critical(4) > high(3) >
// medium(2) > low(1) via the shared CASE fragment, with the created/id
// tiebreak kept so priority-sorted pages stay stable and non-overlapping.
const orderByPriorityDesc = "ORDER BY " + priorityOrderCASE + " DESC, " + createdTiebreak

// priorityOrderCASE ranks priorities for SQL ordering (D11): critical=4,
// high=3, medium=2, low=1. It is the single shared SQL fragment constant in
// the adapter — no schema duplication, CHECK keeps values honest. The
// list/search ports currently order by created_at DESC, id DESC (D2), so no
// live query references the fragment yet; it is the shared constant the
// priority-sort path uses once a sort key exists.
const priorityOrderCASE = "CASE t.priority WHEN 'critical' THEN 4 WHEN 'high' THEN 3 WHEN 'medium' THEN 2 WHEN 'low' THEN 1 ELSE 0 END"

// slaResponseAchieved is the first-response milestone achievement predicate
// (issue #211): a public staff comment exists. It wraps the milestone
// semantics shared with the SLA store (slaFirstResponseWhere) in the EXISTS
// shape an ORDER BY expression needs — never a second copy of the rule.
const slaResponseAchieved = "EXISTS (SELECT 1 FROM comments WHERE ticket_id = t.id AND " + slaFirstResponseWhere + ")"

// slaOutstandingDeadlineCASE is the urgency order key (issue #211, PR 4):
// the due instant of the FIRST NOT-ACHIEVED milestone. A ticket that is not
// open has nothing outstanding, so closed work stays last even with an
// already-past due. An open ticket never has a standing resolution: a reopen
// voids it (issue #542, slaStandingResolutionAt), so once its response is
// achieved the resolution deadline governs. The migration's DEFAULT is the
// empty string, which counts as absent via NULLIF, and NULL (no frozen row)
// also sorts last. Ordering the instants ASC surfaces the ticket that must be
// worked next.
const slaOutstandingDeadlineCASE = "CASE" +
	" WHEN t.state NOT IN ('new','in_progress') THEN NULL" +
	" WHEN NOT " + slaResponseAchieved + " THEN NULLIF(s.due_first_response_at,'')" +
	" ELSE NULLIF(s.due_resolve_at,'') END"

// orderByUrgency is the SLA urgency ordering (issue #211, PR 4): the
// outstanding deadline ASC with nothing-outstanding tickets last, then the
// D11 priority rank DESC and the D2 created/id tiebreak. The priority rank
// is already urgency's tiebreak, so SortByUrgency wins when both flags are
// set.
const orderByUrgency = "ORDER BY " + slaOutstandingDeadlineCASE + " IS NULL, " + slaOutstandingDeadlineCASE + " ASC, " + priorityOrderCASE + " DESC, " + createdTiebreak

// orderBy returns the ORDER BY clause for q: the SLA urgency ordering when
// SortByUrgency is set (its documented precedence), else the D11 priority
// ordering when SortByPriority is set, else the deterministic D2
// newest-first order.
func orderBy(q application.TicketQuery) string {
	if q.SortByUrgency {
		return orderByUrgency
	}
	if q.SortByPriority {
		return orderByPriorityDesc
	}
	return orderByCreatedDesc
}

// listFrom returns the FROM clause for q. The ticket_sla join is injected
// ONLY for the urgency ordering — every other path keeps the bare tickets
// table and is byte-identical to before.
func listFrom(q application.TicketQuery) string {
	if q.SortByUrgency {
		return "tickets t LEFT JOIN ticket_sla s ON s.ticket_id = t.id"
	}
	return "tickets t"
}

// claimableStateGuard is the SQL rendering of domain.ClosedStates(): a ticket
// that has left the workflow for a terminal state is never claimable, even if
// a stale active run survived the terminal transition (issue #256). Deriving
// the state list from the domain keeps this predicate and domain.IsClosed from
// drifting. It lives in the claimable predicate itself because claimability is
// only meaningful for a non-terminal ticket — this protects BOTH the explicit
// claimable section and the claimable arm of ScopeAssignedOrClaimable (whose
// assigned arm intentionally keeps showing a terminal ticket assigned to the
// actor).
var claimableStateGuard = func() string {
	states := domain.ClosedStates()
	placeholders := make([]string, 0, len(states))
	for _, s := range states {
		placeholders = append(placeholders, "'"+string(s)+"'")
	}
	return "t.state NOT IN (" + strings.Join(placeholders, ",") + ")"
}()

// claimableClause is the existing READ-only claim exception: an active run's
// current pinned step is assign_to_desk[claim] on a desk containing actorID.
// A terminal ticket state is never claimable (claimableStateGuard, issue
// #256).
func claimableClause(actorID int64) (string, []any) {
	return `EXISTS (
		SELECT 1 FROM ticket_workflow_runs r
		JOIN workflow_versions wv ON wv.id = t.workflow_version_id
		WHERE r.ticket_id = t.id AND r.status = 'active'
		  AND ` + claimableStateGuard + `
		  AND wv.category_id = t.category_id
		  AND json_extract(wv.steps_json, '$[' || r.current_step_index || '].type') = 'assign_to_desk'
		  AND json_extract(wv.steps_json, '$[' || r.current_step_index || '].assign_to_desk.strategy') = 'claim'
		  AND CAST(json_extract(wv.steps_json, '$[' || r.current_step_index || '].assign_to_desk.desk_id') AS INTEGER) IN (
			SELECT dm.desk_id FROM desk_members dm WHERE dm.user_id = ?
		)
	)`, []any{actorID}
}

// ticketDeskExpr is the SQL rendering of the ticket's desk (issue #543): the
// desk the Desk property of the ticket detail names (handledDeskFor). It is the
// desk of the assign_to_desk step the run currently rests on — a pending claim,
// or the claim step a cancelled or detached run stopped at, read through the
// ticket's pin or, once a reopen detached it (issue #542), through the version
// the run recorded — else the desk of the latest workflow_assignment audit row,
// the one row that carries a desk (a claim and the automatic least-loaded route
// both write it). A manual assignment never changes it. A ticket no workflow
// ever routed has no desk (NULL), so nobody is its desk teammate.
const ticketDeskExpr = `COALESCE(
	(SELECT CAST(json_extract(dv.steps_json, '$[' || dr.current_step_index || '].assign_to_desk.desk_id') AS INTEGER)
		FROM ticket_workflow_runs dr
		JOIN workflow_versions dv ON dv.id = COALESCE(t.workflow_version_id, dr.workflow_version_id)
		WHERE dr.ticket_id = t.id
		  AND json_extract(dv.steps_json, '$[' || dr.current_step_index || '].type') = 'assign_to_desk'),
	(SELECT da.desk_id FROM audit_events da
		WHERE da.ticket_id = t.id AND da.action = 'workflow_assignment' AND da.desk_id IS NOT NULL
		ORDER BY da.created_at DESC, da.id DESC LIMIT 1))`

// deskTeammateClause is the desk arm of the agent read scope (issue #543): the
// actor is an ACTIVE member of the ticket's desk (ticketDeskExpr), whoever the
// ticket is assigned to and whatever its state. Membership and the account's
// active flag are read in the same statement, so removing somebody from the
// desk or deactivating them ends the access at once.
func deskTeammateClause(actorID int64) (string, []any) {
	return `EXISTS (
		SELECT 1 FROM desk_members tm JOIN users tu ON tu.id = tm.user_id
		WHERE tm.user_id = ? AND tu.active = 1 AND tm.desk_id = ` + ticketDeskExpr + `
	)`, []any{actorID}
}

// requesterNeedsActionClause is the requester's "Needs your action" section
// (issue #411, S8): an active ticket held for the requester's reply, OR a
// resolved ticket awaiting their confirmation. Both halves are literal, the
// states travel as bound parameters, and the OR is wrapped in one pair of
// parentheses so buildTicketWhere can only ever append it with AND — a bare OR
// would let the predicate escape the actor scope and expose another
// requester's tickets. It is a clause of its own because States and OnHold
// express only conjunctions.
func requesterNeedsActionClause() (string, []any) {
	active := []domain.State{domain.StateNew, domain.StateInProgress}
	placeholders := make([]string, 0, len(active))
	args := make([]any, 0, len(active)+1)
	for _, state := range active {
		placeholders = append(placeholders, "?")
		args = append(args, string(state))
	}
	args = append(args, string(domain.StateResolved))
	return "((t.state IN (" + strings.Join(placeholders, ",") + ") AND t.on_hold_since IS NOT NULL) OR t.state = ?)", args
}

// scopeClause returns the actor-scope WHERE fragment from q (ticket-access
// spec): requester = self for ScopeOwned, assignee = self for ScopeAssigned,
// the full queue for ScopeAll, the agent assignment scope (self, unassigned,
// or a desk teammate's ticket) for ScopeAssignable, the agent read scope
// (self, claim pending on one of the actor's desks, or a desk teammate's
// ticket, issue #543) for ScopeAssignedOrClaimable, and an impossible
// predicate for ScopeNone — the zero value fails closed, so an unscoped query
// can never leak rows.
func scopeClause(q application.TicketQuery) (string, []any) {
	switch q.Scope {
	case application.ScopeOwned:
		return "t.requester_user_id = ?", []any{q.ActorID}
	case application.ScopeAssigned:
		return "t.user_id = ?", []any{q.ActorID}
	case application.ScopeAssignable:
		teammate, args := deskTeammateClause(q.ActorID)
		return "(t.user_id = ? OR t.user_id IS NULL OR " + teammate + ")", append([]any{q.ActorID}, args...)
	case application.ScopeAssignedOrClaimable:
		// The claimable arm is kept although a pending claim's desk IS the
		// ticket's desk: it is the documented claim exception, and it proves the
		// claim through the pin alone, exactly as the claimable section does.
		claimable, args := claimableClause(q.ActorID)
		teammate, teamArgs := deskTeammateClause(q.ActorID)
		args = append([]any{q.ActorID}, args...)
		return "(t.user_id = ? OR " + claimable + " OR " + teammate + ")", append(args, teamArgs...)
	case application.ScopeAll:
		return "", nil
	default:
		return "0 = 1", nil
	}
}

// buildTicketWhere composes the AND filter clauses from q (ticket-search
// spec): actor scope first (the base restriction), then state, priority,
// category, and assigned user. An empty filter set returns only the scope
// restriction — never a plain full-table list. The FTS text clause (0002)
// is added here by the search store.
func buildTicketWhere(q application.TicketQuery) (string, []any) {
	var clauses []string
	var args []any
	if clause, scopeArgs := scopeClause(q); clause != "" {
		clauses = append(clauses, clause)
		args = append(args, scopeArgs...)
	}
	if q.State != nil {
		clauses = append(clauses, "t.state = ?")
		args = append(args, string(*q.State))
	}
	if len(q.States) > 0 {
		states := make([]string, 0, len(q.States))
		for _, state := range q.States {
			states = append(states, "?")
			args = append(args, string(state))
		}
		clauses = append(clauses, "t.state IN ("+strings.Join(states, ",")+")")
	}
	if q.Section == application.TicketSectionPersonal {
		clauses = append(clauses, "t.user_id = ?")
		args = append(args, q.ActorID)
	}
	if q.Section == application.TicketSectionClaimable {
		claimable, claimArgs := claimableClause(q.ActorID)
		clauses = append(clauses, "t.user_id IS NULL", claimable)
		args = append(args, claimArgs...)
	}
	// "Assigned to teammates" (issue #543): the tickets of the actor's desks
	// that somebody else holds. Unassigned and own tickets belong to the other
	// two sections, so the three never list one ticket twice.
	if q.Section == application.TicketSectionTeammates {
		teammate, teamArgs := deskTeammateClause(q.ActorID)
		clauses = append(clauses, "t.user_id IS NOT NULL", "t.user_id <> ?", teammate)
		args = append(args, q.ActorID)
		args = append(args, teamArgs...)
	}
	if q.Priority != nil {
		clauses = append(clauses, "t.priority = ?")
		args = append(args, string(*q.Priority))
	}
	if q.CategoryID != nil {
		clauses = append(clauses, "t.category_id = ?")
		args = append(args, *q.CategoryID)
	}
	if q.UserID != nil {
		clauses = append(clauses, "t.user_id = ?")
		args = append(args, *q.UserID)
	}
	if q.Unassigned {
		clauses = append(clauses, "t.user_id IS NULL")
	}
	if q.OnHold {
		clauses = append(clauses, "t.on_hold_since IS NOT NULL")
	}
	// The requester's open section excludes the on-hold work the action section
	// already listed, so one ticket is never shown twice (issue #411).
	if q.NotOnHold {
		clauses = append(clauses, "t.on_hold_since IS NULL")
	}
	// The requester's "Needs your action" section (issue #411, S8): the active
	// work held for their reply OR a resolved ticket awaiting their
	// confirmation. It is a literal predicate of its own because States and
	// OnHold cannot express an OR, and the whole OR stays parenthesized so it
	// ANDs with the own-ticket scope clause instead of escaping it.
	if q.RequesterNeedsAction {
		clause, needsArgs := requesterNeedsActionClause()
		clauses = append(clauses, clause)
		args = append(args, needsArgs...)
	}
	// Text clause (FTS5, 0002): tickets whose TITLE rowid matches the
	// D4-tokenized, title-scoped expression, OR whose exact ticket number
	// (TKT-N) matches one of the extracted IDs — the search box scope is
	// ID or title only. Empty text adds no clause — a plain filter list.
	// The clause is shared by list, count, chips, and search queries so
	// pagination boundaries and chip counts always reflect the same
	// filtered set.
	var textOR []string
	if q.Text != "" {
		textOR = append(textOR, "t.id IN (SELECT rowid FROM tickets_fts WHERE tickets_fts MATCH ?)")
		args = append(args, q.Text)
	}
	if len(q.Numbers) > 0 {
		nums := make([]string, 0, len(q.Numbers))
		for _, n := range q.Numbers {
			nums = append(nums, "?")
			args = append(args, n)
		}
		textOR = append(textOR, "t.number IN ("+strings.Join(nums, ",")+")")
	}
	if len(textOR) > 0 {
		clauses = append(clauses, "("+strings.Join(textOR, " OR ")+")")
	}
	if len(clauses) == 0 {
		return "", nil
	}
	return "WHERE " + strings.Join(clauses, " AND "), args
}
