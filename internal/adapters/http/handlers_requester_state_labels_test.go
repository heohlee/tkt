package httpadapter

import (
	"strings"
	"testing"

	"github.com/heohlee/tkt/internal/domain"
	"github.com/heohlee/tkt/internal/i18n"
)

// TestStateLabelOneVocabularyAllStates pins the single state vocabulary (issue
// #542, which supersedes the per-audience labels of #334): every state has one
// label, the catalogue's label.state.<state>, in English and Spanish, and no
// catalogue carries a requester-only state label any more.
func TestStateLabelOneVocabularyAllStates(t *testing.T) {
	cases := map[string]map[domain.State]string{
		i18n.Default: {
			domain.StateNew:        "New",
			domain.StateInProgress: "In Progress",
			domain.StateResolved:   "Resolved",
			domain.StateClosed:     "Closed",
			domain.StateCancelled:  "Cancelled",
		},
		"es": {
			domain.StateNew:        "Nuevo",
			domain.StateInProgress: "En curso",
			domain.StateResolved:   "Resuelto",
			domain.StateClosed:     "Cerrado",
			domain.StateCancelled:  "Cancelado",
		},
	}
	for locale, labels := range cases {
		tr := i18n.New(locale)
		for state, want := range labels {
			badge := newStateBadge(tr, state)
			if badge.State != string(state) || badge.Label != want {
				t.Errorf("%s badge for %s = %q/%q, want class %q label %q", locale, state, badge.State, badge.Label, state, want)
			}
			if _, ok := tr.Lookup("label.state.requester." + string(state)); ok {
				t.Errorf("%s catalogue still carries a requester-only label for %s", locale, state)
			}
		}
	}
}

// TestRequesterListAndDetailAgreeForEveryState renders the requester's list
// rows for every state the list can place and asserts each badge carries the
// one shared label (issue #542; list placement from #411). Cancelled tickets
// are in no requester section, so their badge must not render there.
func TestRequesterListAndDetailAgreeForEveryState(t *testing.T) {
	list := fixtureListData()
	list.CurrentUser = domain.User{ID: 2, Role: domain.RoleUser}
	row := func(i int, s domain.State) ticketRow {
		return ticketRow{Ticket: domain.Ticket{ID: int64(i), Number: i, Title: "T", State: s, Priority: domain.PriorityMedium, CreatedAt: goldenT0, UpdatedAt: goldenT0}}
	}
	// The Needs-your-action rows are named by their own label (held) or their
	// confirmation question (resolved), never by a second state badge, so the
	// badge ladder is pinned on the rows that carry one.
	list.Action = ticketListData{Tickets: []ticketRow{row(3, domain.StateInProgress), row(6, domain.StateResolved)}, Total: 2, Page: 1, Pages: 1}
	list.Open = ticketListData{Tickets: []ticketRow{row(1, domain.StateNew), row(4, domain.StateInProgress)}, Total: 2, Page: 1, Pages: 1}
	list.Closed = ticketListData{Tickets: []ticketRow{row(5, domain.StateClosed)}, Total: 1, Page: 1, Pages: 1}
	list.Tickets = list.Open.Tickets
	body := renderGolden(t, "tickets_index", "user_ticket_list", list, true)
	for _, span := range []string{`<span class="badge new">New</span>`, `<span class="badge in_progress">In Progress</span>`, `<span class="badge closed">Closed</span>`} {
		if !strings.Contains(body, span) {
			t.Errorf("requester list must render %s: %.600s", span, body)
		}
	}
	for _, gone := range []string{"Received", "In progress<"} {
		if strings.Contains(body, gone) {
			t.Errorf("requester list must not use the retired label %q: %.600s", gone, body)
		}
	}
	if strings.Contains(body, `<span class="badge cancelled">`) {
		t.Errorf("a cancelled ticket is in no requester section, so its badge must not render: %.600s", body)
	}
}
