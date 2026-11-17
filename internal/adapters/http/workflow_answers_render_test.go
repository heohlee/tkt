package httpadapter

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

func TestWorkflowAnswersRenderDefinitionListAndEscapesValues(t *testing.T) {
	renderer := newTestRenderer(t, nil)
	req := httptest.NewRequest("GET", "/tickets/1", nil)
	req.Header.Set("HX-Request", "true")
	response := httptest.NewRecorder()
	data := detailData{View: &application.TicketView{WorkflowResponses: []application.WorkflowResponse{{
		StepIndex: 0, SubmittedAt: time.Date(2026, 8, 20, 10, 0, 0, 0, time.UTC),
		Fields: []application.WorkflowResponseField{{Label: "Server <name>", Value: "<b>api-01</b>"}},
	}}}}

	renderer.Render(response, req, "", "workflow_answers", data, 200)
	body := response.Body.String()
	if response.Code != 200 {
		t.Fatalf("status = %d, body = %s", response.Code, body)
	}
	if !strings.Contains(body, `<dl class="workflow-responses">`) || !strings.Contains(body, `<dt>Server &lt;name&gt;</dt>`) || !strings.Contains(body, `<dd>&lt;b&gt;api-01&lt;/b&gt;</dd>`) {
		t.Fatalf("workflow responses must render escaped dt/dd definition-list pairs: %s", body)
	}
	if strings.Contains(body, "<b>api-01</b>") {
		t.Fatalf("response value rendered as raw HTML: %s", body)
	}
}

func TestWorkflowAnswersOmittedWhenAbsent(t *testing.T) {
	renderer := newTestRenderer(t, nil)
	req := httptest.NewRequest("GET", "/tickets/1", nil)
	req.Header.Set("HX-Request", "true")
	response := httptest.NewRecorder()
	renderer.Render(response, req, "", "workflow_answers", detailData{View: &application.TicketView{}}, 200)
	if body := response.Body.String(); response.Code != 200 || strings.Contains(body, "Workflow responses") {
		t.Fatalf("empty/legacy response projection rendered a card: %s", body)
	}
}

func TestWorkflowStepTimelineDoesNotRenderAnswerContent(t *testing.T) {
	renderer := newTestRenderer(t, nil)
	req := httptest.NewRequest("GET", "/tickets/1", nil)
	req.Header.Set("HX-Request", "true")
	response := httptest.NewRecorder()
	secret := `answer <b>must-not-leak</b>`
	data := detailData{View: &application.TicketView{Timeline: []application.TimelineItem{{
		Event:          &domain.AuditEvent{Actor: "Requester", Action: domain.ActionWorkflowStep, Note: &secret, CreatedAt: time.Date(2026, 8, 20, 10, 0, 0, 0, time.UTC)},
		Summary:        "Completed workflow step",
		ActorLabel:     "Requester",
		SuppressDetail: true,
	}}}}

	renderer.Render(response, req, "", "timeline", data, 200)
	if body := response.Body.String(); strings.Contains(body, "must-not-leak") || strings.Contains(body, "Reason:") {
		t.Fatalf("workflow step timeline leaked content: %s", body)
	}
}

// Issue #438: a completed form encloses its header and escaped semantic answer
// list in its own card, with the same shape and spacing as comment cards.
func TestTimelineFormEventRendersEscapedInlineDefinitionList(t *testing.T) {
	renderer := newTestRenderer(t, nil)
	req := httptest.NewRequest("GET", "/tickets/1", nil)
	req.Header.Set("HX-Request", "true")
	response := httptest.NewRecorder()
	data := detailData{View: &application.TicketView{Timeline: []application.TimelineItem{{
		Event:          &domain.AuditEvent{Actor: "Ada", Action: domain.ActionWorkflowRequesterForm, CreatedAt: time.Date(2026, 8, 20, 10, 0, 0, 0, time.UTC)},
		Summary:        "submitted request details",
		ActorLabel:     "Ada",
		SuppressDetail: true,
		StepFields:     []application.WorkflowResponseField{{Label: "Server <name>", Value: "<b>api-01</b>"}},
	}}}}

	renderer.Render(response, req, "", "timeline", data, 200)
	body := response.Body.String()
	if response.Code != 200 {
		t.Fatalf("status = %d, body = %s", response.Code, body)
	}
	for _, want := range []string{
		`<article class="timeline-entry timeline-event timeline-form">`,
		`<div class="timeline-entry-head">`,
		`<dl class="workflow-responses">`,
		`<dt>Server &lt;name&gt;</dt>`,
		`<dd>&lt;b&gt;api-01&lt;/b&gt;</dd>`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("form event must render escaped inline definition list, missing %q in: %s", want, body)
		}
	}
	if strings.Contains(body, "<b>api-01</b>") {
		t.Fatalf("answer value rendered as raw HTML inside the event: %s", body)
	}
	if head, answers, end := strings.Index(body, `class="timeline-entry-head"`), strings.Index(body, `<dl class="workflow-responses">`), strings.Index(body, `</article>`); head < 0 || answers <= head || end <= answers {
		t.Fatalf("the form card must enclose its header followed by its answers: %s", body)
	}

	styleResponse := httptest.NewRecorder()
	renderer.Render(styleResponse, req, "", "styles", data, 200)
	style := extractStyleBlock(t, styleResponse.Body.String())
	for _, want := range []struct{ selector, declaration string }{
		{".timeline-form{", "padding:0"},
		{".timeline-form{", "border:1px solid var(--line-strong)"},
		{".timeline-form{", "border-radius:12px"},
		{".timeline-form{", "background:var(--card)"},
		{".timeline-form::before{", "top:15px"},
		{".timeline-form .timeline-entry-head{", "padding:8px 12px"},
		{".timeline-form .timeline-entry-head{", "border-bottom:1px solid var(--line)"},
		{".timeline-form .workflow-responses{", "margin:0"},
		{".timeline-form .workflow-responses{", "padding:4px 12px 8px"},
	} {
		if !cssRuleDeclares(style, want.selector, want.declaration) {
			t.Errorf("form card must declare %q in %q", want.declaration, want.selector)
		}
	}
}

// S4 removed the manual step and its stored solution from the model, but the
// historical workflow_manual_task rows stay in audit_events. A legacy row must
// still render as a plain event entry, labelled by its own narrative, with no
// Task/Solution detail block the model can no longer bind.
func TestTimelineLegacyManualTaskRendersByItsLabel(t *testing.T) {
	renderer := newTestRenderer(t, nil)
	req := httptest.NewRequest("GET", "/tickets/1", nil)
	req.Header.Set("HX-Request", "true")
	response := httptest.NewRecorder()
	data := detailData{View: &application.TicketView{Timeline: []application.TimelineItem{{
		Event:          &domain.AuditEvent{Actor: "Beto", Action: domain.ActionWorkflowManualTask, CreatedAt: time.Date(2026, 8, 20, 10, 0, 0, 0, time.UTC)},
		Summary:        "completed the task",
		Narrative:      "completed the task",
		ActorLabel:     "Beto",
		SuppressDetail: true,
	}}}}

	renderer.Render(response, req, "", "timeline", data, 200)
	body := response.Body.String()
	if response.Code != 200 {
		t.Fatalf("status = %d, body = %s", response.Code, body)
	}
	for _, want := range []string{
		`<article class="timeline-entry timeline-event">`,
		`<strong class="timeline-actor">Beto</strong> <span class="timeline-action">completed the task</span>`,
		`<div class="when"><time`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("a legacy manual completion must still render its label, missing %q in: %s", want, body)
		}
	}
	for _, gone := range []string{"workflow-manual-details", `<dt>Task</dt>`, `<dt>Solution</dt>`, "timeline-manual"} {
		if strings.Contains(body, gone) {
			t.Fatalf("a legacy manual completion must render no removed detail block, found %q in: %s", gone, body)
		}
	}
}

// The legacy row is labelled by the CATALOGUE narrative when the view model
// carries one (issue #335, S8), so a Spanish instance labels it in Spanish even
// though the step that produced it no longer exists.
func TestTimelineLegacyManualTaskFollowsTheInstanceLanguage(t *testing.T) {
	renderer := newTestRenderer(t, stubInterfaceLanguage{language: "es"})
	req := httptest.NewRequest("GET", "/tickets/1", nil)
	req.Header.Set("HX-Request", "true")
	response := httptest.NewRecorder()
	data := detailData{View: &application.TicketView{Timeline: []application.TimelineItem{{
		Event:          &domain.AuditEvent{Actor: "Beto", Action: domain.ActionWorkflowManualTask, CreatedAt: time.Date(2026, 8, 20, 10, 0, 0, 0, time.UTC)},
		NarrativeMsg:   application.MsgRef("tickets.timeline.narrative.completed_task"),
		ActorLabel:     "Beto",
		SuppressDetail: true,
	}}}}

	renderer.Render(response, req, "", "timeline", data, 200)
	body := response.Body.String()
	if !strings.Contains(body, `<strong class="timeline-actor">Beto</strong> <span class="timeline-action">completó la tarea</span>`) {
		t.Fatalf("a legacy manual completion must render its catalogued label, got: %s", body)
	}
}
