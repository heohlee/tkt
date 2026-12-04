package domain_test

import (
	"testing"

	"github.com/heohlee/tkt/internal/domain"
)

func assignStep(desk int64, s domain.AssignmentStrategy) domain.WorkflowStep {
	return domain.WorkflowStep{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: desk, Strategy: s}}
}

func formStep(actor domain.FormActor, instructions string, fields ...domain.FormField) domain.WorkflowStep {
	return domain.WorkflowStep{Type: domain.StepForm, Form: &domain.FormStep{Actor: actor, Instructions: instructions, Fields: fields}}
}

func shortText(key string) domain.FormField {
	return domain.FormField{Key: key, Label: "Label " + key, Kind: domain.FieldShortText}
}

func TestWorkflow_Validate(t *testing.T) {
	cs := []struct {
		n string
		d domain.WorkflowDefinition
		v bool
	}{
		{"empty", domain.WorkflowDefinition{}, false},
		{"unknown type", domain.WorkflowDefinition{{Type: "unknown"}}, false},
		{"removed manual_task type", domain.WorkflowDefinition{{Type: "manual_task"}}, false},
		{"removed resolve_ticket type", domain.WorkflowDefinition{{Type: "resolve_ticket"}}, false},
		{"removed close_ticket type", domain.WorkflowDefinition{{Type: "close_ticket"}}, false},
		{"assign missing desk", domain.WorkflowDefinition{assignStep(0, domain.StrategyClaim)}, false},
		{"assign bad strategy", domain.WorkflowDefinition{assignStep(1, "random")}, false},
		{"assign with form config", domain.WorkflowDefinition{{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: 1, Strategy: domain.StrategyClaim}, Form: &domain.FormStep{}}}, false},
		{"form bad actor", domain.WorkflowDefinition{formStep("other", "", shortText("k"))}, false},
		{"form without instructions and fields", domain.WorkflowDefinition{formStep(domain.FormActorRequester, "   ")}, false},
		{"form with instructions only", domain.WorkflowDefinition{formStep(domain.FormActorAssignee, "Provision the server")}, true},
		{"form with fields only", domain.WorkflowDefinition{formStep(domain.FormActorRequester, "", shortText("k"))}, true},
		{"form with instructions and fields", domain.WorkflowDefinition{formStep(domain.FormActorAssignee, "Do it", shortText("k"))}, true},
		{"whitespace key", domain.WorkflowDefinition{formStep(domain.FormActorRequester, "", domain.FormField{Key: "   ", Label: "L", Kind: domain.FieldShortText})}, false},
		{"duplicate key across steps", domain.WorkflowDefinition{formStep(domain.FormActorRequester, "", shortText("k1 ")), formStep(domain.FormActorAssignee, "", shortText(" k1"))}, false},
		{"select <2", domain.WorkflowDefinition{formStep(domain.FormActorRequester, "", domain.FormField{Key: "k", Label: "L", Kind: domain.FieldSingleSelect, Options: []string{"only"}})}, false},
		{"duplicate option trim", domain.WorkflowDefinition{formStep(domain.FormActorRequester, "", domain.FormField{Key: "k", Label: "L", Kind: domain.FieldSingleSelect, Options: []string{" a ", "a"}})}, false},
		{"options on non-select", domain.WorkflowDefinition{formStep(domain.FormActorRequester, "", domain.FormField{Key: "k", Label: "L", Kind: domain.FieldShortText, Options: []string{"x"}})}, false},
		{"valid minimal", domain.WorkflowDefinition{assignStep(1, domain.StrategyClaim)}, true},
	}
	for _, c := range cs {
		t.Run(c.n, func(t *testing.T) {
			ok := len(c.d.Validate()) == 0
			if ok != c.v {
				t.Fatalf("got valid=%v want %v issues=%+v", ok, c.v, c.d.Validate())
			}
		})
	}
}

func TestWorkflow_Validate_EmptyFormNamesTheStep(t *testing.T) {
	iss := domain.WorkflowDefinition{assignStep(1, domain.StrategyClaim), formStep(domain.FormActorRequester, "")}.Validate()
	if len(iss) != 1 {
		t.Fatalf("want one issue, got %+v", iss)
	}
	got := iss[0]
	if got.Step != 2 || got.Key != "error.workflow.form_empty" ||
		got.Message != "Step 2: add instructions or at least one field" {
		t.Fatalf("want form_empty on step 2, got %+v", got)
	}
}

func TestWorkflow_OnFinishValid(t *testing.T) {
	for _, f := range []domain.OnFinish{domain.OnFinishLeaveOpen, domain.OnFinishResolve, domain.OnFinishClose} {
		if !f.Valid() {
			t.Fatalf("%q must be valid", f)
		}
	}
	for _, f := range []domain.OnFinish{"", "resolve_ticket", "close_ticket", "open"} {
		if f.Valid() {
			t.Fatalf("%q must be invalid", f)
		}
	}
}

func TestWorkflow_CanonicalBytesEqualAfterTrim(t *testing.T) {
	a := domain.WorkflowDefinition{formStep(domain.FormActorAssignee, "  Do it  ")}
	b := domain.WorkflowDefinition{formStep(domain.FormActorAssignee, "Do it")}
	ba, _ := a.MarshalCanonical()
	bb, _ := b.MarshalCanonical()
	if string(ba) != string(bb) {
		t.Fatalf("canonical must be equal after trim: %s vs %s", ba, bb)
	}
	if _, err := domain.ParseWorkflowDefinition([]byte(`[{"type":"form","unknown_field":1}]`)); err == nil {
		t.Fatal("unknown fields must be rejected")
	}
	if _, err := domain.ParseWorkflowDefinition([]byte(`[{"type":"manual_task","manual_task":{"instructions":"x"}}]`)); err == nil {
		t.Fatal("the removed manual_task config must be rejected")
	}
}

// TestWorkflow_ValidateForSave pins the single save gate: shape findings plus
// desk facts, every one blocking, and no warnings for human steps reached
// before any assignment.
func TestWorkflow_ValidateForSave(t *testing.T) {
	lookup := func(id int64) (string, int, bool) {
		switch id {
		case 1:
			return "Support", 2, true
		case 2:
			return "Empty", 0, true
		}
		return "", 0, false
	}
	cs := []struct {
		n    string
		d    domain.WorkflowDefinition
		want []string // issue keys in order
	}{
		{"valid", domain.WorkflowDefinition{assignStep(1, domain.StrategyLeastLoaded)}, nil},
		{"assignee step before any routing saves", domain.WorkflowDefinition{formStep(domain.FormActorAssignee, "Do it")}, nil},
		{"missing desk", domain.WorkflowDefinition{assignStep(9, domain.StrategyClaim)}, []string{"error.workflow.choose_desk"}},
		{"empty desk claim", domain.WorkflowDefinition{assignStep(2, domain.StrategyClaim)}, []string{"error.workflow.no_members"}},
		{"empty desk least loaded", domain.WorkflowDefinition{assignStep(2, domain.StrategyLeastLoaded)}, []string{"error.workflow.no_members"}},
		{"shape issue reported once", domain.WorkflowDefinition{assignStep(0, domain.StrategyClaim)}, []string{"error.workflow.choose_desk"}},
		{"shape and desk", domain.WorkflowDefinition{formStep(domain.FormActorRequester, ""), assignStep(2, domain.StrategyClaim)}, []string{"error.workflow.form_empty", "error.workflow.no_members"}},
	}
	for _, c := range cs {
		t.Run(c.n, func(t *testing.T) {
			got := c.d.ValidateForSave(lookup)
			if len(got) != len(c.want) {
				t.Fatalf("want %v, got %+v", c.want, got)
			}
			for i, k := range c.want {
				if got[i].Key != k || got[i].Message == "" {
					t.Fatalf("issue %d: want key %s, got %+v", i, k, got[i])
				}
			}
		})
	}
	iss := domain.WorkflowDefinition{assignStep(1, domain.StrategyClaim), assignStep(2, domain.StrategyClaim)}.ValidateForSave(lookup)
	if len(iss) != 1 {
		t.Fatalf("want one issue, got %+v", iss)
	}
	got := iss[0]
	if got.Step != 2 || got.Reason != "Empty has no active members" ||
		got.Message != "Step 2: nobody can take it — Empty has no active members. Add someone to Empty, or choose another desk." {
		t.Fatalf("empty desk issue must name step and desk, got %+v", got)
	}
}

// TestWorkflowDefinitionAcceptsTheBuilderWireFormat parses the EXACT string the
// builder posts (S8: one wire format) and proves the save gate accepts it. The
// browser encodes the whole definition as JSON; that document must be a
// definition the domain reads and validates as valid, never a shape it rejects
// for a difference the operator cannot see.
func TestWorkflowDefinitionAcceptsTheBuilderWireFormat(t *testing.T) {
	wire := `[{"type":"assign_to_desk","assign_to_desk":{"desk_id":2,"strategy":"claim"}},{"type":"form","form":{"actor":"assignee","instructions":"Check the laptop","fields":[{"key":"field_1","label":"Summary","kind":"short_text","required":true},{"key":"field_2","label":"Category","kind":"single_select","required":false,"options":["Bug","Feature"]}]}}]`
	definition, err := domain.ParseWorkflowDefinition([]byte(wire))
	if err != nil {
		t.Fatalf("the builder wire format must parse: %v", err)
	}
	if len(definition) != 2 {
		t.Fatalf("parsed %d steps, want 2: %+v", len(definition), definition)
	}
	// Desk 2 exists and has one member who could act on a ticket.
	lookup := func(deskID int64) (string, int, bool) {
		if deskID == 2 {
			return "Support", 1, true
		}
		return "", 0, false
	}
	if issues := definition.ValidateForSave(lookup); len(issues) > 0 {
		t.Fatalf("the builder wire format must pass the save gate, got %+v", issues)
	}
}

func TestWorkflow_WithFinish(t *testing.T) {
	d := domain.WorkflowDefinition{formStep(domain.FormActorAssignee, "Do it")}
	cs := []struct {
		f    domain.OnFinish
		want []domain.StepType
	}{
		{domain.OnFinishLeaveOpen, []domain.StepType{domain.StepForm}},
		{domain.OnFinishResolve, []domain.StepType{domain.StepForm, domain.StepResolve}},
		{domain.OnFinishClose, []domain.StepType{domain.StepForm, domain.StepClose}},
	}
	for _, c := range cs {
		got := d.WithFinish(c.f)
		if len(got) != len(c.want) {
			t.Fatalf("%s: want %v, got %+v", c.f, c.want, got)
		}
		for i, typ := range c.want {
			if got[i].Type != typ {
				t.Fatalf("%s: step %d want %s, got %s", c.f, i, typ, got[i].Type)
			}
		}
		if len(got.Validate()) == 0 && c.f != domain.OnFinishLeaveOpen {
			t.Fatalf("%s: a runtime finish step must never validate as authored", c.f)
		}
	}
	if len(d) != 1 {
		t.Fatal("WithFinish must not modify the receiver")
	}
}
