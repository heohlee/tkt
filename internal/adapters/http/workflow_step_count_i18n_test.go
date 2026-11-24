package httpadapter

import (
	"strings"
	"testing"

	"github.com/heohlee/tkt/internal/domain"
	"github.com/heohlee/tkt/internal/i18n"
)

// A message reference interpolates STRINGS: application.Arg carries a string
// value (application.Text/Value) and MsgValues stringifies every argument, so a
// catalogue sentence reached through that path that names a numeric verb renders
// "%!d(string=2)" in every locale. The builder's summaries are resolved through
// the translator directly, and these tests pin the copy the collapsed card shows
// and, more generally, that no builder surface can print a broken verb.

func TestWorkflowStepSummariesInterpolate(t *testing.T) {
	for _, tc := range []struct{ locale, one, two string }{
		{"en", "1 field", "2 fields"}, {"es", "1 campo", "2 campos"},
	} {
		tr := i18n.New(tc.locale)
		for _, n := range []int{1, 2} {
			step := domain.WorkflowStep{Type: domain.StepForm, Form: &domain.FormStep{
				Actor:  domain.FormActorRequester,
				Fields: make([]domain.FormField, n),
			}}
			got := workflowStepSummary(tr, step, nil)
			want := tc.one
			if n == 2 {
				want = tc.two
			}
			if !strings.HasSuffix(got, want) {
				t.Errorf("%s %d-field summary = %q, want it to end with %q", tc.locale, n, got, want)
			}
		}
	}
}

// TestMessagesNeverRenderABrokenVerb is the general guard for the same defect
// class: the surfaces whose copy is composed as a message reference (the
// builder's step summaries and validation findings, the catalog badge, the
// timeline narrative, the ticket list's unrunnable reason) are rendered in both
// shipped locales and must never contain fmt's bad-verb marker.
func TestMessagesNeverRenderABrokenVerb(t *testing.T) {
	catalog := fixtureCategoriesIndexData()
	timeline := fixtureDetailData()

	for _, locale := range []string{"en", "es"} {
		builder := builderPageWithRefusedSubmission()
		builder.OnFinish = domain.OnFinishResolve
		for name, body := range map[string]string{
			"workflow builder": renderLocalized(t, locale, "category_workflow", "", builder),
			"catalog":          renderLocalized(t, locale, "categories_index", "categories_background", catalog),
			"timeline":         renderLocalized(t, locale, "tickets_show", "timeline", timeline),
		} {
			if strings.Contains(body, "%!") {
				t.Errorf("%s (%s) rendered a broken format verb: %.600s", name, locale, body)
			}
		}
	}
}
