package httpadapter

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

func TestTicketCatalogDirectSelectionRejectsUnpublishedCategory(t *testing.T) {
	h := newHarness(t)
	unpublished, err := h.categories.Create(t.Context(), "Draft only")
	if err != nil {
		t.Fatalf("create unpublished category: %v", err)
	}
	// Nothing is saved for this category: availability is a saved version (S3),
	// so a category nobody saved is unpublished.

	catalog := application.NewCatalogService(h.store.CatalogStore(), h.store.CategoryStore(), h.clock).WithFolders(h.store.FolderStore())
	mux := http.NewServeMux()
	NewTicketHandlers(h.tickets, h.comments, h.search, h.categories, h.users, h.store.DeskStore(), h.workflows, application.NewWorkflowRunner(h.clock), h.store.WorkflowRunStore(), h.store.WorkflowUnitOfWork(), h.renderer, catalog).Register(mux)
	request := func(categoryID int64) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/tickets/new?category_id="+strconv.FormatInt(categoryID, 10), nil)
		req.Header.Set("Cookie", sessionCookie+"="+h.adminSession.ID)
		rec := httptest.NewRecorder()
		h.mw.Wrap(mux).ServeHTTP(rec, req)
		return rec
	}

	rec := request(unpublished.ID)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unpublished direct selection = %d, want 404: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "Draft only") {
		t.Fatalf("unpublished category leaked in direct-selection response: %s", rec.Body.String())
	}

	rec = request(h.bugCategory.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("published direct selection = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), h.bugCategory.Name) {
		t.Fatalf("published category missing from direct-selection response: %s", rec.Body.String())
	}
}
func TestAmendment4_CurrentStepFormRetainsRequiredNativeControls(t *testing.T) {
	h := newHarness(t)
	category, err := h.categories.Create(t.Context(), "Current task form")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.publishWorkflow(t, category.ID, domain.WorkflowDefinition{{
		Type: domain.StepForm,
		Form: &domain.FormStep{
			Actor: domain.FormActorRequester,
			Fields: []domain.FormField{
				{Key: "host", Label: "Host", Kind: domain.FieldShortText, Required: true},
				{Key: "region", Label: "Region", Kind: domain.FieldSingleSelect, Options: []string{"EU", "US"}, Required: true},
				{Key: "confirmed", Label: "Confirmed", Kind: domain.FieldCheckbox, Required: true},
			},
		},
	}})
	ticket := h.seedTicket(t, "current task native controls", func(in *application.CreateTicketInput) { in.CategoryID = category.ID })
	body := h.get(t, "/tickets/"+strconv.FormatInt(ticket.ID, 10), false).Body.String()

	for _, tc := range []struct {
		name, want string
		index      int
	}{
		{"short text", `type="text"`, 0},
		{"select", `<select`, 1},
		{"checkbox", `type="checkbox"`, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tag := controlTag(t, body, "answer_"+strconv.Itoa(tc.index))
			if !strings.Contains(tag, tc.want) || !strings.Contains(tag, "required") {
				t.Errorf("%s must remain a required native control, got %s", tc.name, tag)
			}
		})
	}
}

// TestAmendment4_SingleSelectShowsNoUnlabeledBlankOption pins the pending form's
// single select (L24): the unlabeled blank line at the top of the list is gone
// from view, a required select still refuses to submit its first option
// silently, and an optional select still accepts no answer at all.
func TestAmendment4_SingleSelectShowsNoUnlabeledBlankOption(t *testing.T) {
	h := newHarness(t)
	category, err := h.categories.Create(t.Context(), "Single select pending")
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	h.publishWorkflow(t, category.ID, domain.WorkflowDefinition{{
		Type: domain.StepForm,
		Form: &domain.FormStep{
			Actor: domain.FormActorRequester,
			Fields: []domain.FormField{
				{Key: "region", Label: "Region", Kind: domain.FieldSingleSelect, Options: []string{"EU", "US"}, Required: true},
				{Key: "channel", Label: "Channel", Kind: domain.FieldSingleSelect, Options: []string{"Email", "Phone"}},
			},
		},
	}})
	ticket := h.seedTicket(t, "single select blank option", func(in *application.CreateTicketInput) { in.CategoryID = category.ID })
	body := h.get(t, "/tickets/"+strconv.FormatInt(ticket.ID, 10), false).Body.String()

	selectMarkup := func(name string) string {
		t.Helper()
		tag := controlTag(t, body, name)
		at := strings.Index(body, tag)
		// The template closes the tag across a line break, so the element ends at
		// the first ">" after "</select".
		close := strings.Index(body[at:], "</select")
		if close < 0 {
			t.Fatalf("%s select unterminated: %.600s", name, body[at:])
		}
		end := strings.Index(body[at+close:], ">")
		if end < 0 {
			t.Fatalf("%s select close unterminated: %.600s", name, body[at:])
		}
		return body[at : at+close+end+1]
	}

	for _, name := range []string{"answer_0", "answer_1"} {
		t.Run(name+" has no blank line", func(t *testing.T) {
			markup := selectMarkup(name)
			if strings.Contains(markup, `<option value=""></option>`) {
				t.Errorf("the single select must not open with an unlabeled blank line, got: %s", markup)
			}
			// The empty value stays available as the selected placeholder, and it
			// carries a label instead of rendering as an empty line.
			if !strings.Contains(markup, `<option value="" selected hidden`) {
				t.Errorf("the single select must preselect the hidden placeholder, got: %s", markup)
			}
			if !strings.Contains(markup, "Choose…") {
				t.Errorf("the placeholder must carry the catalogue's choose label, got: %s", markup)
			}
		})
	}

	// A required select cannot be submitted as-is: the placeholder is disabled so
	// the browser demands a real answer instead of sending the first option.
	required := selectMarkup("answer_0")
	if !strings.Contains(controlTag(t, body, "answer_0"), "required") {
		t.Errorf("the required select must stay a native required control, got: %s", controlTag(t, body, "answer_0"))
	}
	if !strings.Contains(required, `<option value="" selected hidden disabled>`) {
		t.Errorf("a required select's placeholder must be disabled, got: %s", required)
	}

	// An optional select still allows sending no answer: its empty placeholder is
	// enabled, so the form may submit the empty value the runner accepts.
	optional := selectMarkup("answer_1")
	if strings.Contains(controlTag(t, body, "answer_1"), "required") {
		t.Errorf("the optional select must not be required, got: %s", controlTag(t, body, "answer_1"))
	}
	if strings.Contains(optional, "disabled") {
		t.Errorf("an optional select's empty answer must stay sendable, got: %s", optional)
	}
	if !strings.Contains(optional, `<option value="" selected hidden>`) {
		t.Errorf("the optional select keeps the same hidden empty placeholder, got: %s", optional)
	}
}

func TestAmendment4_FullPageHasNoTrailingWhitespace(t *testing.T) {
	userTickets := fixtureListData()
	userTickets.CurrentUser.Role = domain.RoleUser
	userTickets.ShowAdvancedFilters = false

	for _, tc := range []struct {
		name     string
		page     string
		target   string
		data     any
		fragment bool
	}{
		{name: "auth_login", page: "login", data: loginData{}},
		{name: "auth_setup", page: "setup", data: setupData{}},
		{name: "categories_index", page: "categories_index", data: fixtureCategoriesIndexData()},
		{name: "category_sla", page: "category_sla", data: fixtureCategorySLAData()},
		{name: "settings_organization", page: "settings_organization", data: fixtureSettingsOrganizationData()},
		{name: "settings_signin", page: "settings_signin", data: fixtureSettingsSigninData()},
		{name: "settings_language", page: "settings_language", data: fixtureSettingsLanguageData()},
		{name: "settings_tickets", page: "settings_tickets", data: fixtureSettingsTicketsData()},
		{name: "settings_calendar", page: "settings_calendar", data: fixtureSettingsCalendarData()},
		{name: "settings_email", page: "settings_email", data: fixtureSettingsEmailData()},
		{name: "settings_security", page: "settings_security", data: fixtureSettingsSecurityData()},
		{name: "notifications", page: "notifications", data: fixtureNotificationsPanelData()},
		{name: "notification_panel", page: "notifications", target: "notification_panel", data: fixtureNotificationsPanelData(), fragment: true},
		{name: "ticket_form", page: "tickets_new", target: "ticket_form", data: fixtureTicketFormData(), fragment: true},
		{name: "ticket_list", page: "tickets_index", target: "ticket_list", data: fixtureListData(), fragment: true},
		{name: "tickets_index", page: "tickets_index", data: fixtureListData()},
		{name: "tickets_index_user", page: "tickets_index", data: userTickets},
		{name: "tickets_new", page: "tickets_new", data: fixtureTicketFormData()},
		{name: "tickets_show", page: "tickets_show", data: fixtureDetailData()},
		{name: "ticket_detail_follows", page: "tickets_show", target: "ticket_detail", data: fixtureDetailFollowData(), fragment: true},
		{name: "comment_form_mentions_empty", page: "tickets_show", target: "comment_form", data: fixtureDetailMentionsEmptyData(), fragment: true},
		{name: "user_form", page: "users_new", target: "user_form", data: fixtureUserFormData(), fragment: true},
		{name: "users_index", page: "users_index", data: fixtureUsersIndexData()},
		{name: "users_new", page: "users_new", data: fixtureUserFormData()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var violations []string
			for lineNumber, line := range strings.Split(renderGolden(t, tc.page, tc.target, tc.data, tc.fragment), "\n") {
				if (line != "" && strings.TrimSpace(line) == "") || strings.HasSuffix(line, " ") || strings.HasSuffix(line, "\t") {
					violations = append(violations, strconv.Itoa(lineNumber+1)+":"+strconv.Quote(line))
				}
			}
			if len(violations) != 0 {
				t.Fatalf("rendered output has %d trailing-whitespace lines: %s", len(violations), strings.Join(violations, ", "))
			}
		})
	}
}
