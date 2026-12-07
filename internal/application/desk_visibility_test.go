package application_test

import (
	"context"
	"errors"
	"testing"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// Desk visibility (issue #543) at the policy boundary: every actor kind against
// every ticket action, through the real services over the port fakes.
//
// A desk teammate is an agent who is an active member of the ticket's desk. The
// fake ticket store does not derive the desk (the SQLite filters own that, and
// prove it in their own table); a test names the desk's members on the fake, and
// the services must do the rest: open the ticket, the timeline with its internal
// notes, the files, the follow control and the mention list to a teammate, let
// them comment and take the ticket over for themselves with a reason, and refuse
// every other change as forbidden. An agent outside the desk still meets a ticket
// that does not exist, and following or a removed membership grants nothing.

// outcome is the expected answer of one action: it succeeds, the ticket does not
// exist for the actor, the action is forbidden, or the request is refused as
// invalid (a role that cannot assign at all).
type outcome string

const (
	allow     outcome = "allow"
	notFound  outcome = "not found"
	forbidden outcome = "forbidden"
	invalid   outcome = "invalid"
)

// deskVisibilityHarness is one ticket of a desk, the people around it and every
// service an action needs, all over the same fakes.
type deskVisibilityHarness struct {
	*ticketHarness
	followers   *fakeFollowerStore
	followSvc   *application.FollowService
	commentsSvc *application.CommentService
	attachSvc   *application.AttachmentService
	searchSvc   *application.SearchService
	attachments *fakeAttachmentStore
	ticket      domain.Ticket
	actors      map[string]domain.User
	assigneeID  int64
}

// The actor kinds of the table.
var deskVisibilityActors = []string{"requester", "assignee", "teammate", "other desk", "removed from desk", "deactivated", "follower", "admin", "root"}

func newDeskVisibilityHarness(t *testing.T) *deskVisibilityHarness {
	t.Helper()
	h := &deskVisibilityHarness{ticketHarness: newTicketHarness(), actors: map[string]domain.User{}}
	h.followers = newFakeFollowerStore(h.users)
	h.followSvc = application.NewFollowService(h.tickets, h.users, h.followers, h.clock)
	h.svc.WithFollowers(h.followSvc)
	commentTx := newFakeCommentUnitOfWork(h.comments)
	commentTx.followers = h.followers
	h.commentsSvc = application.NewCommentService(h.tickets, h.comments, h.users, commentTx, h.clock).WithFollowers(h.followSvc)
	h.attachments = &fakeAttachmentStore{files: map[int64]application.StoredAttachment{}}
	h.attachSvc = application.NewAttachmentService(h.tickets, h.attachments)
	h.searchSvc = application.NewSearchService(h.tickets, &fakeSearchStore{tickets: h.tickets})

	h.actors["requester"] = h.users.seedRole("Rita", "rita@example.com", domain.RoleUser, true)
	h.actors["assignee"] = h.users.seedRole("Bruno", "bruno@example.com", domain.RoleAgent, true)
	h.actors["teammate"] = h.users.seedRole("Eva", "eva@example.com", domain.RoleAgent, true)
	h.actors["other desk"] = h.users.seedRole("Hugo", "hugo@example.com", domain.RoleAgent, true)
	h.actors["removed from desk"] = h.users.seedRole("Rosa", "rosa@example.com", domain.RoleAgent, true)
	h.actors["deactivated"] = h.users.seedRole("Dani", "dani@example.com", domain.RoleAgent, false)
	h.actors["follower"] = h.users.seedRole("Fede", "fede@example.com", domain.RoleAgent, true)
	h.actors["admin"] = h.users.seedRole("Ada", "ada@example.com", domain.RoleAdmin, true)
	h.actors["root"] = h.users.seedRole("Ro", "ro@example.com", domain.RoleRoot, true)
	h.assigneeID = h.actors["assignee"].ID

	cat := h.categories.seed("General")
	h.ticket = h.tickets.seed(domain.Ticket{
		Title: "Production server down", CategoryID: cat.ID, RequesterUserID: ptr(h.actors["requester"].ID),
		UserID: ptr(h.assigneeID), Priority: domain.PriorityCritical, State: domain.StateInProgress,
		CreatedAt: h.clock.now, UpdatedAt: h.clock.now,
	})
	// The desk: the holder and the teammate are active members. The removed
	// member left it, and the store's desk arm never admits an inactive account,
	// so neither is a member any more; the follower and the other desk's agent
	// never were.
	h.tickets.setDeskTeammate(h.ticket.ID, h.assigneeID, true)
	h.tickets.setDeskTeammate(h.ticket.ID, h.actors["teammate"].ID, true)
	h.tickets.setDeskTeammate(h.ticket.ID, h.actors["removed from desk"].ID, true)
	h.tickets.setDeskTeammate(h.ticket.ID, h.actors["removed from desk"].ID, false)
	h.followers.seedFollow(h.ticket.ID, h.actors["follower"].ID)

	// An internal note and a public file on the timeline.
	if err := h.comments.Add(context.Background(), &domain.Comment{TicketID: h.ticket.ID, Author: "Bruno", AuthorUserID: ptr(h.assigneeID), AuthorRole: domain.RoleAgent,
		Body: "Disk on db01 is full", Visibility: domain.CommentInternal, CreatedAt: h.clock.now}); err != nil {
		t.Fatalf("seed internal note: %v", err)
	}
	h.attachments.files[1] = application.StoredAttachment{Attachment: domain.Attachment{ID: 1, TicketID: h.ticket.ID,
		FileName: "logs.txt"}, Visibility: domain.CommentPublic}
	return h
}

// setTicket rewrites the stored ticket before an action that needs another
// state (on hold, cancelled).
func (h *deskVisibilityHarness) setTicket(mod func(*domain.Ticket)) {
	stored := h.tickets.tickets[h.ticket.ID]
	mod(stored)
}

// outcomeOf classifies an action's error.
func outcomeOf(err error) outcome {
	var forbiddenErr *domain.ForbiddenError
	var validation *domain.ValidationError
	switch {
	case err == nil:
		return allow
	case errors.Is(err, domain.ErrNotFound):
		return notFound
	case errors.As(err, &forbiddenErr):
		return forbidden
	case errors.As(err, &validation):
		return invalid
	default:
		return outcome("unexpected: " + err.Error())
	}
}

// deskVisibilityActions is every action of the table, each run on a fresh
// harness so no action sees another's write.
var deskVisibilityActions = []struct {
	name string
	run  func(h *deskVisibilityHarness, actor domain.User) error
}{
	{"view", func(h *deskVisibilityHarness, actor domain.User) error {
		view, err := h.svc.GetByID(context.Background(), actor, h.ticket.ID)
		if err != nil {
			return err
		}
		// Staff who can view the ticket read its internal notes; the requester
		// never does.
		internal := false
		for _, c := range view.Comments {
			internal = internal || c.Visibility == domain.CommentInternal
		}
		if internal != (actor.Role != domain.RoleUser) {
			return errors.New("internal notes visibility does not follow the role")
		}
		return nil
	}},
	{"list", func(h *deskVisibilityHarness, actor domain.User) error {
		res, err := h.searchSvc.Search(context.Background(), actor, application.TicketQuery{}, 1)
		if err != nil {
			return err
		}
		for _, tk := range res.Tickets {
			if tk.ID == h.ticket.ID {
				return nil
			}
		}
		return &domain.NotFoundError{Kind: "ticket", ID: h.ticket.ID}
	}},
	{"comment public", func(h *deskVisibilityHarness, actor domain.User) error {
		_, err := h.commentsSvc.Add(context.Background(), actor, h.ticket.ID, "Checked the logs", "public")
		return err
	}},
	{"comment internal", func(h *deskVisibilityHarness, actor domain.User) error {
		_, err := h.commentsSvc.Add(context.Background(), actor, h.ticket.ID, "Staff only", "internal")
		return err
	}},
	{"attach", func(h *deskVisibilityHarness, actor domain.User) error {
		_, err := h.commentsSvc.AddWithAttachments(context.Background(), actor, h.ticket.ID, "Screenshot", "public",
			[]domain.AttachmentUpload{{FileName: "notes.txt", Data: []byte("db01 /var at 100%")}})
		return err
	}},
	{"download attachment", func(h *deskVisibilityHarness, actor domain.User) error {
		_, err := h.attachSvc.Download(context.Background(), actor, 1)
		return err
	}},
	{"follow", func(h *deskVisibilityHarness, actor domain.User) error {
		return h.followSvc.Follow(context.Background(), actor, h.ticket.ID)
	}},
	{"mention-eligible", func(h *deskVisibilityHarness, actor domain.User) error {
		caller := h.actors["admin"]
		if actor.ID == caller.ID {
			caller = h.actors["root"]
		}
		people, err := h.followSvc.MentionCandidates(context.Background(), caller, h.ticket.ID)
		if err != nil {
			return err
		}
		for _, p := range people {
			if p.ID == actor.ID {
				return nil
			}
		}
		return &domain.NotFoundError{Kind: "candidate", ID: actor.ID}
	}},
	{"reassign to self", func(h *deskVisibilityHarness, actor domain.User) error {
		if actor.ID == h.assigneeID {
			// The holder hands it on instead: "self" is already theirs.
			_, err := h.svc.Assign(context.Background(), actor, h.ticket.ID, ptr(h.actors["teammate"].ID), "Going on leave")
			return err
		}
		_, err := h.svc.Assign(context.Background(), actor, h.ticket.ID, &actor.ID, "Covering the absence")
		return err
	}},
	{"reassign to other", func(h *deskVisibilityHarness, actor domain.User) error {
		target := h.actors["other desk"].ID
		if actor.ID == target {
			target = h.actors["teammate"].ID
		}
		_, err := h.svc.Assign(context.Background(), actor, h.ticket.ID, &target, "Handing over")
		return err
	}},
	{"resolve", func(h *deskVisibilityHarness, actor domain.User) error {
		_, err := h.svc.Transition(context.Background(), actor, h.ticket.ID, domain.StateResolved, "")
		return err
	}},
	{"hold", func(h *deskVisibilityHarness, actor domain.User) error {
		_, err := h.svc.PutOnHold(context.Background(), actor, h.ticket.ID, "Waiting for the vendor")
		return err
	}},
	{"resume", func(h *deskVisibilityHarness, actor domain.User) error {
		h.setTicket(func(t *domain.Ticket) {
			since := h.clock.now
			t.OnHoldSince, t.OnHoldReason = &since, "Waiting"
		})
		_, err := h.svc.ResumeFromHold(context.Background(), actor, h.ticket.ID)
		return err
	}},
	{"cancel", func(h *deskVisibilityHarness, actor domain.User) error {
		_, err := h.svc.Transition(context.Background(), actor, h.ticket.ID, domain.StateCancelled, "Duplicate")
		return err
	}},
	{"reopen", func(h *deskVisibilityHarness, actor domain.User) error {
		h.setTicket(func(t *domain.Ticket) { t.State = domain.StateCancelled })
		_, err := h.svc.Transition(context.Background(), actor, h.ticket.ID, domain.StateInProgress, "Still failing")
		return err
	}},
	{"complete step", func(h *deskVisibilityHarness, actor domain.User) error {
		stored := *h.tickets.tickets[h.ticket.ID]
		_, err := application.NewWorkflowRunner(h.clock).WithFollowers(h.followSvc).PlanComplete(context.Background(),
			application.WorkflowExecutionSnapshot{
				Ticket:   &stored,
				Run:      &application.WorkflowRun{TicketID: stored.ID, CurrentStepIndex: 0, Status: "active", StartedAt: h.clock.now},
				Workflow: domain.WorkflowDefinition{{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorAssignee, Instructions: "Handle the ticket"}}},
			},
			application.CompleteWorkflowCommand{TicketID: stored.ID, ActorUserID: actor.ID, ActorName: actor.Name, ActorRole: actor.Role, ExpectedPosition: 1})
		return err
	}},
	{"change priority", func(h *deskVisibilityHarness, actor domain.User) error {
		_, err := h.svc.Update(context.Background(), actor, h.ticket.ID, domain.TicketUpdate{Priority: ptr(domain.PriorityLow)})
		return err
	}},
	{"change title", func(h *deskVisibilityHarness, actor domain.User) error {
		_, err := h.svc.Update(context.Background(), actor, h.ticket.ID, domain.TicketUpdate{Title: ptr("Server down")})
		return err
	}},
}

// deskVisibilityMatrix is the access matrix as implemented, one row per actor
// in deskVisibilityActors order and one column per action in
// deskVisibilityActions order.
//
//	view list pub int attach download follow mention self other resolve hold resume cancel reopen step priority title
var deskVisibilityMatrix = map[string][]outcome{
	// The requester keeps exactly today's access: their own ticket, public
	// comments and files, no staff surface and no change but their own replies.
	"requester": {allow, allow, allow, forbidden, allow, allow, notFound, notFound, invalid, invalid, forbidden, forbidden, forbidden, forbidden, forbidden, forbidden, forbidden, forbidden},
	// The holder does everything an agent may do with their own ticket. Their
	// "reassign to self" is handing it to a teammate (with a reason).
	"assignee": {allow, allow, allow, allow, allow, allow, allow, allow, allow, allow, allow, allow, allow, allow, allow, allow, allow, allow},
	// The teammate views, comments, attaches, follows and is mentioned, and takes
	// the ticket over for themselves; every other change is forbidden.
	"teammate": {allow, allow, allow, allow, allow, allow, allow, allow, allow, forbidden, forbidden, forbidden, forbidden, forbidden, forbidden, forbidden, forbidden, forbidden},
	// Outside the desk the ticket does not exist (completing a step is refused by
	// the form's own actor rule; the HTTP route reads the ticket first and 404s).
	"other desk":        {notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, forbidden, notFound, notFound},
	"removed from desk": {notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, forbidden, notFound, notFound},
	"deactivated":       {notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, forbidden, notFound, notFound},
	// Following grants nothing.
	"follower": {notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, notFound, forbidden, notFound, notFound},
	// Admin and root keep the whole queue; an assignee form step answers to the
	// assignee only, with no role bypass.
	"admin": {allow, allow, allow, allow, allow, allow, allow, allow, allow, allow, allow, allow, allow, allow, allow, forbidden, allow, allow},
	"root":  {allow, allow, allow, allow, allow, allow, allow, allow, allow, allow, allow, allow, allow, allow, allow, forbidden, allow, allow},
}

func TestDeskVisibilityPolicyTable(t *testing.T) {
	for _, kind := range deskVisibilityActors {
		row := deskVisibilityMatrix[kind]
		if len(row) != len(deskVisibilityActions) {
			t.Fatalf("matrix row %q has %d cells, want %d", kind, len(row), len(deskVisibilityActions))
		}
		for i, action := range deskVisibilityActions {
			t.Run(kind+"/"+action.name, func(t *testing.T) {
				h := newDeskVisibilityHarness(t)
				actor := h.actors[kind]
				before := *h.tickets.tickets[h.ticket.ID]
				got := outcomeOf(action.run(h, actor))
				if got != row[i] {
					t.Fatalf("%s %s = %s, want %s", kind, action.name, got, row[i])
				}
				// A refused change leaves the ticket as it was.
				if got != allow && action.name != "resume" && action.name != "reopen" {
					after := *h.tickets.tickets[h.ticket.ID]
					if after.State != before.State || after.Priority != before.Priority || after.Title != before.Title ||
						(after.UserID == nil) != (before.UserID == nil) || (after.UserID != nil && *after.UserID != *before.UserID) ||
						(after.OnHoldSince == nil) != (before.OnHoldSince == nil) {
						t.Fatalf("a refused %s changed the ticket: %+v -> %+v", action.name, before, after)
					}
				}
			})
		}
	}
}

// TestDeskTeammateMustGiveAReasonToTakeTheTicket: taking a teammate's ticket over
// is a reassignment, so it needs its reason like any other.
func TestDeskTeammateMustGiveAReasonToTakeTheTicket(t *testing.T) {
	h := newDeskVisibilityHarness(t)
	teammate := h.actors["teammate"]
	_, err := h.svc.Assign(context.Background(), teammate, h.ticket.ID, &teammate.ID, "  ")
	var reason *domain.ReassignReasonRequiredError
	if !errors.As(err, &reason) {
		t.Fatalf("Assign without a reason = %v, want the reassignment reason refusal", err)
	}
	if got := h.tickets.tickets[h.ticket.ID].UserID; got == nil || *got != h.assigneeID {
		t.Fatalf("assignee = %v, want the holder kept", got)
	}
	// Clearing the assignee is the holder's call too.
	if _, err := h.svc.Assign(context.Background(), teammate, h.ticket.ID, nil, ""); outcomeOf(err) != forbidden {
		t.Fatalf("a teammate clearing the assignee = %v, want forbidden", err)
	}
}

// TestDeskTeammateIsNotNotifiedForBeingInTheDesk: being a teammate is not a
// subscription (issue #543, rule 8). A change on the ticket tells the teammate
// nothing until they follow it or are mentioned, and a mention makes them a
// follower exactly as before.
func TestDeskTeammateIsNotNotifiedForBeingInTheDesk(t *testing.T) {
	h := newDeskVisibilityHarness(t)
	ctx := context.Background()
	teammate := h.actors["teammate"]
	if _, err := h.svc.Update(ctx, h.actors["assignee"], h.ticket.ID, domain.TicketUpdate{Priority: ptr(domain.PriorityHigh)}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	for _, n := range h.tx.notifications {
		if n.UserID == teammate.ID {
			t.Fatalf("the teammate was told %+v without following the ticket", n)
		}
	}
	if _, err := h.commentsSvc.Add(ctx, h.actors["assignee"], h.ticket.ID, "@Eva can you look at db01?", "internal"); err != nil {
		t.Fatalf("Add mention: %v", err)
	}
	if following, _ := h.followers.IsFollowing(ctx, h.ticket.ID, teammate.ID); !following {
		t.Fatal("a mentioned teammate must become a follower")
	}
	if _, err := h.svc.Update(ctx, h.actors["assignee"], h.ticket.ID, domain.TicketUpdate{Priority: ptr(domain.PriorityLow)}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	told := false
	for _, n := range h.tx.notifications {
		told = told || (n.UserID == teammate.ID && n.Kind == domain.NotificationPriorityChanged)
	}
	if !told {
		t.Fatal("a following teammate must hear the priority change")
	}
}
