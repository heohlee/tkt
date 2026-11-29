package sqlite

import (
	"context"
	"errors"
	"testing"

	"github.com/heohlee/tkt/internal/domain"
)

// Desk persistence covers the desk-management CRUD and N:N membership
// contract over the real 0003 schema.
func TestDeskStoreCRUDAndMembership(t *testing.T) {
	s := newTestDB(t)
	ctx := context.Background()
	store := newDeskStore(s.db)

	desk := &domain.Desk{Name: "Support", Description: "Customer support", CreatedAt: testClock}
	if err := store.Create(ctx, desk); err != nil {
		t.Fatalf("create desk: %v", err)
	}
	if desk.ID == 0 {
		t.Fatal("create desk did not assign an ID")
	}

	agentID := seedUser(t, s, "Agent", "agent@example.com", true)
	adminID := seedUserRaw(t, s, "Admin", "admin@example.com", "admin")
	if err := store.AddMember(ctx, desk.ID, agentID, testClock); err != nil {
		t.Fatalf("add agent member: %v", err)
	}
	if err := store.AddMember(ctx, desk.ID, adminID, testClock); err != nil {
		t.Fatalf("add admin member: %v", err)
	}

	members, err := store.ListMembers(ctx, desk.ID)
	if err != nil {
		t.Fatalf("list members: %v", err)
	}
	if len(members) != 2 || members[0].ID != agentID || members[1].ID != adminID {
		t.Fatalf("members = %+v, want agent then admin", members)
	}

	desk.Name = "Customer Support"
	desk.Description = "Updated support description"
	if err := store.Update(ctx, desk); err != nil {
		t.Fatalf("rename desk: %v", err)
	}
	desks, err := store.List(ctx)
	if err != nil {
		t.Fatalf("list desks: %v", err)
	}
	if len(desks) != 2 || desks[0].Name != "General" || desks[1].Name != "Customer Support" || desks[1].Description != "Updated support description" {
		t.Fatalf("desks = %+v, want General and renamed desk with description", desks)
	}

	if err := store.RemoveMember(ctx, desk.ID, agentID); err != nil {
		t.Fatalf("remove member: %v", err)
	}
	members, err = store.ListMembers(ctx, desk.ID)
	if err != nil {
		t.Fatalf("list members after remove: %v", err)
	}
	if len(members) != 1 || members[0].ID != adminID {
		t.Fatalf("members after remove = %+v, want only admin", members)
	}

	if err := store.Delete(ctx, desk.ID); err != nil {
		t.Fatalf("delete desk: %v", err)
	}
	if _, err := store.GetByID(ctx, desk.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("get deleted desk = %v, want ErrNotFound", err)
	}
}

func TestDeskStoreRejectsDuplicateNameAndUserMember(t *testing.T) {
	s := newTestDB(t)
	ctx := context.Background()
	store := newDeskStore(s.db)

	desk := &domain.Desk{Name: "Support", CreatedAt: testClock}
	if err := store.Create(ctx, desk); err != nil {
		t.Fatal(err)
	}
	if err := store.Create(ctx, &domain.Desk{Name: "Support", CreatedAt: testClock}); !errors.Is(err, domain.ErrDuplicate) {
		t.Fatalf("duplicate create = %v, want ErrDuplicate", err)
	}

	userID := seedUserRaw(t, s, "Customer", "customer@example.com", "user")
	err := store.AddMember(ctx, desk.ID, userID, testClock)
	if err == nil {
		t.Fatal("adding a user-role member must be rejected")
	}
	members, err := store.ListMembers(ctx, desk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 0 {
		t.Fatalf("rejected user member must not persist, got %+v", members)
	}
}

// TestDeskStoreListActiveMemberCountsUsesTheSaveGateEligibility pins the picker's
// count to the save gate's own predicate: an active agent or admin counts, a
// deactivated member never does, and a desk with none is ABSENT from the map so
// the caller can render it as unstaffed.
func TestDeskStoreListActiveMemberCountsUsesTheSaveGateEligibility(t *testing.T) {
	s := newTestDB(t)
	ctx := context.Background()
	store := newDeskStore(s.db)

	staffed := &domain.Desk{Name: "Support", CreatedAt: testClock}
	empty := &domain.Desk{Name: "Facilities", CreatedAt: testClock}
	for _, desk := range []*domain.Desk{staffed, empty} {
		if err := store.Create(ctx, desk); err != nil {
			t.Fatalf("create desk %s: %v", desk.Name, err)
		}
	}
	agent := seedUserRaw(t, s, "Ana Agent", "ana@example.com", "agent")
	admin := seedUserRaw(t, s, "Ada Admin", "ada@example.com", "admin")
	gone := seedUserRaw(t, s, "Gabe Gone", "gabe@example.com", "agent")
	for _, userID := range []int64{agent, admin, gone} {
		if err := store.AddMember(ctx, staffed.ID, userID, testClock); err != nil {
			t.Fatalf("add member %d: %v", userID, err)
		}
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE users SET active = 0 WHERE id = ?`, gone); err != nil {
		t.Fatalf("deactivate member: %v", err)
	}

	counts, err := store.ListActiveMemberCounts(ctx)
	if err != nil {
		t.Fatalf("list active member counts: %v", err)
	}
	if counts[staffed.ID] != 2 {
		t.Errorf("staffed desk count = %d, want 2 (a deactivated agent never counts)", counts[staffed.ID])
	}
	if _, ok := counts[empty.ID]; ok {
		t.Errorf("a desk with no takeable member must be absent from the map, got %+v", counts)
	}
}
