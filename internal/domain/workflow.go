package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

type StepType string

// A workflow has two kinds of step. A desk step routes the ticket to a desk; a
// form step asks a person (the requester or the assignee) to do something: read
// its instructions, fill its fields, or both. What happens when the last step
// completes is not a step but a setting of the version (OnFinish).
const (
	StepAssignToDesk StepType = "assign_to_desk"
	StepForm         StepType = "form"
)

// OnFinish is what a workflow does to its ticket when its last step completes.
type OnFinish string

const (
	OnFinishLeaveOpen OnFinish = "leave_open"
	OnFinishResolve   OnFinish = "resolve"
	OnFinishClose     OnFinish = "close"
)

// Runtime-only steps. A run walks its definition followed by the version's
// on-finish setting as one final automatic step (WithFinish). An authored
// definition never contains them: Validate rejects them as unknown types.
const (
	StepResolve StepType = "resolve_ticket"
	StepClose   StepType = "close_ticket"
)

// WithFinish returns the steps a run walks: a copy of d followed by the runtime
// step of f, or d alone when f leaves the ticket open. Step indexes of d are
// unchanged, so a stored cursor means the same step in both.
func (d WorkflowDefinition) WithFinish(f OnFinish) WorkflowDefinition {
	out := d.Clone()
	switch f {
	case OnFinishResolve:
		out = append(out, WorkflowStep{Type: StepResolve})
	case OnFinishClose:
		out = append(out, WorkflowStep{Type: StepClose})
	}
	return out
}

// Valid reports whether f is one of the three settings.
func (f OnFinish) Valid() bool {
	return f == OnFinishLeaveOpen || f == OnFinishResolve || f == OnFinishClose
}

type AssignmentStrategy string

const (
	StrategyClaim       AssignmentStrategy = "claim"
	StrategyLeastLoaded AssignmentStrategy = "least_loaded"
)

type FormActor string

const (
	FormActorRequester FormActor = "requester"
	FormActorAssignee  FormActor = "assignee"
)

type FieldKind string

const (
	FieldShortText    FieldKind = "short_text"
	FieldLongText     FieldKind = "long_text"
	FieldCheckbox     FieldKind = "checkbox"
	FieldSingleSelect FieldKind = "single_select"
)

type WorkflowDefinition []WorkflowStep

type WorkflowStep struct {
	Type         StepType          `json:"type"`
	AssignToDesk *AssignToDeskStep `json:"assign_to_desk,omitempty"`
	Form         *FormStep         `json:"form,omitempty"`
}
type AssignToDeskStep struct {
	DeskID   int64              `json:"desk_id"`
	Strategy AssignmentStrategy `json:"strategy"`
}
type FormStep struct {
	Actor        FormActor   `json:"actor"`
	Instructions string      `json:"instructions,omitempty"`
	Fields       []FormField `json:"fields"`
}
type FormField struct {
	Key      string    `json:"key"`
	Label    string    `json:"label"`
	Kind     FieldKind `json:"kind"`
	Required bool      `json:"required"`
	Options  []string  `json:"options,omitempty"`
}
type WorkflowValidationIssue struct {
	Step    int
	Field   string
	Message string
	// Reason is the same finding WITHOUT the step prefix, for a surface that names
	// the step itself: a badge, a table row, a summary line. Message is what the
	// builder shows beside a step; Reason is what a one-line label can carry.
	Reason string
	// ReasonKey and ReasonArgs name the same one-line Reason as structured data
	// for the presentation layer, exactly as Key/Args do for Message: a badged
	// surface follows the instance language while the domain keeps the English
	// Reason as its source. An issue built without a ReasonKey renders its
	// Reason verbatim.
	ReasonKey  string
	ReasonArgs []any
	// Key and Args name the same finding as structured data: Key is a catalogue
	// entry every shipped locale carries and Args are the values its sentence
	// interpolates (a step position, a field key, a desk name). The English
	// Message stays the domain's single source of the wording, and the
	// presentation layer resolves the key through the active instance language;
	// an issue built without a key renders its Message verbatim (issue #335, S8).
	Key  string
	Args []any
}

// issueAdder records one validation finding. key names the catalogue entry for
// the same finding (empty when the message is internal detail); message is the
// English wording; args interpolate the localized sentence.
type issueAdder func(step int, field, key, message string, args ...any)

func (d WorkflowDefinition) Validate() []WorkflowValidationIssue {
	var issues []WorkflowValidationIssue
	add := issueAdder(func(s int, f, key, m string, args ...any) {
		issues = append(issues, WorkflowValidationIssue{Step: s, Field: f, Message: m, Key: key, Args: args})
	})
	// addKeyed records a fixed finding that has a catalogue key: the English
	// message stays the domain's wording and the key lets a localized surface
	// render the same finding.
	addKeyed := func(s int, f, key, m string) {
		issues = append(issues, WorkflowValidationIssue{Step: s, Field: f, Message: m, Key: key})
	}
	if len(d) == 0 {
		addKeyed(1, "steps", "error.workflow_min_steps", "workflow must have at least one step")
		return issues
	}
	seen := map[string]int{}
	for i, s := range d {
		n := i + 1
		switch s.Type {
		case StepAssignToDesk, StepForm:
		default:
			add(n, "type", "error.workflow.unknown_step_type", fmt.Sprintf("Step %d: unknown step type %q", n, s.Type), n, string(s.Type))
			continue
		}
		switch s.Type {
		case StepAssignToDesk:
			if s.AssignToDesk == nil || s.Form != nil {
				add(n, "type", "error.workflow.assign_config", fmt.Sprintf("Step %d: assign_to_desk requires exactly assign_to_desk config", n), n)
				continue
			}
			validateAssign(n, s.AssignToDesk, add)
		case StepForm:
			if s.Form == nil || s.AssignToDesk != nil {
				add(n, "type", "error.workflow.form_config", fmt.Sprintf("Step %d: form requires exactly form config", n), n)
				continue
			}
			validateForm(n, s.Form, seen, add)
		}
	}
	return issues
}

// DeskLookup resolves a desk to its name and to the number of members who could
// actually act on a ticket: active users holding agent, admin or root. That is
// the same eligibility the executor's least_loaded selection uses, so saving and
// assignment never disagree about who is available. found=false means no such
// desk.
type DeskLookup func(deskID int64) (name string, members int, found bool)

// ValidateForSave is the single gate a definition passes before it becomes a
// version: its shape (Validate) and the desks it names. Every finding blocks
// saving; there are no warnings. A desk step must name an existing desk with at
// least one active member, otherwise no ticket could ever be taken from it.
func (d WorkflowDefinition) ValidateForSave(desks DeskLookup) []WorkflowValidationIssue {
	issues := d.Validate()
	for i, s := range d {
		n := i + 1
		if s.Type != StepAssignToDesk || s.AssignToDesk == nil || s.AssignToDesk.DeskID <= 0 {
			continue // a shape problem, already reported by Validate
		}
		name, members, found := desks(s.AssignToDesk.DeskID)
		if !found {
			issues = append(issues, WorkflowValidationIssue{Step: n, Field: "desk_id",
				Key: "error.workflow.choose_desk", Args: []any{n},
				Message:   fmt.Sprintf("Step %d: choose a desk", n),
				ReasonKey: "error.workflow_reason.choose_desk", Reason: "choose a desk"})
			continue
		}
		if members == 0 {
			issues = append(issues, WorkflowValidationIssue{Step: n, Field: "desk_id",
				Key: "error.workflow.no_members", Args: []any{n, name, name},
				Message: fmt.Sprintf(
					"Step %d: nobody can take it — %s has no active members. Add someone to %s, or choose another desk.",
					n, name, name),
				ReasonKey: "error.workflow_reason.no_members", ReasonArgs: []any{name},
				Reason: fmt.Sprintf("%s has no active members", name)})
		}
	}
	return issues
}

func validateAssign(n int, ad *AssignToDeskStep, add issueAdder) {
	if ad.DeskID <= 0 {
		add(n, "desk_id", "error.workflow.choose_desk", fmt.Sprintf("Step %d: choose a desk", n), n)
	}
	if ad.Strategy != StrategyClaim && ad.Strategy != StrategyLeastLoaded {
		add(n, "strategy", "error.workflow.strategy", fmt.Sprintf("Step %d: strategy must be claim or least_loaded", n), n)
	}
}
func validateForm(n int, f *FormStep, seen map[string]int, add issueAdder) {
	a := FormActor(strings.TrimSpace(string(f.Actor)))
	if a != FormActorRequester && a != FormActorAssignee {
		add(n, "actor", "error.workflow.form_actor", fmt.Sprintf("Step %d: form actor must be requester or assignee", n), n)
	}
	if len(f.Fields) == 0 && strings.TrimSpace(f.Instructions) == "" {
		add(n, "fields", "error.workflow.form_empty", fmt.Sprintf("Step %d: add instructions or at least one field", n), n)
	}
	for _, fld := range f.Fields {
		k, l := strings.TrimSpace(fld.Key), strings.TrimSpace(fld.Label)
		if k == "" {
			add(n, "key", "error.workflow.field_key_required", fmt.Sprintf("Step %d: field key is required", n), n)
		}
		if l == "" {
			add(n, "label", "error.workflow.field_label_required", fmt.Sprintf("Step %d: field label is required", n), n)
		}
		if k != "" {
			if p, ok := seen[k]; ok {
				add(n, "key", "error.workflow.duplicate_field_key", fmt.Sprintf("Step %d: duplicate field key %q (also in step %d)", n, k, p), n, k, p)
			} else {
				seen[k] = n
			}
		}
		switch fld.Kind {
		case FieldShortText, FieldLongText, FieldCheckbox, FieldSingleSelect:
		default:
			add(n, "kind", "error.workflow.unknown_field_kind", fmt.Sprintf("Step %d: unknown field kind %q", n, fld.Kind), n, string(fld.Kind))
			continue
		}
		if fld.Kind != FieldSingleSelect && len(fld.Options) > 0 {
			add(n, "options", "error.workflow.options_not_allowed", fmt.Sprintf("Step %d: options are only allowed for single_select", n), n)
		}
		if fld.Kind == FieldSingleSelect {
			tr := []string{}
			for _, o := range fld.Options {
				tr = append(tr, strings.TrimSpace(o))
			}
			ne := []string{}
			for _, o := range tr {
				if o != "" {
					ne = append(ne, o)
				}
			}
			if len(ne) < 2 {
				add(n, "options", "error.workflow.select_options", fmt.Sprintf("Step %d: single_select requires at least two options", n), n)
			} else {
				m := map[string]bool{}
				for _, o := range ne {
					if m[o] {
						add(n, "options", "error.workflow.duplicate_option", fmt.Sprintf("Step %d: duplicate option %q", n, o), n, o)
						break
					}
					m[o] = true
				}
				for _, o := range tr {
					if o == "" {
						add(n, "options", "error.workflow.empty_option", fmt.Sprintf("Step %d: option must not be empty", n), n)
						break
					}
				}
			}
		}
	}
}

// Clone returns a deep copy of d that preserves EVERY nil-vs-empty distinction
// (PR5 second-attempt gate blocker 1): a nil definition stays nil, a non-nil
// empty definition stays a non-nil empty slice, nil Form.Fields stay nil
// (non-nil empty Fields stay non-nil empty), and nil per-field Options stay
// nil (non-nil empty Options stay non-nil empty), while every closed config
// pointer (AssignToDesk/Form), every field value, and every
// Options slice is deep-copied into fresh allocations. The clone shares NO
// step, config pointer, field, or option with the source, so mutating the
// original (or a store/caller-owned object) can never alter a captured
// snapshot. Clone is the application trust boundary's capture mechanism;
// canonical normalization (normalizedCopy) is intentionally NOT built on it so
// historical canonical bytes stay byte-for-byte stable for incomplete drafts.
func (d WorkflowDefinition) Clone() WorkflowDefinition {
	if d == nil {
		return nil
	}
	o := make(WorkflowDefinition, len(d))
	for i, s := range d {
		ns := WorkflowStep{Type: s.Type}
		if s.AssignToDesk != nil {
			ad := *s.AssignToDesk
			ns.AssignToDesk = &ad
		}
		if s.Form != nil {
			nf := FormStep{Actor: s.Form.Actor, Instructions: s.Form.Instructions}
			if s.Form.Fields != nil {
				nf.Fields = make([]FormField, len(s.Form.Fields))
				for j, f := range s.Form.Fields {
					nf.Fields[j] = f
					if f.Options != nil {
						nf.Fields[j].Options = make([]string, len(f.Options))
						copy(nf.Fields[j].Options, f.Options)
					}
				}
			}
			ns.Form = &nf
		}
		o[i] = ns
	}
	return o
}

// normalizedCopy is the EXACT historical canonical shape-walk (8350e5a),
// restored verbatim (PR5 second-attempt gate blocker 2). It does NOT delegate
// to Clone because the canonical contract is byte-for-byte stable for
// INCOMPLETE drafts: notably a non-nil empty Form.Fields must canonicalize as
// "fields":null (built with nil-append), never "fields":[] (what Clone's
// nil-preserving copy would emit). Every string is trimmed (type, strategy,
// actor, field key/label/kind, instructions) and options are trimmed only for
// single_select keyed on the pre-trim kind, in the historical order. The
// receiver is never mutated.
func (d WorkflowDefinition) normalizedCopy() WorkflowDefinition {
	o := make(WorkflowDefinition, len(d))
	for i, s := range d {
		ns := WorkflowStep{Type: StepType(strings.TrimSpace(string(s.Type)))}
		if s.AssignToDesk != nil {
			ns.AssignToDesk = &AssignToDeskStep{DeskID: s.AssignToDesk.DeskID, Strategy: AssignmentStrategy(strings.TrimSpace(string(s.AssignToDesk.Strategy)))}
		}
		if s.Form != nil {
			nf := FormStep{Actor: FormActor(strings.TrimSpace(string(s.Form.Actor))), Instructions: strings.TrimSpace(s.Form.Instructions)}
			for _, f := range s.Form.Fields {
				nf.Fields = append(nf.Fields, FormField{Key: strings.TrimSpace(f.Key), Label: strings.TrimSpace(f.Label), Kind: FieldKind(strings.TrimSpace(string(f.Kind))), Required: f.Required, Options: trimOpts(f.Options, f.Kind)})
			}
			ns.Form = &nf
		}
		o[i] = ns
	}
	return o
}
func trimOpts(o []string, k FieldKind) []string {
	if k != FieldSingleSelect {
		return nil
	}
	if o == nil {
		return nil
	}
	r := make([]string, len(o))
	for i, v := range o {
		r[i] = strings.TrimSpace(v)
	}
	return r
}
func (d WorkflowDefinition) MarshalCanonical() ([]byte, error) {
	return json.Marshal(d.normalizedCopy())
}
func ParseWorkflowDefinition(b []byte) (WorkflowDefinition, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var d WorkflowDefinition
	if err := dec.Decode(&d); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, fmt.Errorf("trailing data")
	}
	return d, nil
}
