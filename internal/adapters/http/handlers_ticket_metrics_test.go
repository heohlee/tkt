package httpadapter

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// assertNoDuplicateIDs fails when a document repeats an id attribute.
func assertNoDuplicateIDs(t *testing.T, body string) {
	t.Helper()
	seen := map[string]bool{}
	for _, m := range regexp.MustCompile(`id="([^"]+)"`).FindAllStringSubmatch(body, -1) {
		if seen[m[1]] {
			t.Fatalf("duplicate id %q in document", m[1])
		}
		seen[m[1]] = true
	}
}
func TestMetricsReturnHrefConstrainsToListOrigin(t *testing.T) {
	for _, tc := range [][3]string{
		{"empty", "", "/tickets"},
		{"absolute url", "https://evil.example/tickets?q=x", "/tickets"},
		{"foreign path", "/users?status=deactivated", "/tickets"},
		{"subpath", "/tickets/12", "/tickets"},
		{"recognized kept", "/tickets?state=new&priority=high&category_id=2&user_id=3&q=vpn&page=4", "/tickets?category_id=2&page=4&priority=high&q=vpn&state=new&user_id=3"},
		{"unknown dropped", "/tickets?q=x&evil=1&metrics_start=2026-01-01", "/tickets?q=x"},
		{"invalid dropped", "/tickets?state=garbage&category_id=abc&page=0&q=x", "/tickets?q=x"},
		// issue #265: the list's chosen order is a recognized list parameter
		// and must survive the metrics return round trip.
		{"sort priority kept", "/tickets?state=new&sort=priority", "/tickets?sort=priority&state=new"},
		{"sort urgency kept", "/tickets?sort=urgency", "/tickets?sort=urgency"},
		{"sort newest dropped", "/tickets?sort=newest", "/tickets"},
		{"sort garbage dropped", "/tickets?sort=garbage", "/tickets"},
		{"sort markup dropped", "/tickets?sort=<script>", "/tickets"},
	} {
		if got := metricsReturnHref(tc[1]); got != tc[2] {
			t.Fatalf("%s: metricsReturnHref(%q) = %q, want %q", tc[0], tc[1], got, tc[2])
		}
	}
}

// The dedicated /tickets/metrics page (issue #123 detail slice) on one harness:
// full/HX rendering, validation contracts with HX recovery, safe back/clear/
// hidden-return links, line-card structure with one View data table, and the
// admin/root-only authorization matrix.
func TestTicketMetricsHTTPDetailPage(t *testing.T) {
	h := newHarness(t)
	// One desk and one agent so the validation re-render can prove the selected
	// filter values survive, not just the two date inputs (issue #270).
	desk, err := h.desks.Create(t.Context(), *h.admin, "Support")
	if err != nil {
		t.Fatalf("create desk: %v", err)
	}
	agent := h.createUser(t, "Metrics Agent", "metrics-agent@tkt.test", "password123-12")
	deskOption := `<option value="` + strconv.FormatInt(desk.ID, 10) + `" selected>Support</option>`
	agentOption := `<option value="` + strconv.FormatInt(agent.ID, 10) + `" selected>Metrics Agent</option>`
	// Every validation error re-renders the SAME form the operator was editing
	// (issue #270): the parseable controls keep their submitted value instead of
	// collapsing to empty, and only a genuinely unparseable date degrades.
	for _, tc := range []struct {
		name     string
		query    string
		message  string
		retained []string
	}{
		{
			name: "malformed", query: "metrics_start=bad&metrics_end=2026-03-01", message: "YYYY-MM-DD",
			// The unparseable start has nothing to preserve; the end stays.
			retained: []string{`name="metrics_start" value=""`, `name="metrics_end" value="2026-03-01"`},
		},
		{
			name: "only start", query: "metrics_start=2026-03-01", message: "choose both metrics dates",
			retained: []string{`name="metrics_start" value="2026-03-01"`, `name="metrics_end" value=""`},
		},
		{
			name: "only end", query: "metrics_end=2026-03-01", message: "choose both metrics dates",
			retained: []string{`name="metrics_start" value=""`, `name="metrics_end" value="2026-03-01"`},
		},
		{
			name: "inverted",
			query: "metrics_start=2026-03-05&metrics_end=2026-03-01" +
				"&metrics_desk_id=" + strconv.FormatInt(desk.ID, 10) +
				"&metrics_agent_id=" + strconv.FormatInt(agent.ID, 10),
			message: "metrics end date must not be before the start date",
			// Both dates parse, so both survive, and the desk/agent selection is
			// preserved instead of resetting to "All".
			retained: []string{`name="metrics_start" value="2026-03-05"`, `name="metrics_end" value="2026-03-01"`, deskOption, agentOption},
		},
		{
			name: "bad group", query: "metrics_start=2026-03-01&metrics_end=2026-03-02&metrics_group=desks", message: "metrics workload group must be agent or desk",
			retained: []string{`name="metrics_start" value="2026-03-01"`, `name="metrics_end" value="2026-03-02"`},
		},
	} {
		rec := h.get(t, "/tickets/metrics?"+tc.query, true)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, `role="alert"`) || !strings.Contains(body, tc.message) || strings.Contains(body, "ticket-metrics-grid") {
			t.Fatalf("%s: HX validation must show %q with 200 and no stale results, got %d: %s", tc.name, tc.message, rec.Code, body)
		}
		for _, want := range tc.retained {
			if !strings.Contains(body, want) {
				t.Fatalf("%s: validation re-render must retain %q, got: %s", tc.name, want, body)
			}
		}
	}
	// Clear is a bare /tickets/metrics link, so following it resets the range to
	// the service default instead of re-submitting the rejected filter.
	invertedBody := h.get(t, "/tickets/metrics?metrics_start=2026-03-05&metrics_end=2026-03-01", true).Body.String()
	if !strings.Contains(invertedBody, `href="/tickets/metrics?return=%2Ftickets">Clear</a>`) {
		t.Fatalf("Clear must point at a bare /tickets/metrics: %s", invertedBody)
	}
	cleared := h.get(t, "/tickets/metrics", true)
	if cleared.Code != http.StatusOK || strings.Contains(cleared.Body.String(), `role="alert"`) || !strings.Contains(cleared.Body.String(), "ticket-metrics-grid") {
		t.Fatalf("Clear target must reload the default period without an alert: %d %s", cleared.Code, cleared.Body.String())
	}
	// Non-HX validation keeps the mapped 422 status in the full page shell.
	if shell := h.get(t, "/tickets/metrics?metrics_start=2026-03-01", false); shell.Code != http.StatusUnprocessableEntity || !strings.Contains(shell.Body.String(), `role="alert"`) || !strings.Contains(shell.Body.String(), "choose both metrics dates") {
		t.Fatalf("non-HX validation must return 422 in the full shell: %d %s", shell.Code, shell.Body.String())
	}
	if recovered := h.get(t, "/tickets/metrics?metrics_start=2026-03-01&metrics_end=2026-03-02", true); recovered.Code != http.StatusOK || !strings.Contains(recovered.Body.String(), "ticket-metrics-grid") {
		t.Fatalf("valid HX filter must recover the detail fragment: %d %s", recovered.Code, recovered.Body.String())
	}
	full := h.get(t, "/tickets/metrics?return=%2Ftickets%3Fstate%3Dnew%26q%3Dvpn%26page%3D2%26evil%3D1", false)
	if full.Code != http.StatusOK {
		t.Fatalf("full metrics = %d", full.Code)
	}
	body := full.Body.String()
	for _, want := range []string{
		`id="ticket-metrics-detail-content"`, "Ticket metrics", `href="/tickets?page=2&amp;q=vpn&amp;state=new">Back to tickets`,
		`<input type="hidden" name="return" value="/tickets?page=2&amp;q=vpn&amp;state=new">`,
		`href="/tickets/metrics?return=%2Ftickets%3Fpage%3D2%26q%3Dvpn%26state%3Dnew"`, "Timezone: UTC",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("full page must contain %q: %s", want, body)
		}
	}
	if strings.Contains(body, `id="tickets-screen"`) {
		t.Fatalf("full page must be the dedicated detail page, not the list: %s", body)
	}
	assertNoDuplicateIDs(t, body)
	// With a ticket inside the default window the line card renders the chart,
	// legend, precomputed totals, the partial-week marker, and its table view.
	h.seedTicket(t, "week ticket", nil)
	card := h.get(t, "/tickets/metrics", false)
	if card.Code != http.StatusOK {
		t.Fatalf("metrics page = %d", card.Code)
	}
	cardBody := card.Body.String()
	for _, want := range []string{
		`<h2>Created vs resolved</h2>`, "Weekly events within the selected period", "metrics-legend-created", "metrics-legend-resolved", "Created 1 · Resolved 0",
		`data-metrics-panel="table" hidden`, "<caption>Weekly ticket totals</caption>", `scope="col">Created`, `scope="col">Resolved`,
		`role="img"`, `class="metrics-line metrics-created"`, `class="metrics-line metrics-resolved"`, "Partial week",
	} {
		if !strings.Contains(cardBody, want) {
			t.Fatalf("line card must contain %q: %s", want, cardBody)
		}
	}
	// The dashboard completes with exactly five panels in order, each with the
	// Chart/Table switch and its own table; no card id may repeat.
	for i, title := range []string{"Created vs resolved", "Age of pending tickets", "Pending workload", "Resolution time distribution", "SLA attainment"} {
		if !strings.Contains(cardBody, ">"+title+"</h2>") {
			t.Fatalf("panel %d must render h2 %q", i, title)
		}
		if after := cardBody[strings.Index(cardBody, ">"+title+"</h2>"):]; strings.Count(after, "</section>") < 5-i-0 {
			t.Fatalf("panel %d (%s) must close before later panels", i, title)
		}
	}
	if got := strings.Count(cardBody, `<section class="ticket-metrics-card ticket-metrics-panel"`); got != 5 {
		t.Fatalf("exactly five dashboard panels, got %d", got)
	}
	if got := strings.Count(cardBody, `data-metrics-view="table"`); got != 5 {
		t.Fatalf("one table switch per panel, got %d", got)
	}
	assertNoDuplicateIDs(t, cardBody)
	if hx := h.get(t, "/tickets/metrics", true); hx.Code != http.StatusOK || strings.Contains(hx.Body.String(), "<html") || !strings.Contains(hx.Body.String(), `id="ticket-metrics-detail-content"`) {
		t.Fatalf("HX metrics must return only the detail fragment: %d %s", hx.Code, hx.Body.String())
	}
	if anonymous := doRequest(h.mux, h.mw, http.MethodGet, "/tickets/metrics", nil); anonymous.Code != http.StatusSeeOther {
		t.Errorf("anonymous status = %d, want the existing login redirect", anonymous.Code)
	}
	for _, role := range []domain.Role{domain.RoleUser, domain.RoleAgent} {
		actor := seedUserRole(t, h.store, string(role), string(role)+"@metrics.test", role)
		session := seedSession(t, h.store, actor.ID)
		for _, hxReq := range []bool{true, false} {
			headers := map[string]string{"Cookie": sessionCookie + "=" + session.ID}
			if hxReq {
				headers["HX-Request"] = "true"
			}
			rec := doRequest(h.mux, h.mw, http.MethodGet, "/tickets/metrics", headers)
			if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "ticket-metrics-grid") {
				t.Errorf("HX=%v role %q status = %d, want 403 without metrics content", hxReq, role, rec.Code)
			}
		}
	}
}

// sectionBody returns the markup of the card <section> whose h2 is title.
func sectionBody(t *testing.T, body, title string) string {
	t.Helper()
	for _, section := range strings.Split(body, "<section") {
		if strings.Contains(section, ">"+title+"</h2>") {
			return section
		}
	}
	t.Fatalf("no card section with h2 %q", title)
	return ""
}

// Empty dataset: each card answers with its distinct scope line and empty
// state, no chart frame renders, no statistics are fabricated, and all five
// table views stay reachable with their captions.
// Applying Metrics without touching the dates leaves "From" and "To" as they
// were, and the applied period, desk and groupings become the page URL so a
// reload, Back and a shared link show the same period (issue #545, S6). The
// form speaks the inclusive last day; the service's End is exclusive.
func TestTicketMetricsApplyKeepsThePeriodAndPutsItInTheURL(t *testing.T) {
	h := newHarness(t)
	desk, err := h.desks.Create(t.Context(), *h.admin, "Support")
	if err != nil {
		t.Fatalf("create desk: %v", err)
	}
	deskID := strconv.FormatInt(desk.ID, 10)
	deskOption := `<option value="` + deskID + `" selected>Support</option>`
	endValue := regexp.MustCompile(`name="metrics_end" value="([^"]*)"`)
	// The form submits every control, the grouping radios included; the
	// rendered "To" is fed back as the next Apply, as a browser does.
	end := "2026-03-10"
	for apply := 1; apply <= 3; apply++ {
		rec := h.get(t, "/tickets/metrics?return=%2Ftickets&metrics_start=2026-03-01&metrics_end="+end+
			"&metrics_desk_id="+deskID+"&metrics_agent_id=&metrics_group=agent&metrics_attainment_group=total", true)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, `name="metrics_start" value="2026-03-01"`) || !strings.Contains(body, deskOption) {
			t.Fatalf("apply %d: the form must keep From and the desk, got %d: %s", apply, rec.Code, body)
		}
		m := endValue.FindStringSubmatch(body)
		if m == nil || m[1] != "2026-03-10" {
			t.Fatalf("apply %d: To must stay 2026-03-10, got %v", apply, m)
		}
		end = m[1]
		if got, want := rec.Header().Get("HX-Push-Url"), "/tickets/metrics?metrics_desk_id="+deskID+"&metrics_end=2026-03-10&metrics_start=2026-03-01"; got != want {
			t.Fatalf("apply %d: HX-Push-Url = %q, want %q", apply, got, want)
		}
	}
	// A reload of the pushed URL shows the same period and desk.
	reload := h.get(t, "/tickets/metrics?metrics_desk_id="+deskID+"&metrics_end=2026-03-10&metrics_start=2026-03-01", false)
	if body := reload.Body.String(); reload.Code != http.StatusOK || !strings.Contains(body, `name="metrics_start" value="2026-03-01"`) ||
		!strings.Contains(body, `name="metrics_end" value="2026-03-10"`) || !strings.Contains(body, deskOption) {
		t.Fatalf("reload must show the same period and desk, got %d: %s", reload.Code, body)
	}
	// Non-default groupings and a list origin other than /tickets stay in the URL too.
	grouped := h.get(t, "/tickets/metrics?return=%2Ftickets%3Fstate%3Dnew&metrics_start=2026-03-01&metrics_end=2026-03-10&metrics_desk_id=&metrics_agent_id=&metrics_group=desk&metrics_attainment_group=priority", true)
	if got, want := grouped.Header().Get("HX-Push-Url"), "/tickets/metrics?metrics_attainment_group=priority&metrics_end=2026-03-10&metrics_group=desk&metrics_start=2026-03-01&return=%2Ftickets%3Fstate%3Dnew"; got != want {
		t.Fatalf("grouped HX-Push-Url = %q, want %q", got, want)
	}
	// An inverted range keeps its refusal and does not become the page URL.
	inverted := h.get(t, "/tickets/metrics?metrics_start=2026-03-05&metrics_end=2026-03-01", true)
	if body := inverted.Body.String(); !strings.Contains(body, "metrics end date must not be before the start date") ||
		!strings.Contains(body, `name="metrics_end" value="2026-03-01"`) || inverted.Header().Get("HX-Push-Url") != "" {
		t.Fatalf("inverted range must keep its refusal without a pushed URL, got %q: %s", inverted.Header().Get("HX-Push-Url"), body)
	}
}

func TestTicketMetricsHTTPCardScopesAndEmptyStates(t *testing.T) {
	h := newHarness(t)
	body := h.get(t, "/tickets/metrics", true).Body.String()
	for _, pair := range [][2]string{
		{"Created vs resolved", "Weekly events within the selected period"},
		{"Age of pending tickets", "Current pending workload · Time since creation"},
		{"Pending workload", "Current assignment · 0 pending tickets"},
		{"Resolution time distribution", "Resolved during the selected period"},
	} {
		section := sectionBody(t, body, pair[0])
		if h2 := strings.Index(section, ">"+pair[0]+"</h2>"); h2 < 0 || strings.Index(section, pair[1]) < h2 {
			t.Fatalf("card %q must carry scope %q right after its h2: %s", pair[0], pair[1], section)
		}
	}
	if !strings.Contains(body, "Pending workload: current") {
		t.Fatalf("top note must state the current pending workload scope: %s", body)
	}
	if got := strings.Count(body, "No results for selected period."); got != 2 {
		t.Fatalf("line + resolution cards must show the no-results message, got %d: %s", got, body)
	}
	// Three answers carry it: the Pending KPI card states the same absence the
	// age and workload cards state, so no card fabricates a zero backlog.
	if got := strings.Count(body, "No current pending tickets."); got != 3 {
		t.Fatalf("KPI + age + workload cards must show the current-pending message, got %d: %s", got, body)
	}
	if strings.Contains(body, "<svg") || strings.Contains(body, "90th percentile") {
		t.Fatalf("empty dataset must not render chart frames or fake zero stats: %s", body)
	}
	if got := strings.Count(body, `class="ticket-metrics-view-table" data-metrics-panel="table" hidden`); got != 5 {
		t.Fatalf("every card keeps its table view, got %d: %s", got, body)
	}
	for _, caption := range []string{
		"Weekly ticket totals",
		"Pending tickets by completed elapsed days",
		"Pending workload by current agent",
		"Resolution duration histogram",
	} {
		if !strings.Contains(body, caption) {
			t.Fatalf("table caption %q must stay reachable: %s", caption, body)
		}
	}
	assertNoDuplicateIDs(t, body)
}

// With pending work and one resolved ticket the age/workload/histogram charts
// render with real data. The grouping radios live INSIDE the workload card,
// stay form-associated with the filter form and include it in their HX
// request; desk grouping re-renders the workload view; the genuine unassigned
// identity keeps its neutral bar; stats show day units above the histogram.
func TestTicketMetricsHTTPPendingChartsAndWorkloadGrouping(t *testing.T) {
	h := newHarness(t)
	agent := h.createUser(t, "Ada <b>&", "agent-escape@metrics.test", "password123-12")
	h.seedTicket(t, "first pending", nil)
	second := h.seedTicket(t, "second pending", nil)
	h.assignTicket(t, second.ID, agent.ID)
	resolved := h.seedTicket(t, "resolved fast", nil)
	h.seedTransition(t, resolved.ID, domain.StateInProgress, "")
	h.seedTransition(t, resolved.ID, domain.StateResolved, "")
	body := h.get(t, "/tickets/metrics", false).Body.String()
	if strings.Contains(body, "No current pending tickets.") {
		t.Fatalf("pending work must render charts instead of the empty message: %s", body)
	}
	workload := sectionBody(t, body, "Pending workload")
	if !strings.Contains(workload, `class="ticket-metrics-group"`) || !strings.Contains(workload, "By agent") || !strings.Contains(workload, "By desk") {
		t.Fatalf("workload card must contain the grouping control: %s", workload)
	}
	for _, want := range []struct {
		sel  string
		want int
	}{
		{`name="metrics_group"`, 2}, {`name="metrics_attainment_group"`, 3}, {`form="ticket-metrics-filters"`, 5},
		{`hx-include="#ticket-metrics-filters"`, 5}, {`id="ticket-metrics-filters"`, 1},
	} {
		if got := strings.Count(body, want.sel); got != want.want {
			t.Fatalf("expected %d occurrences of %q, got %d: %s", want.want, want.sel, got, body)
		}
	}
	if formStart := strings.Index(body, `<form class="ticket-metrics-filters"`); strings.Contains(body[formStart:strings.Index(body[formStart:], "</form>")+formStart], "metrics_group") {
		t.Fatalf("grouping radios must not remain in the global filter toolbar")
	}
	if !strings.Contains(workload, `class="metrics-bar metrics-bar-unassigned"`) {
		t.Fatalf("genuinely unassigned bar must keep the neutral class: %s", workload)
	}
	if strings.Contains(body, "<b>") || !strings.Contains(body, "Ada &lt;b&gt;&amp;") {
		t.Fatalf("agent label must render escaped in the workload chart: %s", body)
	}
	// The mean, median and p90 moved into the KPI row (issue #393, S3), so the
	// three readings sit together above every chart.
	if !strings.Contains(body, "median 0.0 days · p90 0.0 days") {
		t.Fatalf("mean card must show median and p90 in day units: %s", body)
	}
	if stats, grid := strings.Index(body, "median 0.0 days · p90 0.0 days"), strings.Index(body, "ticket-metrics-grid"); stats < 0 || grid < 0 || stats > grid {
		t.Fatalf("the mean card must render above the chart grid: %s", body)
	}
	if !strings.Contains(body, "1 valid · 0 excluded") {
		t.Fatalf("samples/excluded line must stay visible below: %s", body)
	}
	assertNoDuplicateIDs(t, body)

	desk := h.get(t, "/tickets/metrics?metrics_group=desk", false).Body.String()
	if !strings.Contains(desk, "Pending workload by current desk") || !strings.Contains(desk, `form="ticket-metrics-filters" checked`) {
		t.Fatalf("desk grouping must re-render the workload view: %s", desk)
	}
}

// Resolved>0 with zero verifiable durations shows the not-enough-history
// message plus the exclusion count, never fabricated zero statistics. Rendered
// directly as the fragment because the real service cannot produce a resolved
// record without any verifiable duration.
func TestTicketMetricsTemplateNotEnoughHistoryState(t *testing.T) {
	h := newHarness(t)
	data := ticketMetricsDetailData{
		ticketMetricsData: ticketMetricsData{
			Metrics: application.TicketMetrics{WorkloadBy: "agent", Resolved: 2, Excluded: 2},
		},
		BackHref: "/tickets",
	}
	var buf bytes.Buffer
	if err := h.renderer.fragments.ExecuteTemplate(&buf, "ticket_metrics_detail_content", data); err != nil {
		t.Fatalf("render fragment: %v", err)
	}
	body := buf.String()
	if !strings.Contains(body, "Not enough historical data to calculate resolution times.") || !strings.Contains(body, "2 excluded") {
		t.Fatalf("not-enough-history message must carry the exclusion count: %s", body)
	}
	if strings.Contains(body, "90th percentile") {
		t.Fatalf("must not fabricate zero statistics: %s", body)
	}
	if got := strings.Count(body, `data-metrics-panel="table"`); got != 5 {
		t.Fatalf("table views stay reachable in every state, got %d: %s", got, body)
	}
}

// enableMetricsSLA turns SLA on through the real settings route so the create
// path freezes a commitment, using the shared settings form fixture.
func enableMetricsSLA(t *testing.T, h *harness) {
	t.Helper()
	form := slaPanelForm("80")
	form.Set("sla_enabled", "1")
	if rec := h.postForm(t, "/settings/sla", form, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("enable SLA: status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
}

// A ticket created in the period with a frozen commitment makes the SLA
// attainment panel render both milestone blocks with real counts and a visible
// denominator. A freshly created ticket has both milestones OPEN, so the rate
// reads 0% with zero decided — the exact case the denominator exists to keep
// from being misread as total failure.
func TestTicketMetricsHTTPAttainmentPanelCounts(t *testing.T) {
	h := newHarness(t)
	enableMetricsSLA(t, h)
	h.seedTicket(t, "committed", nil)
	section := sectionBody(t, h.get(t, "/tickets/metrics", true).Body.String(), "SLA attainment")
	for _, want := range []string{
		"Tickets created in the selected period that carry a frozen commitment",
		`name="metrics_attainment_group"`,
		"<h3>First response</h3>",
		"<h3>Resolution</h3>",
		"Met 0 · Breached 0 · Open 1",
		"Rate 0% (0 decided)",
		"SLA attainment by Total",
	} {
		if !strings.Contains(section, want) {
			t.Fatalf("attainment panel must contain %q: %s", want, section)
		}
	}
	if strings.Contains(section, "No tickets created in the selected period carry a frozen commitment.") {
		t.Fatalf("a committed cohort must not render the empty state: %s", section)
	}
	if strings.Contains(section, "without a frozen commitment are excluded") {
		t.Fatalf("no commitless created tickets here, so no exclusion note: %s", section)
	}
	if strings.Count(section, "checked") != 1 || !strings.Contains(section, `value="total"`) {
		t.Fatalf("default grouping must select total: %s", section)
	}
}

// With SLA disabled the created ticket freezes nothing, so the period has no
// commitment at all: the panel shows its empty state and the exclusion note,
// and renders NO milestone count or rate — the check is not vacuous because
// both the message and the absence of the count blocks are asserted.
func TestTicketMetricsHTTPAttainmentEmptyState(t *testing.T) {
	h := newHarness(t)
	h.seedTicket(t, "no commitment", nil)
	section := sectionBody(t, h.get(t, "/tickets/metrics", true).Body.String(), "SLA attainment")
	if !strings.Contains(section, "No tickets created in the selected period carry a frozen commitment.") {
		t.Fatalf("empty period must render the attainment empty state: %s", section)
	}
	if !strings.Contains(section, "without a frozen commitment are excluded from these rates (1)") {
		t.Fatalf("empty state must explain the excluded commitless tickets: %s", section)
	}
	for _, absent := range []string{"ticket-metrics-attainment-milestone", "Rate ", "ticket-metrics-attainment-row"} {
		if strings.Contains(section, absent) {
			t.Fatalf("empty period must not render %q: %s", absent, section)
		}
	}
}

// The attainment grouping fails soft like the list sort: an empty or unknown
// value selects total, never an error, and the dashboard still renders.
func TestTicketMetricsHTTPAttainmentGroupingFailsSoft(t *testing.T) {
	h := newHarness(t)
	for _, query := range []string{"", "?metrics_attainment_group=", "?metrics_attainment_group=bogus"} {
		rec := h.get(t, "/tickets/metrics"+query, true)
		if rec.Code != http.StatusOK {
			t.Fatalf("query %q status = %d, want 200", query, rec.Code)
		}
		body := rec.Body.String()
		if strings.Contains(body, `role="alert"`) || !strings.Contains(body, "ticket-metrics-grid") {
			t.Fatalf("query %q must render the dashboard without an alert: %s", query, body)
		}
		section := sectionBody(t, body, "SLA attainment")
		if strings.Count(section, "checked") != 1 || !strings.Contains(section, `value="total"`) {
			t.Fatalf("query %q must select the total grouping: %s", query, section)
		}
	}
}

// Switching the grouping changes the table rows: total is one row, priority is
// always the four canonical groups (empty ones included), category only the
// categories present, ordered by name. Two committed tickets in two categories
// give the category view two rows.
func TestTicketMetricsHTTPAttainmentGroupingRows(t *testing.T) {
	h := newHarness(t)
	enableMetricsSLA(t, h)
	h.seedTicket(t, "bugs committed", nil)
	ops, err := h.categories.Create(t.Context(), "Operations")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.publishWorkflow(t, ops.ID, simplePersonStepDef())
	h.seedTicket(t, "ops committed", func(in *application.CreateTicketInput) {
		in.CategoryID = ops.ID
		in.Priority = domain.PriorityHigh
	})

	total := sectionBody(t, h.get(t, "/tickets/metrics", true).Body.String(), "SLA attainment")
	if got := strings.Count(total, "ticket-metrics-attainment-row"); got != 1 {
		t.Fatalf("total grouping must render one row, got %d: %s", got, total)
	}

	priority := sectionBody(t, h.get(t, "/tickets/metrics?metrics_attainment_group=priority", true).Body.String(), "SLA attainment")
	if got := strings.Count(priority, "ticket-metrics-attainment-row"); got != 4 {
		t.Fatalf("priority grouping must render four canonical rows, got %d: %s", got, priority)
	}
	for _, label := range []string{">Critical<", ">High<", ">Medium<", ">Low<"} {
		if !strings.Contains(priority, label) {
			t.Fatalf("priority grouping must render %q: %s", label, priority)
		}
	}
	if strings.Count(priority, "checked") != 1 || !strings.Contains(priority, `value="priority"`) {
		t.Fatalf("priority grouping must be selected: %s", priority)
	}

	category := sectionBody(t, h.get(t, "/tickets/metrics?metrics_attainment_group=category", true).Body.String(), "SLA attainment")
	if got := strings.Count(category, "ticket-metrics-attainment-row"); got != 2 {
		t.Fatalf("category grouping must render the two present categories, got %d: %s", got, category)
	}
	for _, label := range []string{">Bugs<", ">Operations<"} {
		if !strings.Contains(category, label) {
			t.Fatalf("category grouping must render %q: %s", label, category)
		}
	}
}

// The redesigned dashboard (issue #393, S3) leads with five headline figures.
// Each card states the derived context the service's numbers allow — unassigned
// share of the pending backlog, the week count, the net of created minus
// resolved, the median/p90 next to the mean, and the SLA rates with their
// decided denominator — and an absence is prose, never a fabricated zero.
func TestTicketMetricsHTTPDashboardKPIs(t *testing.T) {
	h := newHarness(t)
	h.seedTicket(t, "pending one", nil)
	assigned := h.seedTicket(t, "pending two", nil)
	h.assignTicket(t, assigned.ID, h.createUser(t, "KPI Agent", "kpi-agent@metrics.test", "password123-12").ID)
	resolved := h.seedTicket(t, "resolved one", nil)
	h.seedTransition(t, resolved.ID, domain.StateInProgress, "")
	h.seedTransition(t, resolved.ID, domain.StateResolved, "")
	body := h.get(t, "/tickets/metrics", false).Body.String()
	if got := strings.Count(body, `class="ticket-metrics-card"`); got != 5 {
		t.Fatalf("exactly five KPI cards, got %d: %s", got, body)
	}
	order := []string{">Pending<", ">Created<", ">Resolved<", ">Mean resolution<", ">SLA · first response<"}
	last := -1
	for _, label := range order {
		at := strings.Index(body, label)
		if at < 0 {
			t.Fatalf("KPI label %q missing: %s", label, body)
		}
		if at < last {
			t.Fatalf("KPI label %q is out of order: %s", label, body)
		}
		last = at
	}
	for _, want := range []string{
		"1 unassigned · 50% of pending",
		" weeks in the period",
		// html/template escapes the sign it would otherwise read as a protocol: the
		// browser renders "net +2" from the escaped bytes.
		"net &#43;2",
		"median 0.0 days · p90 0.0 days",
		// SLA stays off in this fixture, so the card states the absence.
		"No frozen commitments in the period.",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("KPI row must carry %q: %s", want, body)
		}
	}
	// With a frozen commitment the SLA card leads with the first response rate
	// and states the decided denominator plus the resolution rate.
	enableMetricsSLA(t, h)
	h.seedTicket(t, "committed after SLA", nil)
	committed := h.get(t, "/tickets/metrics", false).Body.String()
	sla := committed[strings.Index(committed, ">SLA · first response<"):]
	if !strings.Contains(sla[:strings.Index(sla, "</div></div>")], ">0%<") || !strings.Contains(sla[:strings.Index(sla, "</div></div>")], "0 decided · resolution 0%") {
		t.Fatalf("SLA card must render the rate and its denominator: %s", sla[:600])
	}
}

// Every chart section carries the Chart/Table view switch (issue #393, S4):
// the chart stays the default view, the same values stay in the DOM as a table
// one click away, and the table panel is hidden so both copies never render at
// once. Without scripting the stylesheet reveals the table instead.
func TestTicketMetricsHTTPChartTableToggles(t *testing.T) {
	h := newHarness(t)
	h.seedTicket(t, "switch ticket", nil)
	body := h.get(t, "/tickets/metrics", false).Body.String()
	for _, want := range []struct {
		sel  string
		want int
	}{
		{`role="group" aria-label="View data"`, 5},
		{`data-metrics-view="chart" aria-pressed="true">Chart</button>`, 5},
		{`data-metrics-view="table" aria-pressed="false">Table</button>`, 5},
		{`class="ticket-metrics-view-chart" data-metrics-panel="chart"`, 5},
		{`class="ticket-metrics-view-table" data-metrics-panel="table" hidden`, 5},
		// SLA stays off in this fixture, so its empty cohort renders the empty
		// state in place of a zeroed table.
		{"<table>", 4},
	} {
		if got := strings.Count(body, want.sel); got != want.want {
			t.Fatalf("expected %d occurrences of %q, got %d: %s", want.want, want.sel, got, body)
		}
	}
	// Each switch sits in its own panel header, above the chart it controls.
	for _, title := range []string{"Created vs resolved", "Age of pending tickets", "Pending workload", "Resolution time distribution", "SLA attainment"} {
		section := sectionBody(t, body, title)
		h2 := strings.Index(section, ">"+title+"</h2>")
		view := strings.Index(section, `data-metrics-view="chart"`)
		if h2 < 0 || view < h2 {
			t.Fatalf("panel %q must carry the view switch after its heading: %s", title, section)
		}
	}
	// The table view holds the values the chart draws: the weekly table repeats
	// the chart's totals for the single seeded ticket.
	weekly := sectionBody(t, body, "Created vs resolved")
	if !strings.Contains(weekly, "Created 1 · Resolved 0") {
		t.Fatalf("weekly chart totals must stay visible: %s", weekly)
	}
	table := weekly[strings.Index(weekly, `data-metrics-panel="table"`):]
	if !strings.Contains(table, "<caption>Weekly ticket totals</caption>") {
		t.Fatalf("weekly table must keep its caption: %s", table)
	}
}

// The SLA attainment section gains its own inline SVG (issue #393, S4): one row
// per group with the two milestone bars, a met/breached/open legend, and its
// values repeated in the table view. A period with no commitment renders the
// empty state instead of an empty chart frame.
func TestTicketMetricsHTTPAttainmentChart(t *testing.T) {
	h := newHarness(t)
	enableMetricsSLA(t, h)
	h.seedTicket(t, "chart committed", nil)
	section := sectionBody(t, h.get(t, "/tickets/metrics", false).Body.String(), "SLA attainment")
	if !strings.Contains(section, "ticket-metrics-chart ticket-metrics-attainment") {
		t.Fatalf("attainment section must render its inline SVG: %s", section)
	}
	for _, want := range []string{"metrics-att-track", "metrics-att-open", "1 ticket</text>", ">0%</text>"} {
		if !strings.Contains(section, want) {
			t.Fatalf("attainment chart must carry %q: %s", want, section)
		}
	}
	for _, key := range []string{">Met<", ">Breached<", ">Open<"} {
		if !strings.Contains(section, key) {
			t.Fatalf("attainment chart must carry its %q legend: %s", key, section)
		}
	}
	// The same counts stay in the table view.
	table := section[strings.Index(section, `data-metrics-panel="table"`):]
	if !strings.Contains(table, "SLA attainment by Total") || !strings.Contains(table, "ticket-metrics-attainment-row") {
		t.Fatalf("attainment table must hold the same values: %s", table)
	}
	// No commitment in the period: the empty state replaces the chart frame.
	empty := sectionBody(t, h.get(t, "/tickets/metrics?metrics_start=2020-01-06&metrics_end=2020-01-13", false).Body.String(), "SLA attainment")
	if strings.Contains(empty, "ticket-metrics-chart ticket-metrics-attainment") || strings.Contains(empty, "metrics-att-track") || !strings.Contains(empty, "No tickets created in the selected period carry a frozen commitment.") {
		t.Fatalf("an empty cohort must render the empty state, not a chart: %s", empty)
	}
}

// An Apply that would push the URL the page already shows adds no history
// entry (issue #545): three identical Applies must not need three Backs.
func TestTicketMetricsApplyOfTheCurrentURLPushesNothing(t *testing.T) {
	h := newHarness(t)
	applied := "/tickets/metrics?metrics_end=2026-03-10&metrics_start=2026-03-01"
	apply := func(current string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/tickets/metrics?return=%2Ftickets&metrics_start=2026-03-01&metrics_end=2026-03-10&metrics_desk_id=&metrics_agent_id=&metrics_group=agent&metrics_attainment_group=total", nil)
		req.Header.Set("Cookie", sessionCookie+"="+h.adminSession.ID)
		req.Header.Set("HX-Request", "true")
		req.Header.Set("HX-Current-URL", current)
		rec := httptest.NewRecorder()
		h.mw.Wrap(h.mux).ServeHTTP(rec, req)
		return rec
	}
	if rec := apply("http://example.test" + applied); rec.Code != http.StatusOK || rec.Header().Get("HX-Push-Url") != "" {
		t.Fatalf("re-applying the current URL must push nothing, got %d %q", rec.Code, rec.Header().Get("HX-Push-Url"))
	}
	if got := apply("http://example.test/tickets/metrics").Header().Get("HX-Push-Url"); got != applied {
		t.Fatalf("a changed view must still be pushed, got %q", got)
	}
}
