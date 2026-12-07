package httpadapter

import (
	"context"
	"encoding/csv"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// The CSV downloads (issue #409, specs S20-S27). These cases go through the
// real routes, the real middleware and the real services, so what they prove is
// what a browser would receive.

// getCSV performs an authenticated GET and parses the body as CSV, stripping
// the byte-order mark Excel needs.
func getCSV(t *testing.T, rec *httptest.ResponseRecorder) [][]string {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.HasPrefix(body, "\ufeff") {
		t.Fatal("the response has no UTF-8 byte-order mark, so Excel would mangle accented text")
	}
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(body, "\ufeff"))).ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v\n%s", err, body)
	}
	return rows
}

func (h *harness) getAs(t *testing.T, path, session string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Cookie", sessionCookie+"="+session)
	rec := httptest.NewRecorder()
	h.mw.Wrap(h.mux).ServeHTTP(rec, req)
	return rec
}

// S26: the response must present itself as a downloadable CSV file.
func TestTicketExportIsADownloadableCSVFile(t *testing.T) {
	h := newHarness(t)
	h.seedTicket(t, "printer down", nil)

	rec := h.get(t, "/tickets/export.csv", false)
	if got := rec.Header().Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Errorf("Content-Type = %q, want a UTF-8 CSV", got)
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.Contains(got, "attachment") || !strings.Contains(got, "tickets.csv") {
		t.Errorf("Content-Disposition = %q, want an attachment named tickets.csv", got)
	}
	rows := getCSV(t, rec)
	if len(rows) < 2 {
		t.Fatalf("rows = %v, want a header and at least one ticket", rows)
	}
	if len(rows[0]) != len(ticketExportColumns) {
		t.Fatalf("header = %v, want %d columns", rows[0], len(ticketExportColumns))
	}
}

// S26: accented Spanish text must survive the round trip unchanged.
func TestTicketExportKeepsAccentedText(t *testing.T) {
	h := newHarness(t)
	h.seedTicket(t, "La impresión está rota", nil)

	rows := getCSV(t, h.get(t, "/tickets/export.csv", false))
	if !strings.Contains(rows[1][1], "La impresión está rota") {
		t.Fatalf("title = %q, want the accented title unchanged", rows[1][1])
	}
}

// S21: the list shows ten rows per page; the export must carry every match.
func TestTicketExportCarriesEveryMatchNotOnePage(t *testing.T) {
	h := newHarness(t)
	const count = application.PageSize + 7
	for i := 0; i < count; i++ {
		h.seedTicket(t, "bulk ticket", nil)
	}

	rows := getCSV(t, h.get(t, "/tickets/export.csv", false))
	if got := len(rows) - 1; got != count {
		t.Fatalf("exported %d tickets, want %d", got, count)
	}
}

// S23: the file must agree with the screen, so the list filters apply.
func TestTicketExportHonoursTheListFilters(t *testing.T) {
	h := newHarness(t)
	h.seedTicket(t, "keep me", nil)
	other := h.seedTicket(t, "filtered out", nil)
	h.seedTransition(t, other.ID, domain.StateInProgress, "")

	rows := getCSV(t, h.get(t, "/tickets/export.csv?state=new", false))
	if got := len(rows) - 1; got != 1 {
		t.Fatalf("exported %d tickets, want only the one matching the filter: %v", got, rows)
	}
	if rows[1][1] != "keep me" {
		t.Errorf("exported %q, want the ticket matching the filter", rows[1][1])
	}
}

// S22: the export is not a second way to read tickets. A requester downloads
// their own tickets and nobody else's.
func TestTicketExportAppliesTheActorScope(t *testing.T) {
	h := newHarness(t)
	requester := seedUserRole(t, h.store, "Carol", "carol@export.test", domain.RoleUser)
	mine := h.seedTicket(t, "my own problem", nil)
	if _, err := h.rawDB(t).Exec(`UPDATE tickets SET requester_user_id = ? WHERE id = ?`, requester.ID, mine.ID); err != nil {
		t.Fatalf("link requester: %v", err)
	}
	h.seedTicket(t, "somebody else's problem", nil)

	rows := getCSV(t, h.getAs(t, "/tickets/export.csv", h.sessionFor(t, requester.ID)))
	if got := len(rows) - 1; got != 1 {
		t.Fatalf("exported %d tickets, want only the requester's own: %v", got, rows)
	}
	if rows[1][1] != "my own problem" {
		t.Errorf("exported %q, want the requester's own ticket", rows[1][1])
	}
	// SLA is staff-only on screen, so it is staff-only in the file too.
	if sla := rows[1][len(rows[1])-1]; sla != "" {
		t.Errorf("SLA column = %q, want it empty for a requester", sla)
	}
}

// requesterExportTitles reads the titles of the requester's CSV rows.
func requesterExportTitles(rows [][]string) []string {
	titles := make([]string, 0, len(rows))
	for _, row := range rows[1:] {
		titles = append(titles, row[1])
	}
	return titles
}

// listSectionTitles collects which of the candidate titles the rendered
// requester list shows in ANY of its three sections.
func listSectionTitles(sections []string, candidates []string) map[string]bool {
	found := map[string]bool{}
	for _, section := range sections {
		for _, title := range candidates {
			if strings.Contains(section, title) {
				found[title] = true
			}
		}
	}
	return found
}

// TestTicketExportRequesterCoversEveryListSection proves S1/S5/S6/S8 through
// the real route: a requester's file carries every ticket their three list
// sections show — the held and resolved work needing their action, the open
// work, and the closed work — for the same search text, and nothing else. The
// rows are compared with the union of the three rendered sections, so the file
// and the screen cannot disagree.
func TestTicketExportRequesterCoversEveryListSection(t *testing.T) {
	h := newHarness(t)
	requester := seedUserRole(t, h.store, "Cara", "cara@export-sections.test", domain.RoleUser)
	other := seedUserRole(t, h.store, "Otto", "otto@export-sections.test", domain.RoleUser)
	sess := seedSession(t, h.store, requester.ID)

	held := createTicketFor(t, h, requester, "VPN screenshot needed")
	holdViaService(t, h, held.ID, "we need the screenshot")
	open := createTicketFor(t, h, requester, "VPN client logs")
	resolved := createTicketFor(t, h, requester, "VPN resolved case")
	h.seedTransition(t, resolved.ID, domain.StateResolved, "")
	closed := createTicketFor(t, h, requester, "VPN closed case")
	h.seedTransition(t, closed.ID, domain.StateResolved, "")
	closeViaRequester(t, h, requester, closed.ID)
	unrelated := createTicketFor(t, h, requester, "Printer jam on floor three")
	cancelled := createTicketFor(t, h, requester, "VPN cancelled case")
	h.seedTransition(t, cancelled.ID, domain.StateCancelled, "duplicate request")
	otherResolved := createTicketFor(t, h, other, "VPN other requester case")
	h.seedTransition(t, otherResolved.ID, domain.StateResolved, "")

	allTitles := []string{held.Title, open.Title, resolved.Title, closed.Title, unrelated.Title, cancelled.Title, otherResolved.Title}
	cases := []struct {
		name string
		q    string
		want []string
	}{
		// Newest first, like every list (D2): the requester's whole screen.
		{name: "every section", q: "", want: []string{unrelated.Title, closed.Title, resolved.Title, open.Title, held.Title}},
		{name: "with a search text", q: "?q=VPN", want: []string{closed.Title, resolved.Title, open.Title, held.Title}},
	}
	for _, tc := range cases {
		rec := h.getAs(t, "/tickets/export.csv"+tc.q, sess.ID)
		rows := getCSV(t, rec)
		if got := rec.Header().Get("Content-Type"); got != "text/csv; charset=utf-8" {
			t.Errorf("%s: Content-Type = %q, want a UTF-8 CSV", tc.name, got)
		}
		csvTitles := requesterExportTitles(rows)
		if len(csvTitles) != len(tc.want) {
			t.Fatalf("%s: exported %d rows, want %d: %v", tc.name, len(csvTitles), len(tc.want), csvTitles)
		}
		for index, title := range tc.want {
			if csvTitles[index] != title {
				t.Fatalf("%s: CSV rows = %v, want %v", tc.name, csvTitles, tc.want)
			}
		}

		// The same screen, read through its three sections: the file is exactly
		// their union (S1/S5/S6).
		body := ticketsIndexAs(t, h, sess.ID, tc.q, false)
		action, openSection, closedSection := requesterSections(t, body)
		sectionTitles := listSectionTitles([]string{action, openSection, closedSection}, allTitles)
		if len(sectionTitles) != len(csvTitles) {
			t.Fatalf("%s: the list shows %d tickets but the file carries %d: %v vs %v", tc.name, len(sectionTitles), len(csvTitles), sectionTitles, csvTitles)
		}
		for _, title := range csvTitles {
			if !sectionTitles[title] {
				t.Fatalf("%s: the file carries %q, which no list section shows", tc.name, title)
			}
		}

		// S3: the SLA column stays empty for a requester.
		for _, row := range rows[1:] {
			if len(row) != len(ticketExportColumns) {
				t.Fatalf("%s: row %v, want %d columns", tc.name, row, len(ticketExportColumns))
			}
			if sla := row[len(row)-1]; sla != "" {
				t.Fatalf("%s: SLA column = %q for %q, want it empty for a requester", tc.name, sla, row[1])
			}
		}
	}
}

// TestTicketExportRequesterIgnoresCallerStateViewAndHold proves the file's
// scope is chosen by the server (S8): no query value can widen it to another
// requester's work, narrow it to one section, or drop the held or closed work.
// Every crafted read answers with the same bytes as the plain one.
func TestTicketExportRequesterIgnoresCallerStateViewAndHold(t *testing.T) {
	h := newHarness(t)
	requester := seedUserRole(t, h.store, "Cleo", "cleo@export-filters.test", domain.RoleUser)
	sess := seedSession(t, h.store, requester.ID)

	held := createTicketFor(t, h, requester, "Waiting for the requester")
	holdViaService(t, h, held.ID, "send the log")
	createTicketFor(t, h, requester, "Plain open request")
	resolved := createTicketFor(t, h, requester, "Resolved and waiting")
	h.seedTransition(t, resolved.ID, domain.StateResolved, "")
	closed := createTicketFor(t, h, requester, "Closed and done")
	h.seedTransition(t, closed.ID, domain.StateResolved, "")
	closeViaRequester(t, h, requester, closed.ID)

	plain := h.getAs(t, "/tickets/export.csv", sess.ID).Body.String()
	if got := strings.Count(plain, "\n"); got != 5 { // header + four tickets
		t.Fatalf("plain export has %d lines, want 5: %s", got, plain)
	}
	for _, query := range []string{
		"?view=on_hold",
		"?view=resolved",
		"?view=unassigned",
		"?view=mine",
		"?state=closed",
		"?state=cancelled",
		"?priority=high",
		"?view=on_hold&state=cancelled",
	} {
		rec := h.getAs(t, "/tickets/export.csv"+query, sess.ID)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", query, rec.Code)
		}
		if rec.Body.String() != plain {
			t.Fatalf("%s: the export changed with a caller filter:\n%s\nwant:\n%s", query, rec.Body.String(), plain)
		}
	}

	// The search text still applies, and it is the only thing that narrows the
	// file.
	searched := getCSV(t, h.getAs(t, "/tickets/export.csv?q=requester", sess.ID))
	if len(searched) != 2 || searched[1][1] != held.Title {
		t.Fatalf("searched export = %v, want only %q", searched, held.Title)
	}

	// A cancelled ticket stays out of the file, exactly as it stays out of
	// every section of the list.
	cancelled := createTicketFor(t, h, requester, "Cancelled for good")
	h.seedTransition(t, cancelled.ID, domain.StateCancelled, "duplicate request")
	another := requesterExportTitles(getCSV(t, h.getAs(t, "/tickets/export.csv", sess.ID)))
	for _, title := range another {
		if title == cancelled.Title {
			t.Fatalf("a cancelled ticket must never reach the file: %v", another)
		}
	}
}

// TestTicketExportStaffKeepsTheQueueViewFilter is the preservation case for the
// requester change (S2/S7): a staff download still respects the queue view it
// was asked from, so view=on_hold keeps listing only the held tickets.
func TestTicketExportStaffKeepsTheQueueViewFilter(t *testing.T) {
	h := newHarness(t)
	held := h.seedTicket(t, "held for the requester", nil)
	h.seedTransition(t, held.ID, domain.StateInProgress, "")
	if _, err := h.tickets.PutOnHold(context.Background(), *h.admin, held.ID, "waiting"); err != nil {
		t.Fatalf("put ticket on hold: %v", err)
	}
	h.seedTicket(t, "still new", nil)

	rows := getCSV(t, h.get(t, "/tickets/export.csv?view=on_hold", false))
	if len(rows) != 2 {
		t.Fatalf("staff view=on_hold export = %v, want only the held ticket", rows)
	}
	if rows[1][1] != held.Title {
		t.Errorf("exported %q, want the held ticket", rows[1][1])
	}
}

// S22: the metrics export stays behind the capability that gates the
// dashboard; a requester is refused before any row is written.
func TestMetricsExportRefusesAnActorWithoutTheCapability(t *testing.T) {
	h := newHarness(t)
	requester := seedUserRole(t, h.store, "Carol", "carol@metrics-export.test", domain.RoleUser)

	rec := h.getAs(t, "/tickets/metrics/export.csv", h.sessionFor(t, requester.ID))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Header().Get("Content-Type"), "text/csv") {
		t.Error("a refused export must not answer as a CSV download")
	}
}

// S25: the metrics download carries the dashboard's aggregates in the long
// shape a spreadsheet pivots.
func TestMetricsExportCarriesTheDashboardAggregates(t *testing.T) {
	h := newHarness(t)
	resolved := h.seedTicket(t, "resolved fast", nil)
	h.seedTransition(t, resolved.ID, domain.StateInProgress, "")
	h.seedTransition(t, resolved.ID, domain.StateResolved, "")
	h.seedTicket(t, "still pending", nil)

	rec := h.get(t, "/tickets/metrics/export.csv", false)
	if got := rec.Header().Get("Content-Disposition"); !strings.Contains(got, "metrics.csv") {
		t.Errorf("Content-Disposition = %q, want an attachment named metrics.csv", got)
	}
	rows := getCSV(t, rec)
	if len(rows[0]) != 3 {
		t.Fatalf("header = %v, want three columns", rows[0])
	}
	sections := map[string]bool{}
	labels := map[string]string{}
	for _, row := range rows[1:] {
		sections[row[0]] = true
		labels[row[1]] = row[2]
	}
	for _, want := range []string{"Period", "Summary", "SLA attainment (%)"} {
		if !sections[want] {
			t.Errorf("section %q is missing from the export: %v", want, rows)
		}
	}
	if labels["Pending"] != "1" {
		t.Errorf("Pending = %q, want 1", labels["Pending"])
	}
	if labels["Resolved"] != "1" {
		t.Errorf("Resolved = %q, want 1", labels["Resolved"])
	}
}

// S23/S27: filtering the queue swaps only the results and the tab row
// (hx-select + hx-select-oob), so the download link must live INSIDE the tab
// row; anywhere else it would keep the previous filters and download a
// different set than the screen shows.
func TestTicketExportLinkFollowsAnHTMXFilterChange(t *testing.T) {
	h := newHarness(t)
	h.seedTicket(t, "filtered", nil)

	body := h.get(t, "/tickets?state=new&priority=high", true).Body.String()
	start := strings.Index(body, `id="queue-tabs"`)
	if start < 0 {
		t.Fatalf("the HTMX response carries no tab row: %.400s", body)
	}
	tabs := body[start : start+strings.Index(body[start:], "</nav>")]
	if !strings.Contains(tabs, `href="/tickets/export.csv?priority=high&amp;state=new"`) {
		t.Fatalf("the tab row's download link does not carry the new filters: %s", tabs)
	}
}

// Issue #545, S8: the download exports what the active tab shows, so its link
// carries the tab's view beside the search, the filters and the sort; the All
// tab, the default, adds nothing.
func TestTicketExportLinkCarriesTheActiveTab(t *testing.T) {
	h := newHarness(t)
	h.seedTicket(t, "tabbed", nil)

	body := h.get(t, "/tickets?view=unassigned&priority=high&sort=priority&q=tab", true).Body.String()
	if !strings.Contains(body, `class="queue-export" href="/tickets/export.csv?priority=high&amp;q=tab&amp;sort=priority&amp;view=unassigned"`) {
		t.Errorf("the download link does not carry the active tab: %s", body[strings.Index(body, `id="queue-tabs"`):][:1500])
	}
	if body := h.get(t, "/tickets", false).Body.String(); !strings.Contains(body, `class="queue-export" href="/tickets/export.csv"`) {
		t.Error("the All tab's download link must stay bare")
	}
}

// An explicit sort=newest beats the viewer's stored default order (#545), so
// the download link keeps it the way the pager does.
func TestTicketExportLinkKeepsAnExplicitNewestSort(t *testing.T) {
	h := newHarness(t)
	h.seedTicket(t, "sorted", nil)
	wantRedirect(t, h.postForm(t, "/preferences/queue-order", url.Values{"queue_order": {"priority"}}, false), http.StatusSeeOther, "/tickets")
	if body := h.get(t, "/tickets?sort=newest", false).Body.String(); !strings.Contains(body, `class="queue-export" href="/tickets/export.csv?sort=newest"`) {
		t.Errorf("the download link drops the explicit newest sort: %s", body[strings.Index(body, `id="queue-tabs"`):][:1500])
	}
}

// S23: the metrics filters swap the whole detail content, so the download
// link refreshed with it must carry the newly chosen period.
func TestMetricsExportLinkFollowsAnHTMXFilterChange(t *testing.T) {
	h := newHarness(t)

	body := h.get(t, "/tickets/metrics?metrics_start=2026-01-05&metrics_end=2026-01-11", true).Body.String()
	if !strings.Contains(body, `class="ticket-metrics-export" href="/tickets/metrics/export.csv?metrics_attainment_group=total&amp;metrics_end=2026-01-11&amp;metrics_group=agent&amp;metrics_start=2026-01-05"`) {
		t.Fatalf("the refreshed download link does not carry the chosen period: %s", body)
	}
}

// The screens that own the data must offer the download (S27).
func TestExportLinksAppearOnTheScreensThatOwnTheData(t *testing.T) {
	h := newHarness(t)
	h.seedTicket(t, "linked", nil)

	if body := h.get(t, "/tickets", false).Body.String(); !strings.Contains(body, `href="/tickets/export.csv`) {
		t.Error("the ticket queue offers no CSV download")
	}
	if body := h.get(t, "/tickets/metrics", false).Body.String(); !strings.Contains(body, `href="/tickets/metrics/export.csv`) {
		t.Error("the metrics dashboard offers no CSV download")
	}
}
