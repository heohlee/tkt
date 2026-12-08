package httpadapter

import (
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
	"github.com/heohlee/tkt/internal/i18n"
)

// WithMetrics wires the optional ticket-metrics read service into the ticket handlers (issue #123); a nil service keeps every metrics surface hidden.
func (h *TicketHandlers) WithMetrics(metrics *application.TicketMetricsService) *TicketHandlers {
	h.metrics = metrics
	return h
}

// ticketMetricsData holds the compact summary and its safe detail-page origin.
type ticketMetricsData struct {
	Metrics    application.TicketMetrics
	Desks      []domain.Desk
	Users      []domain.User
	ReturnHref string
	// ExportHref downloads the aggregates below for the current filters
	// (issue #409).
	ExportHref     string
	MeanResolution string
	// Attainment is the pre-formatted SLA attainment report (issue #211, PR 5).
	// The render path has no percent formatter, so the 0..1 rate is formatted
	// here for one consistent presentation, the same way the detail SLA panel
	// pre-formats its durations.
	Attainment ticketMetricsAttainmentView
	// MeanResolutionIsDuration is false when there is no computable mean, so the value
	// slot carries prose. The copy and its rendering rung come from this one condition
	// and cannot drift apart.
	MeanResolutionIsDuration bool
	// Summary carries the dashboard's derived headline figures (issue #393, S3),
	// computed from Metrics only so the surface keeps one data source (S1).
	Summary ticketMetricsSummaryView
	// AttainmentChart is the server-rendered SLA attainment SVG (issue #393,
	// S4). It is Go-side because the chart is a graphic, not template logic:
	// the same counts stay in the section's table view.
	AttainmentChart template.HTML
	Error           string
}

// ticketMetricsDetailData is the dedicated /tickets/metrics page payload (issue #123).
type ticketMetricsDetailData struct {
	pageData
	ticketMetricsData
	BackHref string
}

// parseTicketMetricsFilter reads the independent metric filter set (issue #123);
// list query parameters are never read.
//
// It NEVER returns a zero filter on failure: every value that parsed — the
// parseable date, the desk/agent selection, the group selectors — is returned
// alongside the error, so a failed parse cannot silently erase what the
// operator typed (issue #270). The returned filter is for RE-RENDERING THE FORM
// ONLY: it can carry a date whose sibling failed to parse, so it must never
// reach the metrics query. The caller queries solely when the error is nil.
func parseTicketMetricsFilter(r *http.Request) (application.TicketMetricsFilter, error) {
	parseDate := func(v string) (time.Time, error) {
		if v == "" {
			return time.Time{}, nil
		}
		t, err := time.Parse("2006-01-02", v)
		if err != nil {
			return time.Time{}, &domain.ValidationError{Field: "metrics_date", Message: "metrics dates must use YYYY-MM-DD", Key: "error.metrics_date_format"}
		}
		return t, nil
	}
	f := application.TicketMetricsFilter{
		WorkloadBy: r.URL.Query().Get("metrics_group"),
		// The attainment grouping is its own parameter so the two selectors
		// never collide; like the list's sort it fails soft (an empty or
		// unknown value selects total) because the service normalizes it.
		GroupBy: r.URL.Query().Get("metrics_attainment_group"),
	}
	if id := parseID(r.URL.Query().Get("metrics_desk_id")); id != 0 {
		f.DeskID = &id
	}
	if id := parseID(r.URL.Query().Get("metrics_agent_id")); id != 0 {
		f.AgentID = &id
	}
	var firstErr error
	for i, key := range [2]string{"metrics_start", "metrics_end"} {
		t, err := parseDate(r.URL.Query().Get(key))
		if err != nil {
			// Keep scanning: the other date may still parse and must be kept
			// for the re-render. The first error is the one reported.
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if i == 0 {
			f.Start = t
		} else {
			f.End = t
		}
	}
	return f, firstErr
}

// listReturnHref builds the safe relative /tickets return URL from a candidate
// value (issue #123 metrics return, issue #265 list context): only a /tickets
// origin survives, unknown or malformed query values are ignored, and the
// recognized list parameters are re-encoded by url.Values; else "/tickets".
//
// requestHost, when non-empty, additionally requires an ABSOLUTE candidate to
// name that exact host, so the detail page can accept the browser's Referer
// without trusting it (issue #265). A relative candidate is host-agnostic
// because the result is rebuilt here as a rooted path.
//
// Nothing from the candidate is ever echoed verbatim: the result is always
// "/tickets" plus url.Values-encoded whitelisted pairs, so a hostile value
// cannot produce an off-site or scheme-bearing href.
func listReturnHref(raw, requestHost string) string {
	if raw == "" || strings.ContainsRune(raw, 0) {
		return "/tickets"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Path != "/tickets" || u.User != nil {
		return "/tickets"
	}
	// An absolute (or scheme-relative) candidate must name the request host;
	// a cross-origin Referer can never steer the return off-site.
	if u.Host != "" && u.Host != requestHost {
		return "/tickets"
	}
	q := u.Query()
	v := url.Values{}
	if s := domain.State(q.Get("state")); validState(s) {
		v.Set("state", string(s))
	}
	if p := domain.Priority(q.Get("priority")); domain.IsValidPriority(p) {
		v.Set("priority", string(p))
	}
	if id := parseID(q.Get("category_id")); id != 0 {
		v.Set("category_id", strconv.FormatInt(id, 10))
	}
	if id := parseID(q.Get("user_id")); id != 0 {
		v.Set("user_id", strconv.FormatInt(id, 10))
	}
	if text := q.Get("q"); text != "" {
		v.Set("q", text)
	}
	// The chosen order is a recognized list parameter (issue #265): the
	// default newest-first order is implicit, so only the two explicit
	// orders are carried.
	if s := q.Get("sort"); s == sortPriority || s == sortUrgency {
		v.Set("sort", s)
	}
	if page := parseID(q.Get("page")); page > 1 {
		v.Set("page", strconv.FormatInt(page, 10))
	}
	if len(v) == 0 {
		return "/tickets"
	}
	return "/tickets?" + v.Encode()
}

// metricsReturnHref is listReturnHref for the metrics surface's path-only
// candidates (r.URL.RequestURI() and the `return` query value); it never
// accepts an absolute URL, so a cross-origin value can never be echoed.
func metricsReturnHref(raw string) string {
	return listReturnHref(raw, "")
}

// metricsData loads the dedicated detail view plus the metric-filter option
// lists; empty dates default to the last 30 UTC days via the service's shared
// normalization.
//
// The option lists load BEFORE the filter parse and are returned on every
// failure path, so a validation error re-renders the same form the operator was
// editing (issue #270). The filter returned with an error exists only for that
// re-render: it never reaches h.metrics.View, which is called solely when the
// parse succeeded, because a partial filter would silently widen the query.
func (h *TicketHandlers) metricsData(r *http.Request) (ticketMetricsData, error) {
	if h.metrics == nil {
		return ticketMetricsData{}, domain.NewForbiddenError("ticket metrics unavailable")
	}
	actor := *userFromContext(r.Context())
	// Defensive, and inert today: h.desks is the raw DeskStore, whose List
	// performs no authorization, so it cannot return a FORBIDDEN and this
	// tolerance never fires. It is kept so that a future authorized desk list
	// cannot surface a desk-management message on a metrics request, where the
	// metrics authorization is the one that decides. Any other failure is a real
	// error and fails the request.
	desks, derr := h.desks.List(r.Context())
	if derr != nil {
		var forbidden *domain.ForbiddenError
		if !errors.As(derr, &forbidden) {
			return ticketMetricsData{}, derr
		}
	}
	users, err := h.users.ListAssignable(r.Context(), actor)
	if err != nil {
		return ticketMetricsData{}, err
	}
	data := ticketMetricsData{Desks: desks, Users: users, ReturnHref: metricsReturnHref(r.URL.RequestURI())}
	filter, err := parseTicketMetricsFilter(r)
	if err != nil {
		data.Metrics.Filter = filter
		return data, err
	}
	metrics, err := h.metrics.View(r.Context(), actor, filter)
	if err != nil {
		// The service rejected a fully parsed filter (an inverted range, an
		// unknown group); keep the parsed values so the re-render shows them.
		data.Metrics.Filter = filter
		return data, err
	}
	data.Metrics = metrics
	data.ExportHref = metricsExportHref(metrics.Filter, metrics.Attainment.GroupBy, metrics.WorkloadBy)
	data.Attainment = attainmentViewFor(metrics.Attainment)
	data.Summary = newTicketMetricsSummary(metrics)
	if metrics.Samples > 0 {
		data.MeanResolution = metricsDuration(metrics.MeanDuration)
		data.MeanResolutionIsDuration = true
	}
	return data, nil
}

// metricsTranslator resolves the instance language for the Go-rendered metrics
// chart (issue #393): the SVG is built outside the template engine, so it reads
// the same active locale the renderer resolves for the page it lands on.
func (h *TicketHandlers) metricsTranslator(r *http.Request) i18n.Translator {
	return i18n.New(h.renderer.activeLocale(r.Context()))
}

// ticketMetricsAttainmentView is the pre-formatted SLA attainment panel
// (issue #211, PR 5). Cohort is the number of tickets CREATED in the period
// that carry a frozen commitment, NoCommitment counts the period's created
// tickets excluded from every rate, and the milestone views carry the whole
// cohort's Met/Breached/Open totals. The template only prints fields.
type ticketMetricsAttainmentView struct {
	GroupBy       string
	Cohort        int
	NoCommitment  int
	FirstResponse ticketMetricsAttainmentMilestoneView
	Resolve       ticketMetricsAttainmentMilestoneView
	Groups        []ticketMetricsAttainmentGroupView
}

// ticketMetricsAttainmentGroupView is one row of the attainment table.
type ticketMetricsAttainmentGroupView struct {
	Label         string
	LabelKey      string
	Tickets       int
	FirstResponse ticketMetricsAttainmentMilestoneView
	Resolve       ticketMetricsAttainmentMilestoneView
}

// ticketMetricsAttainmentMilestoneView carries one milestone's counts.
// Decided is the Met+Breached denominator, rendered next to the rate so a 0%
// with nothing decided cannot be misread as total failure; Open never enters
// the denominator.
type ticketMetricsAttainmentMilestoneView struct {
	Met      int
	Breached int
	Open     int
	Decided  int
	Rate     string
}

// attainmentViewFor projects the frozen attainment report into its
// presentation form, summing the per-group milestone counts into the cohort
// totals and formatting each rate as a whole percent.
func attainmentViewFor(a application.TicketMetricsAttainment) ticketMetricsAttainmentView {
	v := ticketMetricsAttainmentView{GroupBy: a.GroupBy, NoCommitment: a.NoCommitment}
	for _, g := range a.Groups {
		v.Cohort += g.Tickets
		v.FirstResponse = accumulateAttainmentMilestone(v.FirstResponse, g.FirstResponse)
		v.Resolve = accumulateAttainmentMilestone(v.Resolve, g.Resolve)
		v.Groups = append(v.Groups, ticketMetricsAttainmentGroupView{
			Label:         g.Label,
			LabelKey:      g.LabelKey,
			Tickets:       g.Tickets,
			FirstResponse: attainmentMilestoneViewFor(g.FirstResponse),
			Resolve:       attainmentMilestoneViewFor(g.Resolve),
		})
	}
	v.FirstResponse = finalizeAttainmentMilestone(v.FirstResponse)
	v.Resolve = finalizeAttainmentMilestone(v.Resolve)
	return v
}

// attainmentMilestoneViewFor converts one group milestone to its presentation
// form; finalizeAttainmentMilestone derives the rate string.
func attainmentMilestoneViewFor(m application.TicketMetricsMilestoneAttainment) ticketMetricsAttainmentMilestoneView {
	return finalizeAttainmentMilestone(ticketMetricsAttainmentMilestoneView{Met: m.Met, Breached: m.Breached, Open: m.Open})
}

func accumulateAttainmentMilestone(dst ticketMetricsAttainmentMilestoneView, m application.TicketMetricsMilestoneAttainment) ticketMetricsAttainmentMilestoneView {
	dst.Met += m.Met
	dst.Breached += m.Breached
	dst.Open += m.Open
	return dst
}

// finalizeAttainmentMilestone derives Decided and the whole-percent Rate from
// the counts, so the label and the denominator can never drift apart.
func finalizeAttainmentMilestone(m ticketMetricsAttainmentMilestoneView) ticketMetricsAttainmentMilestoneView {
	m.Decided = m.Met + m.Breached
	rate := 0.0
	if m.Decided > 0 {
		rate = float64(m.Met) / float64(m.Decided)
	}
	m.Rate = strconv.FormatFloat(rate*100, 'f', 0, 64) + "%"
	return m
}

// renderMetricsDetail answers the dedicated /tickets/metrics page (normal request)
// or its #ticket-metrics-detail-content fragment (HX-Request); the Back href is
// always the sanitized return value. The option lists and any retained filter
// values are assembled by metricsData, so this only composes and renders.
func (h *TicketHandlers) renderMetricsDetail(w http.ResponseWriter, r *http.Request, data ticketMetricsData, status int) {
	page := pageDataFrom(r, "metrics")
	page.PageFoundationAssets = true
	page.MetricsAssets = true
	if data.Attainment.Cohort > 0 {
		data.AttainmentChart = metricsAttainmentChart(h.metricsTranslator(r), data.Attainment)
	}
	backHref := metricsReturnHref(r.URL.Query().Get("return"))
	if data.Error == "" {
		// An applied filter becomes the page URL, so a reload, Back and a
		// shared link show the same period (issue #545). A refused filter is
		// not pushed, nor is the URL the page already shows: an unchanged
		// Apply adds no history entry.
		if href := metricsPageHref(data.Metrics, backHref); r.Header.Get("HX-Request") != "" && !isCurrentURL(r, href) {
			w.Header().Set("HX-Push-Url", href)
		}
		// The service's End is the exclusive next midnight; the form speaks
		// the inclusive last day, so echoing End verbatim moved "To" one day
		// later on every Apply (issue #545). A refused filter already carries
		// the submitted inclusive day.
		data.Metrics.Filter.End = data.Metrics.Filter.End.AddDate(0, 0, -1)
	}
	detail := ticketMetricsDetailData{pageData: page, ticketMetricsData: data, BackHref: backHref}
	h.renderer.Render(w, r, "ticket_metrics_detail", "ticket_metrics_detail_content", detail, status)
}

// isCurrentURL reports whether href (path + query) is the page's current URL
// per HX-Current-URL, whatever its host.
func isCurrentURL(r *http.Request, href string) bool {
	current, err := url.Parse(r.Header.Get("HX-Current-URL"))
	if err != nil {
		return false
	}
	return current.RequestURI() == href
}

// metricsPageHref is the /tickets/metrics URL of an applied view: the period,
// desk, agent, the groupings other than their defaults, and the list origin
// other than "/tickets" (issue #545).
func metricsPageHref(m application.TicketMetrics, backHref string) string {
	v := metricsFilterValues(m.Filter, m.Attainment.GroupBy, m.WorkloadBy)
	if v.Get("metrics_group") == "agent" {
		v.Del("metrics_group")
	}
	if v.Get("metrics_attainment_group") == application.TicketMetricsGroupTotal {
		v.Del("metrics_attainment_group")
	}
	if backHref != "/tickets" {
		v.Set("return", backHref)
	}
	// An applied view always has its period, so the query is never empty.
	return "/tickets/metrics?" + v.Encode()
}

// metricsView answers GET /tickets/metrics (issue #123): a normal request renders
// the dedicated full page, an HX request the detail fragment; filter validation
// alone degrades to a 200 fragment so HTMX shows the visible alert.
func (h *TicketHandlers) metricsView(w http.ResponseWriter, r *http.Request) {
	hx := r.Header.Get("HX-Request") != ""
	data, err := h.metricsData(r)
	if err != nil {
		status, message := mapErrorFor(r, err)
		if hx && status == http.StatusUnprocessableEntity {
			status = http.StatusOK
		}
		data.Error = message
		h.renderMetricsDetail(w, r, data, status)
		return
	}
	h.renderMetricsDetail(w, r, data, http.StatusOK)
}

// metricsDuration formats a resolution duration in compact UTC days.
func metricsDuration(d time.Duration) string {
	return strconv.FormatFloat(d.Hours()/24, 'f', 1, 64) + " days"
}
