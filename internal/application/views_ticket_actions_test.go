package application_test

import (
	"strconv"
	"testing"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// Issue #541: the Activity sentences of the ticket actions. A reassignment, a
// cancellation, a reopen from cancelled and a rejected resolution each read as
// what the person did, and the typed text stays on the event for the card the
// template draws around it.

func stateEvent(actor string, actorID *int64, from, to string, note *string) domain.AuditEvent {
	field := "state"
	return domain.AuditEvent{Actor: actor, ActorUserID: actorID, Action: domain.ActionTransition,
		Field: &field, FromValue: &from, ToValue: &to, Note: note}
}

func TestTimelineTicketActionNarratives(t *testing.T) {
	agentID := int64(500)
	reason := "Duplicate of TKT-1"
	t.Run("reassignment names the new assignee as an emphasised value", func(t *testing.T) {
		f := seedAssignmentFixture(t)
		other := f.users.seed("Eva", "eva@example.com", true)
		field, from, to := "user", strconv.FormatInt(other.ID, 10), strconv.FormatInt(f.user.ID, 10)
		f.append(t, domain.AuditEvent{Actor: "Carla", ActorUserID: &agentID, Action: domain.ActionUpdate, Field: &field, FromValue: &from, ToValue: &to, Reason: &reason})
		item := singleItem(t, application.WithoutNotedResolutions(f.items(t)))
		want := application.MsgRef("tickets.timeline.narrative.reassigned_to", application.Text(f.user.Name))
		if !sameMsg(item.NarrativeMsg, want) || !item.EmphasizeArgs {
			t.Fatalf("narrative = %+v emphasize=%v, want %+v emphasised", item.NarrativeMsg, item.EmphasizeArgs, want)
		}
		if item.Narrative != "reassigned the ticket to "+f.user.Name {
			t.Fatalf("English narrative = %q", item.Narrative)
		}
	})
	t.Run("the first assignment keeps its sentence", func(t *testing.T) {
		f := seedAssignmentFixture(t)
		field, from, to := "user", "", strconv.FormatInt(f.user.ID, 10)
		f.append(t, domain.AuditEvent{Actor: "Carla", ActorUserID: &agentID, Action: domain.ActionUpdate, Field: &field, FromValue: &from, ToValue: &to})
		item := singleItem(t, application.WithoutNotedResolutions(f.items(t)))
		want := application.MsgRef("tickets.timeline.narrative.assigned_to", application.Text(f.user.Name))
		if !sameMsg(item.NarrativeMsg, want) || item.EmphasizeArgs {
			t.Fatalf("narrative = %+v emphasize=%v, want the unchanged assignment sentence", item.NarrativeMsg, item.EmphasizeArgs)
		}
	})
	for _, tc := range []struct {
		name, from, to string
		want           application.Msg
		wantEnglish    string
	}{
		{"cancelling", "in_progress", "cancelled", application.MsgRef("tickets.timeline.narrative.cancelled"), "cancelled the ticket"},
		{"reopening a cancelled ticket", "cancelled", "in_progress", application.MsgRef("tickets.timeline.narrative.reopened"), "reopened the ticket"},
		{"an agent reopening a resolution", "resolved", "in_progress", application.MsgRef("tickets.timeline.narrative.reopened"), "reopened the ticket"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := seedAssignmentFixture(t)
			f.append(t, stateEvent("Carla", &agentID, tc.from, tc.to, &reason))
			item := singleItem(t, application.WithoutNotedResolutions(f.items(t)))
			if !sameMsg(item.NarrativeMsg, tc.want) || item.Narrative != tc.wantEnglish {
				t.Fatalf("narrative = %+v / %q, want %+v / %q", item.NarrativeMsg, item.Narrative, tc.want, tc.wantEnglish)
			}
			if item.Event.Note == nil || *item.Event.Note != reason || item.SuppressDetail {
				t.Fatalf("the reason must stay visible under the entry, got note=%v suppress=%v", item.Event.Note, item.SuppressDetail)
			}
		})
	}
	t.Run("the requester rejecting the resolution", func(t *testing.T) {
		f := seedAssignmentFixture(t)
		requester := f.ticket.RequesterUserID
		if requester == nil {
			t.Fatal("fixture ticket has no requester")
		}
		f.append(t, stateEvent("Rita", requester, "resolved", "in_progress", &reason))
		item := singleItem(t, application.WithoutNotedResolutions(f.items(t)))
		if !sameMsg(item.NarrativeMsg, application.MsgRef("tickets.timeline.narrative.rejected_resolution")) || item.Narrative != "rejected the resolution" {
			t.Fatalf("narrative = %+v / %q, want the rejection sentence", item.NarrativeMsg, item.Narrative)
		}
	})
}

func sameMsg(a, b application.Msg) bool {
	if a.Key != b.Key || a.Raw != b.Raw || len(a.Args) != len(b.Args) {
		return false
	}
	for i := range a.Args {
		if a.Args[i].Key != b.Args[i].Key || a.Args[i].Value != b.Args[i].Value {
			return false
		}
	}
	return true
}

// TestTimelineClosingNoteIsTheOnlyResolvedEntry pins issue #541: when "Complete
// and resolve" leaves a closing note, Activity shows ONE entry for that
// resolution — "<actor> resolved the ticket" carrying the note — and not also
// the automatic "moved the ticket to resolved" line of the same transition.
// That is the page's projection (WithoutNotedResolutions): the shared
// TicketView.Timeline the API reads keeps both entries. Without a note the
// automatic line stays.
func TestTimelineClosingNoteIsTheOnlyResolvedEntry(t *testing.T) {
	agentID := int64(500)
	resolvedBy := func(f assignmentFixture, t *testing.T) {
		step := 1
		ev := stateEvent("workflow", nil, "in_progress", "resolved", nil)
		ev.StepIndex = &step
		f.append(t, ev)
	}
	t.Run("with a closing note", func(t *testing.T) {
		f := seedAssignmentFixture(t)
		resolvedBy(f, t)
		if err := f.comments.Add(t.Context(), &domain.Comment{TicketID: f.ticket.ID, Author: "Carla", AuthorUserID: &agentID,
			Body: "Restarted the ERP service.", Visibility: domain.CommentPublic, ClosingNote: true, CreatedAt: f.clock.now}); err != nil {
			t.Fatal(err)
		}
		shared := f.items(t)
		if len(shared) != 2 {
			t.Fatalf("the shared timeline must keep the note and the transition, got %+v", shared)
		}
		items := application.WithoutNotedResolutions(shared)
		if len(items) != 1 || !items[0].IsComment || !items[0].Comment.ClosingNote {
			t.Fatalf("page timeline = %+v, want the closing note alone", items)
		}
		if len(shared) != 2 || shared[1].Event == nil {
			t.Fatalf("the projection must not touch the shared timeline, got %+v", shared)
		}
	})
	t.Run("without a note", func(t *testing.T) {
		f := seedAssignmentFixture(t)
		resolvedBy(f, t)
		item := singleItem(t, application.WithoutNotedResolutions(f.items(t)))
		if item.IsComment || item.Event == nil || item.Narrative != "moved the ticket to resolved" {
			t.Fatalf("timeline = %+v, want the automatic resolved line", item)
		}
	})
	t.Run("a public comment at the same instant hides nothing", func(t *testing.T) {
		f := seedAssignmentFixture(t)
		resolvedBy(f, t)
		if err := f.comments.Add(t.Context(), &domain.Comment{TicketID: f.ticket.ID, Author: "Carla", AuthorUserID: &agentID,
			Body: "Plain reply.", Visibility: domain.CommentPublic, CreatedAt: f.clock.now}); err != nil {
			t.Fatal(err)
		}
		if items := application.WithoutNotedResolutions(f.items(t)); len(items) != 2 {
			t.Fatalf("timeline entries = %d, want the comment and the resolved line", len(items))
		}
	})
}

// TestTimelineActionCards pins the Activity rule of issue #541: an entry that
// carries text a person typed is drawn as a card tinted with the colour of its
// activity — cancel and a rejected resolution red, the closing note green, the
// hold amber, reopen and reassignment accent — and carries that text as its
// body. The same action without text (and any historical row that has none)
// stays a one-line entry. The hold's reason moved out of its sentence into the
// card body, so the sentence is the plain "put the ticket on hold".
func TestTimelineActionCards(t *testing.T) {
	agentID := int64(500)
	reason := "Duplicate of TKT-1.\nSee the other ticket."
	blank := "   "
	holdEvent := func(note *string) domain.AuditEvent {
		field := "on_hold"
		return domain.AuditEvent{Actor: "Carla", ActorUserID: &agentID, Action: domain.ActionHold, Field: &field, Note: note}
	}
	assignEvent := func(f assignmentFixture, from string, why *string) domain.AuditEvent {
		field, to := "user", strconv.FormatInt(f.user.ID, 10)
		return domain.AuditEvent{Actor: "Carla", ActorUserID: &agentID, Action: domain.ActionUpdate, Field: &field, FromValue: &from, ToValue: &to, Reason: why}
	}
	requesterEvent := func(f assignmentFixture, note *string) domain.AuditEvent {
		return stateEvent("Rita", f.ticket.RequesterUserID, "resolved", "in_progress", note)
	}
	for _, tc := range []struct {
		name     string
		event    func(f assignmentFixture) domain.AuditEvent
		wantTone string
		wantText string
	}{
		{"cancel with its reason", func(assignmentFixture) domain.AuditEvent {
			return stateEvent("Carla", &agentID, "in_progress", "cancelled", &reason)
		}, application.ActionToneRed, reason},
		{"historical cancel without a reason", func(assignmentFixture) domain.AuditEvent {
			return stateEvent("Carla", &agentID, "in_progress", "cancelled", nil)
		}, "", ""},
		{"rejected resolution with its reason", func(f assignmentFixture) domain.AuditEvent { return requesterEvent(f, &reason) }, application.ActionToneRed, reason},
		{"rejected resolution without a reason", func(f assignmentFixture) domain.AuditEvent { return requesterEvent(f, nil) }, "", ""},
		{"hold with its reason", func(assignmentFixture) domain.AuditEvent { return holdEvent(&reason) }, application.ActionToneAmber, reason},
		{"historical hold without a reason", func(assignmentFixture) domain.AuditEvent { return holdEvent(nil) }, "", ""},
		{"reopen with its reason", func(assignmentFixture) domain.AuditEvent {
			return stateEvent("Carla", &agentID, "cancelled", "in_progress", &reason)
		}, application.ActionToneAccent, reason},
		{"agent reopen of a resolution without a reason", func(assignmentFixture) domain.AuditEvent {
			return stateEvent("Carla", &agentID, "resolved", "in_progress", nil)
		}, "", ""},
		{"reassignment with its reason", func(f assignmentFixture) domain.AuditEvent {
			other := f.users.seed("Eva", "eva-card@example.com", true)
			return assignEvent(f, strconv.FormatInt(other.ID, 10), &reason)
		}, application.ActionToneAccent, reason},
		{"historical reassignment without a reason", func(f assignmentFixture) domain.AuditEvent {
			other := f.users.seed("Eva", "eva-card@example.com", true)
			return assignEvent(f, strconv.FormatInt(other.ID, 10), nil)
		}, "", ""},
		{"a blank stored text is no text", func(assignmentFixture) domain.AuditEvent {
			return stateEvent("Carla", &agentID, "in_progress", "cancelled", &blank)
		}, "", ""},
		{"a workflow completion keeps its answers out of Activity", func(assignmentFixture) domain.AuditEvent {
			return domain.AuditEvent{Actor: "Carla", ActorUserID: &agentID, Action: domain.ActionWorkflowManualTask, Note: &reason}
		}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := seedAssignmentFixture(t)
			f.append(t, tc.event(f))
			item := singleItem(t, application.WithoutNotedResolutions(f.items(t)))
			if item.ActionTone != tc.wantTone || item.ActionText != tc.wantText {
				t.Fatalf("card = tone %q text %q, want tone %q text %q", item.ActionTone, item.ActionText, tc.wantTone, tc.wantText)
			}
		})
	}

	t.Run("the hold sentence no longer carries its reason", func(t *testing.T) {
		for _, note := range []*string{&reason, nil} {
			f := seedAssignmentFixture(t)
			f.append(t, holdEvent(note))
			item := singleItem(t, f.items(t))
			if !sameMsg(item.NarrativeMsg, application.MsgRef("tickets.timeline.narrative.on_hold_no_reason")) || item.Narrative != "put the ticket on hold" {
				t.Fatalf("hold narrative = %+v / %q, want the plain sentence", item.NarrativeMsg, item.Narrative)
			}
		}
	})

	t.Run("comments", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			comment  domain.Comment
			wantTone string
		}{
			{"the closing note is green", domain.Comment{Body: "Restarted the ERP service.", Visibility: domain.CommentPublic, ClosingNote: true}, application.ActionToneGreen},
			{"a public comment stays neutral", domain.Comment{Body: "Plain reply.", Visibility: domain.CommentPublic}, ""},
			{"an internal comment keeps its own tint", domain.Comment{Body: "Staff only.", Visibility: domain.CommentInternal}, ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := seedAssignmentFixture(t)
				c := tc.comment
				c.TicketID, c.Author, c.AuthorUserID, c.CreatedAt = f.ticket.ID, "Carla", &agentID, f.clock.now
				if err := f.comments.Add(t.Context(), &c); err != nil {
					t.Fatal(err)
				}
				item := singleItem(t, f.items(t))
				if !item.IsComment || item.ActionTone != tc.wantTone || item.ActionText != "" {
					t.Fatalf("comment card = tone %q text %q, want tone %q and the body left to the comment", item.ActionTone, item.ActionText, tc.wantTone)
				}
			})
		}
	})
}
