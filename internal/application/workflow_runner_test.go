package application_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
	"github.com/heohlee/tkt/internal/i18n"
)

func wf(s ...domain.WorkflowStep) domain.WorkflowDefinition { return s }
func claim(d int64) domain.WorkflowStep {
	return domain.WorkflowStep{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: d, Strategy: domain.StrategyClaim}}
}
func least(d int64) domain.WorkflowStep {
	return domain.WorkflowStep{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: d, Strategy: domain.StrategyLeastLoaded}}
}
func fm(a domain.FormActor, f ...domain.FormField) domain.WorkflowStep {
	return domain.WorkflowStep{Type: domain.StepForm, Form: &domain.FormStep{Actor: a, Fields: f}}
}
func fieldlessPersonStep() domain.WorkflowStep {
	return personStep("do")
}

// pinnedVersion models the version an execution snapshot carries. A fixture that
// ends its definition with a terminal step is expressing the version's ON-FINISH
// setting (S5): that step is not authored, so it is stripped into OnFinish and
// the runner appends it again itself. Every step index in the expectations
// therefore stays exactly the same.
func pinnedVersion(def domain.WorkflowDefinition) (domain.WorkflowDefinition, domain.OnFinish) {
	if len(def) == 0 {
		return def, domain.OnFinishLeaveOpen
	}
	switch def[len(def)-1].Type {
	case domain.StepResolve:
		return def[:len(def)-1], domain.OnFinishResolve
	case domain.StepClose:
		return def[:len(def)-1], domain.OnFinishClose
	}
	return def, domain.OnFinishLeaveOpen
}

func snap(st domain.State, cur int, def domain.WorkflowDefinition) application.WorkflowExecutionSnapshot {
	n := time.Date(2026, 8, 20, 10, 0, 0, 0, time.UTC)
	t := &domain.Ticket{ID: 1, State: st, CreatedAt: n, UpdatedAt: n, RequesterUserID: ptr(int64(1))}
	authored, onFinish := pinnedVersion(def)
	return application.WorkflowExecutionSnapshot{Ticket: t, Run: &application.WorkflowRun{TicketID: 1, CurrentStepIndex: cur, Status: "active", StartedAt: n}, Workflow: authored, OnFinish: onFinish}
}
func TestWorkflowRunner_PositionConflict(t *testing.T) {
	r := application.NewWorkflowRunner(fixedClock())
	def := wf(claim(1), fm(domain.FormActorRequester, domain.FormField{Key: "k", Label: "l", Kind: domain.FieldShortText}))
	base := snap(domain.StateNew, 0, def)
	for _, tc := range []struct {
		name string
		s    application.WorkflowExecutionSnapshot
		p    int
	}{{"zero", base, 0}, {"negative", base, -1}, {"stale", base, 2}, {"mismatch", snap(domain.StateNew, 1, def), 1}, {"empty", snap(domain.StateNew, 0, nil), 1}} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := r.PlanComplete(context.Background(), tc.s, application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 9, ExpectedPosition: tc.p})
			if !errors.Is(err, domain.ErrWorkflowPositionConflict) {
				t.Fatalf("want conflict got %v", err)
			}
		})
	}
	t.Run("nil guards", func(t *testing.T) {
		s := snap(domain.StateNew, 0, def)
		s.Run = nil
		_, err := r.PlanComplete(context.Background(), s, application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 1, ExpectedPosition: 1})
		if !errors.Is(err, domain.ErrWorkflowPositionConflict) {
			t.Fatalf("want conflict")
		}
		s = snap(domain.StateNew, 0, def)
		s.Ticket = nil
		_, err = r.PlanComplete(context.Background(), s, application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 1, ExpectedPosition: 1})
		if !errors.Is(err, domain.ErrWorkflowPositionConflict) {
			t.Fatalf("want conflict")
		}
	})
}
func TestWorkflowRunner_LifecycleAndAssignment(t *testing.T) {
	r := application.NewWorkflowRunner(fixedClock())
	for _, st := range []domain.State{domain.StateResolved, domain.StateClosed, domain.StateCancelled} {
		t.Run("lifecycle "+string(st), func(t *testing.T) {
			_, err := r.PlanComplete(context.Background(), snap(st, 0, wf(claim(1))), application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 5, ExpectedPosition: 1})
			if err == nil || errors.Is(err, domain.ErrWorkflowPositionConflict) {
				t.Fatalf("want validation got %v", err)
			}
		})
	}
	t.Run("claim new transitions", func(t *testing.T) {
		pl, err := r.PlanComplete(context.Background(), snap(domain.StateNew, 0, wf(claim(42))), application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 7, ExpectedPosition: 1})
		if err != nil || len(pl.Operations) != 2 || pl.NextTicketState != domain.StateInProgress || pl.Result.Ticket.State != domain.StateInProgress {
			t.Fatalf("claim %+v %v", pl, err)
		}
		ca, ok := pl.Operations[0].(application.ClaimAssignmentOperation)
		if !ok || ca.DeskID != 42 || ca.AssigneeUserID != 7 {
			t.Fatalf("claim op %+v", pl.Operations[0])
		}
	})
	t.Run("claim in_progress no re-transition", func(t *testing.T) {
		pl, _ := r.PlanComplete(context.Background(), snap(domain.StateInProgress, 0, wf(claim(1))), application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 7, ExpectedPosition: 1})
		if pl.NextTicketState != domain.StateInProgress || len(pl.Operations) != 1 {
			t.Fatalf("no re-transition %+v", pl)
		}
		for _, op := range pl.Operations {
			if _, ok := op.(application.TransitionOperation); ok {
				t.Fatalf("unexpected transition op %+v", op)
			}
		}
	})
	t.Run("least_loaded no sql", func(t *testing.T) {
		pl, _ := r.PlanComplete(context.Background(), snap(domain.StateNew, 0, wf(least(5))), application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 7, ExpectedPosition: 1})
		if len(pl.Operations) != 2 {
			t.Fatalf("least ops %+v", pl.Operations)
		}
		lo, ok := pl.Operations[0].(application.LeastLoadedAssignmentOperation)
		if !ok || lo.DeskID != 5 {
			t.Fatalf("least op %+v", pl.Operations[0])
		}
	})
	t.Run("person form advances with no answers", func(t *testing.T) {
		s := snap(domain.StateNew, 0, wf(fieldlessPersonStep()))
		s.Ticket.UserID = ptr(int64(1))
		pl, err := r.PlanComplete(context.Background(), s, application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 1, ExpectedPosition: 1})
		if err != nil || pl.NextCursor != 1 || len(pl.Operations) != 2 {
			t.Fatalf("person step %v %+v", err, pl.Operations)
		}
		fa, ok := pl.Operations[0].(application.FormAnswerOperation)
		if !ok || string(fa.AnswersJSON) != "[]" {
			t.Fatalf("instructions-only answer = %+v, want the empty array", pl.Operations[0])
		}
		ws, ok := pl.Operations[1].(application.WorkflowStepOperation)
		if !ok || ws.Audit.Action != domain.ActionWorkflowAssigneeForm {
			t.Fatalf("person completion audit = %+v", pl.Operations[1])
		}
	})
	t.Run("terminal resolve from new completes", func(t *testing.T) {
		pl, err := r.PlanComplete(context.Background(), snap(domain.StateNew, 0, wf(domain.WorkflowStep{Type: domain.StepResolve})), application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 1, ExpectedPosition: 1})
		if err != nil {
			t.Fatalf("terminal resolve from new must plan: %v", err)
		}
		if len(pl.Operations) != 1 || pl.NextRunStatus != "completed" || pl.NextTicketState != domain.StateResolved {
			t.Fatalf("terminal resolve %+v", pl)
		}
	})
}
func TestWorkflowRunner_FormDecoding(t *testing.T) {
	r := application.NewWorkflowRunner(fixedClock())
	fields := []domain.FormField{{Key: "name", Label: "Name", Kind: domain.FieldShortText, Required: true}, {Key: "agree", Label: "Agree", Kind: domain.FieldCheckbox, Required: true}, {Key: "region", Label: "Region", Kind: domain.FieldSingleSelect, Required: false, Options: []string{"eu-west-1", "us-east-1"}}, {Key: "notes", Label: "Notes", Kind: domain.FieldLongText, Required: false}}
	def := wf(fm(domain.FormActorRequester, fields...))
	s0 := snap(domain.StateNew, 0, def)
	for _, tc := range []struct {
		name    string
		raw     application.RawPositionalValues
		wantErr bool
	}{{"checkbox absent required", application.RawPositionalValues{{Position: 0, Values: []string{"hi"}}}, true}, {"checkbox empty required", application.RawPositionalValues{{Position: 0, Values: []string{"a"}}, {Position: 1, Values: []string{""}}}, true}, {"checkbox on", application.RawPositionalValues{{Position: 0, Values: []string{"hi"}}, {Position: 1, Values: []string{"on"}}}, false}, {"checkbox true", application.RawPositionalValues{{Position: 0, Values: []string{"hi"}}, {Position: 1, Values: []string{"true"}}}, false}, {"checkbox invalid", application.RawPositionalValues{{Position: 0, Values: []string{"hi"}}, {Position: 1, Values: []string{"yes"}}}, true}, {"text trimmed", application.RawPositionalValues{{Position: 0, Values: []string{"  hello  "}}, {Position: 1, Values: []string{"on"}}}, false}, {"text blank required", application.RawPositionalValues{{Position: 0, Values: []string{"  "}}, {Position: 1, Values: []string{"on"}}}, true}, {"select optional empty", application.RawPositionalValues{{Position: 0, Values: []string{"x"}}, {Position: 1, Values: []string{"on"}}}, false}, {"select valid", application.RawPositionalValues{{Position: 0, Values: []string{"x"}}, {Position: 1, Values: []string{"on"}}, {Position: 2, Values: []string{"eu-west-1"}}}, false}, {"select invalid", application.RawPositionalValues{{Position: 0, Values: []string{"x"}}, {Position: 1, Values: []string{"on"}}, {Position: 2, Values: []string{"bad"}}}, true}, {"select padded rejected", application.RawPositionalValues{{Position: 0, Values: []string{"x"}}, {Position: 1, Values: []string{"on"}}, {Position: 2, Values: []string{" eu-west-1 "}}}, true}, {"unknown pos", application.RawPositionalValues{{Position: 0, Values: []string{"x"}}, {Position: 1, Values: []string{"on"}}, {Position: 5, Values: []string{"hi"}}}, true}, {"duplicate pos", application.RawPositionalValues{{Position: 0, Values: []string{"a"}}, {Position: 0, Values: []string{"b"}}}, true}, {"ambiguous", application.RawPositionalValues{{Position: 0, Values: []string{"a", "b"}}}, true}, {"extra beyond pinned", application.RawPositionalValues{{Position: 0, Values: []string{"x"}}, {Position: 1, Values: []string{"on"}}, {Position: 4, Values: []string{"hi"}}}, true}, {"typed array", application.RawPositionalValues{{Position: 0, Values: []string{"api-01"}}, {Position: 1, Values: []string{"true"}}, {Position: 2, Values: []string{"eu-west-1"}}, {Position: 3, Values: []string{""}}}, false}} {
		t.Run(tc.name, func(t *testing.T) {
			pl, err := r.PlanComplete(context.Background(), s0, application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 1, ExpectedPosition: 1, RawAnswers: tc.raw})
			if tc.wantErr && err == nil {
				t.Fatalf("want error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected %v", err)
			}
			if !tc.wantErr {
				fa := formAnswerOf(t, pl)
				var raw []json.RawMessage
				if err := json.Unmarshal(fa.AnswersJSON, &raw); err != nil || len(raw) != len(fields) {
					t.Fatalf("typed array %v", err)
				}
			}
		})
	}
	t.Run("trim and typed values", func(t *testing.T) {
		pl, _ := r.PlanComplete(context.Background(), s0, application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 1, ExpectedPosition: 1, RawAnswers: application.RawPositionalValues{{Position: 0, Values: []string{"  hello  "}}, {Position: 1, Values: []string{"on"}}}})
		fa := formAnswerOf(t, pl)
		var a []json.RawMessage
		_ = json.Unmarshal(fa.AnswersJSON, &a)
		var s string
		_ = json.Unmarshal(a[0], &s)
		if s != "hello" {
			t.Fatalf("trim %q", s)
		}
		pl2, _ := r.PlanComplete(context.Background(), s0, application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 1, ExpectedPosition: 1, RawAnswers: application.RawPositionalValues{{Position: 0, Values: []string{"api-01"}}, {Position: 1, Values: []string{"true"}}, {Position: 2, Values: []string{"eu-west-1"}}, {Position: 3, Values: []string{""}}}})
		fa2 := formAnswerOf(t, pl2)
		var arr []any
		_ = json.Unmarshal(fa2.AnswersJSON, &arr)
		if arr[0] != "api-01" || arr[1] != true {
			t.Fatalf("typed %v", arr)
		}
	})
	t.Run("optional checkbox absent stores false", func(t *testing.T) {
		f := []domain.FormField{{Key: "flag", Label: "Flag", Kind: domain.FieldCheckbox, Required: false}}
		s := snap(domain.StateNew, 0, wf(fm(domain.FormActorRequester, f...)))
		pl, err := r.PlanComplete(context.Background(), s, application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 1, ExpectedPosition: 1})
		if err != nil {
			t.Fatalf("%v", err)
		}
		var a []any
		if err := json.Unmarshal(formAnswerOf(t, pl).AnswersJSON, &a); err != nil || len(a) != 1 || a[0] != false {
			t.Fatalf("absent optional checkbox must store false, got %v (%v)", a, err)
		}
	})
	t.Run("optional checkbox empty stores false", func(t *testing.T) {
		f := []domain.FormField{{Key: "flag", Label: "Flag", Kind: domain.FieldCheckbox, Required: false}}
		s := snap(domain.StateNew, 0, wf(fm(domain.FormActorRequester, f...)))
		pl, err := r.PlanComplete(context.Background(), s, application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 1, ExpectedPosition: 1, RawAnswers: application.RawPositionalValues{{Position: 0, Values: []string{""}}}})
		if err != nil {
			t.Fatalf("%v", err)
		}
		var a []any
		if err := json.Unmarshal(formAnswerOf(t, pl).AnswersJSON, &a); err != nil || len(a) != 1 || a[0] != false {
			t.Fatalf("empty optional checkbox must store false, got %v (%v)", a, err)
		}
	})
	t.Run("optional checkbox on stores true", func(t *testing.T) {
		f := []domain.FormField{{Key: "flag", Label: "Flag", Kind: domain.FieldCheckbox, Required: false}}
		s := snap(domain.StateNew, 0, wf(fm(domain.FormActorRequester, f...)))
		pl, err := r.PlanComplete(context.Background(), s, application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 1, ExpectedPosition: 1, RawAnswers: application.RawPositionalValues{{Position: 0, Values: []string{"on"}}}})
		if err != nil {
			t.Fatalf("%v", err)
		}
		var a []any
		if err := json.Unmarshal(formAnswerOf(t, pl).AnswersJSON, &a); err != nil || len(a) != 1 || a[0] != true {
			t.Fatalf("ticked optional checkbox must store true, got %v (%v)", a, err)
		}
	})
	t.Run("required checkbox absent rejects", func(t *testing.T) {
		if _, err := r.PlanComplete(context.Background(), s0, application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 1, ExpectedPosition: 1, RawAnswers: application.RawPositionalValues{{Position: 0, Values: []string{"x"}}}}); err == nil {
			t.Fatalf("absent required checkbox must reject")
		}
	})
	t.Run("required checkbox error names the field", func(t *testing.T) {
		_, err := r.PlanComplete(context.Background(), s0, application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 1, ExpectedPosition: 1, RawAnswers: application.RawPositionalValues{{Position: 0, Values: []string{"hi"}}}})
		var v *domain.ValidationError
		if !errors.As(err, &v) || v.Field != "agree" || v.Message != "Step 1: Agree must be ticked" {
			t.Fatalf("required checkbox must reject with a field-named message, got %#v", err)
		}
	})
	t.Run("checkbox on stores true", func(t *testing.T) {
		pl, err := r.PlanComplete(context.Background(), s0, application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 1, ExpectedPosition: 1, RawAnswers: application.RawPositionalValues{{Position: 0, Values: []string{"x"}}, {Position: 1, Values: []string{"on"}}}})
		if err != nil {
			t.Fatalf("%v", err)
		}
		var a []any
		if err := json.Unmarshal(formAnswerOf(t, pl).AnswersJSON, &a); err != nil || len(a) != 4 || a[1] != true {
			t.Fatalf("checked checkbox must store true, got %v (%v)", a, err)
		}
	})
	t.Run("required select empty", func(t *testing.T) {
		f := []domain.FormField{{Key: "k", Label: "L", Kind: domain.FieldSingleSelect, Required: true, Options: []string{"a", "b"}}}
		s := snap(domain.StateNew, 0, wf(fm(domain.FormActorRequester, f...)))
		if _, err := r.PlanComplete(context.Background(), s, application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 1, ExpectedPosition: 1}); err == nil {
			t.Fatalf("want required")
		}
	})
	t.Run("no impersonation", func(t *testing.T) {
		raw := application.RawPositionalValues{{Position: 0, Values: []string{"imp"}}}
		pl, err := r.PlanComplete(context.Background(), snap(domain.StateNew, 0, wf(fm(domain.FormActorRequester, domain.FormField{Key: "real", Label: "Real", Kind: domain.FieldShortText, Required: true}))), application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 1, ExpectedPosition: 1, RawAnswers: raw})
		if err != nil {
			t.Fatalf("%v", err)
		}
		fa := formAnswerOf(t, pl)
		var a []string
		_ = json.Unmarshal(fa.AnswersJSON, &a)
		if a[0] != "imp" {
			t.Fatalf("pinned")
		}
	})
}

// TestWorkflowRunner_RequiredAnswerNamesTheLabelAndTheStep pins the message the
// operator reads when a required answer is missing (L24): it names the field by
// its label and the step the operator is standing on, never the field's
// zero-based position inside that step or its internal key. The summary of the
// error is the English wording the API returns, and the catalogue key plus its
// args are what a localized surface renders.
func TestWorkflowRunner_RequiredAnswerNamesTheLabelAndTheStep(t *testing.T) {
	r := application.NewWorkflowRunner(fixedClock())
	// The field sits at position 0 INSIDE a step that is the SECOND step, so a
	// field-indexed message and a step-indexed one cannot be confused.
	for _, tc := range []struct {
		name  string
		field domain.FormField
	}{
		{"short text", domain.FormField{Key: "field_0", Label: "Short summary", Kind: domain.FieldShortText, Required: true}},
		{"single select", domain.FormField{Key: "field_0", Label: "Region", Kind: domain.FieldSingleSelect, Required: true, Options: []string{"EU", "US"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			def := wf(claim(1), fm(domain.FormActorRequester, tc.field))
			_, err := r.PlanComplete(context.Background(), snap(domain.StateNew, 1, def), application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 1, ExpectedPosition: 2})
			var v *domain.ValidationError
			if !errors.As(err, &v) {
				t.Fatalf("a missing required answer must reject, got %#v", err)
			}
			want := "Step 2: " + tc.field.Label + " is required"
			if v.Key != "error.answers.required" {
				t.Errorf("required answer key = %q, want error.answers.required", v.Key)
			}
			if v.Message != want {
				t.Errorf("required answer message = %q, want %q", v.Message, want)
			}
			if len(v.Args) != 2 || v.Args[0] != 2 || v.Args[1] != tc.field.Label {
				t.Errorf("required answer args = %#v, want the step number 2 and the label %q", v.Args, tc.field.Label)
			}
			// The field key stays the anchoring identity for anything that needs to
			// point at the control; it is simply never the sentence.
			if v.Field != tc.field.Key {
				t.Errorf("required answer field = %q, want the anchoring key %q", v.Field, tc.field.Key)
			}
			if got := i18n.New(i18n.Spanish).Tf(v.Key, v.Args...); got != "Paso 2: falta completar "+tc.field.Label {
				t.Errorf("localized required answer = %q, want the label in the Spanish sentence", got)
			}
		})
	}
}

// TestWorkflowRunner_AnswerRejectionsNameTheLabelAndTheStep pins the sibling
// refusals (L25): an invalid option, an invalid checkbox value and an unticked
// required checkbox name the field by its label and the one-based step the
// operator is standing on, never the field's index inside that step or its
// internal key. The Spanish sentences are gender-neutral (L26): they never use
// an article or an adjective that has to agree with the label's grammatical
// gender, so they read the same for "Region" and for "Fecha".
func TestWorkflowRunner_AnswerRejectionsNameTheLabelAndTheStep(t *testing.T) {
	r := application.NewWorkflowRunner(fixedClock())
	// The field sits at position 0 INSIDE a step that is the SECOND step, so a
	// field-indexed message and a step-indexed one cannot be confused.
	for _, tc := range []struct {
		name  string
		field domain.FormField
		raw   []string
		key   string
		en    string
		es    string
		args  []any
	}{
		{
			name:  "invalid option",
			field: domain.FormField{Key: "field_0", Label: "Region", Kind: domain.FieldSingleSelect, Required: true, Options: []string{"EU", "US"}},
			raw:   []string{"Mars"},
			key:   "error.answers.invalid_option",
			en:    `Step 2: Region has an invalid option "Mars"`,
			es:    `Paso 2: Region no es una opción válida ("Mars")`,
			args:  []any{2, "Region", "Mars"},
		},
		{
			name:  "invalid checkbox value",
			field: domain.FormField{Key: "field_0", Label: "Signature", Kind: domain.FieldCheckbox},
			raw:   []string{"maybe"},
			key:   "error.answers.invalid_checkbox",
			en:    "Step 2: Signature has an invalid checkbox value",
			es:    "Paso 2: Signature no tiene un valor de casilla válido",
			args:  []any{2, "Signature"},
		},
		{
			name:  "unticked required checkbox",
			field: domain.FormField{Key: "field_0", Label: "Signature", Kind: domain.FieldCheckbox, Required: true},
			key:   "error.answers.must_be_ticked",
			en:    "Step 2: Signature must be ticked",
			es:    "Paso 2: falta marcar Signature",
			args:  []any{2, "Signature"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			def := wf(claim(1), fm(domain.FormActorRequester, tc.field))
			raw := application.RawPositionalValues{}
			if tc.raw != nil {
				raw = append(raw, application.RawPositionalValue{Position: 0, Values: tc.raw})
			}
			_, err := r.PlanComplete(context.Background(), snap(domain.StateNew, 1, def), application.CompleteWorkflowCommand{TicketID: 1, ActorUserID: 1, ExpectedPosition: 2, RawAnswers: raw})
			var v *domain.ValidationError
			if !errors.As(err, &v) {
				t.Fatalf("the rejected answer must carry a validation error, got %#v", err)
			}
			if v.Key != tc.key {
				t.Errorf("key = %q, want %q", v.Key, tc.key)
			}
			if v.Message != tc.en {
				t.Errorf("message = %q, want %q", v.Message, tc.en)
			}
			if len(v.Args) != len(tc.args) {
				t.Fatalf("args = %#v, want %#v", v.Args, tc.args)
			}
			for i := range tc.args {
				if v.Args[i] != tc.args[i] {
					t.Errorf("args[%d] = %#v, want %#v", i, v.Args[i], tc.args[i])
				}
			}
			// The field key stays the anchoring identity for anything that has to
			// point at the control; it is simply never the sentence.
			if v.Field != tc.field.Key {
				t.Errorf("field = %q, want the anchoring key %q", v.Field, tc.field.Key)
			}
			if got := i18n.New(i18n.Spanish).Tf(v.Key, v.Args...); got != tc.es {
				t.Errorf("localized = %q, want %q", got, tc.es)
			}
		})
	}
}
