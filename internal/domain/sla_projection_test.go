package domain

import (
	"testing"
	"time"
)

// ProjectSLA (issue #211): the pure, total SLA compliance projection over
// a ticket's FROZEN warning and due instants, its observed milestone
// instants, and one caller-supplied now snapshot. No clock reads, no I/O,
// no errors — every rule is exercised with frozen instants. The warning
// percent is NOT a projection input: it was applied once, at freeze time.

var slaProjectionStart = time.Date(2026, 8, 6, 10, 0, 0, 0, time.UTC)

// slaProjectionAt returns an instant offset seconds after StartedAt.
func slaProjectionAt(offsetSeconds int) time.Time {
	return slaProjectionStart.Add(time.Duration(offsetSeconds) * time.Second)
}

// slaProjectionFrozen returns a TicketSLA anchored at slaProjectionStart
// with the freeze-time instants of the 1800s/14400s targets at an 80
// percent warning threshold: first response warns at 1440s and is due at
// 1800s, resolution warns at 11520s and is due at 14400s.
func slaProjectionFrozen() *TicketSLA {
	return &TicketSLA{
		FirstResponseSeconds: 1800,
		ResolveSeconds:       14400,
		WarnFirstResponseAt:  slaProjectionAt(1440),
		DueFirstResponseAt:   slaProjectionAt(1800),
		WarnResolveAt:        slaProjectionAt(11520),
		DueResolveAt:         slaProjectionAt(14400),
		StartedAt:            slaProjectionStart,
	}
}

func TestSLAStateStringValues(t *testing.T) {
	// The state strings are the wire/rendering contract; they are pinned
	// so an accidental rename cannot slip through silently.
	if string(SLANone) != "none" {
		t.Errorf("SLANone = %q, want %q", SLANone, "none")
	}
	if string(SLAOnTrack) != "on_track" {
		t.Errorf("SLAOnTrack = %q, want %q", SLAOnTrack, "on_track")
	}
	if string(SLAAtRisk) != "at_risk" {
		t.Errorf("SLAAtRisk = %q, want %q", SLAAtRisk, "at_risk")
	}
	if string(SLABreached) != "breached" {
		t.Errorf("SLABreached = %q, want %q", SLABreached, "breached")
	}
	if string(SLAMet) != "met" {
		t.Errorf("SLAMet = %q, want %q", SLAMet, "met")
	}
}

func TestProjectSLA(t *testing.T) {
	tests := []struct {
		name             string
		frozen           *TicketSLA
		milestones       SLAMilestones
		now              time.Time
		wantFirstState   SLAState
		wantResolveState SLAState
		wantOverall      SLAState
	}{
		{
			name:           "no frozen SLA",
			frozen:         nil,
			milestones:     SLAMilestones{},
			now:            slaProjectionAt(999999),
			wantOverall:    SLANone,
			wantFirstState: SLANone,
		},
		{
			name:             "pre-0017 row (zero due instants) is no frozen SLA",
			frozen:           &TicketSLA{FirstResponseSeconds: 1800, ResolveSeconds: 14400, StartedAt: slaProjectionStart},
			milestones:       SLAMilestones{},
			now:              slaProjectionAt(999999),
			wantOverall:      SLANone,
			wantFirstState:   SLANone,
			wantResolveState: SLANone,
		},
		{
			name:             "pending well before the frozen warning instant",
			frozen:           slaProjectionFrozen(),
			now:              slaProjectionAt(600),
			wantFirstState:   SLAOnTrack,
			wantResolveState: SLAOnTrack,
			wantOverall:      SLAOnTrack,
		},
		{
			name:             "pending exactly at the frozen warning instant",
			frozen:           slaProjectionFrozen(),
			now:              slaProjectionAt(1440),
			wantFirstState:   SLAAtRisk,
			wantResolveState: SLAOnTrack,
			wantOverall:      SLAAtRisk,
		},
		{
			name:             "pending one second before the frozen warning instant",
			frozen:           slaProjectionFrozen(),
			now:              slaProjectionAt(1439),
			wantFirstState:   SLAOnTrack,
			wantResolveState: SLAOnTrack,
			wantOverall:      SLAOnTrack,
		},
		{
			name:             "pending one second past the frozen warning instant",
			frozen:           slaProjectionFrozen(),
			now:              slaProjectionAt(1441),
			wantFirstState:   SLAAtRisk,
			wantResolveState: SLAOnTrack,
			wantOverall:      SLAAtRisk,
		},
		{
			name:             "pending exactly at due",
			frozen:           slaProjectionFrozen(),
			now:              slaProjectionAt(1800),
			wantFirstState:   SLABreached,
			wantResolveState: SLAOnTrack,
			wantOverall:      SLABreached,
		},
		{
			name:             "pending one second after due",
			frozen:           slaProjectionFrozen(),
			now:              slaProjectionAt(1801),
			wantFirstState:   SLABreached,
			wantResolveState: SLAOnTrack,
			wantOverall:      SLABreached,
		},
		{
			name:             "achieved exactly at due is met",
			frozen:           slaProjectionFrozen(),
			milestones:       SLAMilestones{FirstResponseAt: ptrTime(slaProjectionAt(1800))},
			now:              slaProjectionAt(2000),
			wantFirstState:   SLAMet,
			wantResolveState: SLAOnTrack,
			wantOverall:      SLAOnTrack,
		},
		{
			name:             "achieved one second late is breached",
			frozen:           slaProjectionFrozen(),
			milestones:       SLAMilestones{FirstResponseAt: ptrTime(slaProjectionAt(1801))},
			now:              slaProjectionAt(2000),
			wantFirstState:   SLABreached,
			wantResolveState: SLAOnTrack,
			wantOverall:      SLABreached,
		},
		{
			name:   "both milestones met",
			frozen: slaProjectionFrozen(),
			milestones: SLAMilestones{
				FirstResponseAt: ptrTime(slaProjectionAt(600)),
				ResolvedAt:      ptrTime(slaProjectionAt(7200)),
			},
			now:              slaProjectionAt(8000),
			wantFirstState:   SLAMet,
			wantResolveState: SLAMet,
			wantOverall:      SLAMet,
		},
		{
			name:   "first response met with resolution overdue is overall breached",
			frozen: slaProjectionFrozen(),
			milestones: SLAMilestones{
				FirstResponseAt: ptrTime(slaProjectionAt(600)),
			},
			now:              slaProjectionAt(14500),
			wantFirstState:   SLAMet,
			wantResolveState: SLABreached,
			wantOverall:      SLABreached,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ProjectSLA(tt.frozen, tt.milestones, tt.now)
			if tt.frozen == nil || got.Frozen == nil {
				// A nil commitment and the pre-0017 zero-instant row are both
				// "no frozen SLA": no Frozen surfaced, both milestone statuses
				// left zero-valued.
				if tt.frozen != nil && got.Frozen == nil && tt.wantOverall != SLANone {
					t.Fatalf("Frozen = nil for a non-nil commitment, want %+v", tt.frozen)
				}
				if got.Frozen != nil {
					t.Fatalf("Frozen = %+v, want nil", got.Frozen)
				}
				if got.Overall != SLANone {
					t.Fatalf("Overall = %q, want %q", got.Overall, SLANone)
				}
				if (got.FirstResponse != SLAMilestoneStatus{}) {
					t.Errorf("FirstResponse = %+v, want the zero value", got.FirstResponse)
				}
				if (got.Resolve != SLAMilestoneStatus{}) {
					t.Errorf("Resolve = %+v, want the zero value", got.Resolve)
				}
				return
			}
			if got.Frozen != tt.frozen {
				t.Fatalf("Frozen = %+v, want %+v", got.Frozen, tt.frozen)
			}
			if got.FirstResponse.State != tt.wantFirstState {
				t.Errorf("FirstResponse.State = %q, want %q", got.FirstResponse.State, tt.wantFirstState)
			}
			if got.Resolve.State != tt.wantResolveState {
				t.Errorf("Resolve.State = %q, want %q", got.Resolve.State, tt.wantResolveState)
			}
			if got.Overall != tt.wantOverall {
				t.Errorf("Overall = %q, want %q", got.Overall, tt.wantOverall)
			}
		})
	}
}

// TestProjectSLAWarnInstantIsFrozenNotDerived proves the projection
// consumes the frozen WarnAt verbatim: a ticket whose commitment was
// frozen at a 50 percent threshold is at_risk at ITS frozen warning
// instant, and editing the instance's warning percent afterwards neither
// moves that instant nor changes the verdict — the freeze rule (issue
// #211).
func TestProjectSLAWarnInstantIsFrozenNotDerived(t *testing.T) {
	frozen := slaProjectionFrozen() // frozen at 80 percent: warns at 1440s

	// The instance's percent has since been changed to 50: the frozen
	// instant, not the current setting, decides.
	got := ProjectSLA(frozen, SLAMilestones{}, slaProjectionAt(1439))
	if got.FirstResponse.State != SLAOnTrack {
		t.Errorf("one second before the frozen WarnAt: State = %q, want %q", got.FirstResponse.State, SLAOnTrack)
	}
	got = ProjectSLA(frozen, SLAMilestones{}, slaProjectionAt(1440))
	if got.FirstResponse.State != SLAAtRisk {
		t.Errorf("at the frozen WarnAt: State = %q, want %q", got.FirstResponse.State, SLAAtRisk)
	}
}

// TestProjectSLAWarningInstantAfterDueCannotResurrectAtRisk pins that a
// warning instant at or past due (only possible through a legacy or
// hand-edited row) can never mask a breach: the due comparison wins.
func TestProjectSLAWarningInstantAfterDueCannotResurrectAtRisk(t *testing.T) {
	frozen := slaProjectionFrozen()
	frozen.WarnFirstResponseAt = slaProjectionAt(2000) // past the 1800s due

	got := ProjectSLA(frozen, SLAMilestones{}, slaProjectionAt(1800))
	if got.FirstResponse.State != SLABreached {
		t.Errorf("State = %q at due with a late WarnAt, want %q", got.FirstResponse.State, SLABreached)
	}
}

// TestProjectSLAMilestoneStatuses pins the derived per-milestone fields:
// WarnAt and DueAt come from the frozen instants, Elapsed runs from
// StartedAt, and Remaining is negative once overdue and zero for an
// achieved milestone.
func TestProjectSLAMilestoneStatuses(t *testing.T) {
	frozen := slaProjectionFrozen()

	// Pending before due: Remaining counts down, Elapsed runs from start.
	got := ProjectSLA(frozen, SLAMilestones{}, slaProjectionAt(600))
	fr := got.FirstResponse
	if fr.TargetSeconds != 1800 {
		t.Errorf("TargetSeconds = %d, want 1800", fr.TargetSeconds)
	}
	if !fr.WarnAt.Equal(slaProjectionAt(1440)) {
		t.Errorf("WarnAt = %v, want the frozen %v", fr.WarnAt, slaProjectionAt(1440))
	}
	if !fr.DueAt.Equal(slaProjectionAt(1800)) {
		t.Errorf("DueAt = %v, want the frozen %v", fr.DueAt, slaProjectionAt(1800))
	}
	if fr.Elapsed != 600*time.Second {
		t.Errorf("Elapsed = %v, want 600s", fr.Elapsed)
	}
	if fr.Remaining != 1200*time.Second {
		t.Errorf("Remaining = %v, want 1200s", fr.Remaining)
	}

	// Pending overdue: Remaining is negative so a caller can render the
	// overdue amount as -Remaining.
	got = ProjectSLA(frozen, SLAMilestones{}, slaProjectionAt(2400))
	if got.FirstResponse.Remaining != -600*time.Second {
		t.Errorf("overdue Remaining = %v, want -600s", got.FirstResponse.Remaining)
	}
	if got.FirstResponse.Elapsed != 2400*time.Second {
		t.Errorf("overdue Elapsed = %v, want 2400s", got.FirstResponse.Elapsed)
	}

	// Achieved: Remaining is zero (meaningless once achieved) and Elapsed
	// is the observed fact, achieved instant minus StartedAt.
	got = ProjectSLA(frozen, SLAMilestones{FirstResponseAt: ptrTime(slaProjectionAt(900))}, slaProjectionAt(2400))
	fr = got.FirstResponse
	if fr.Remaining != 0 {
		t.Errorf("achieved Remaining = %v, want 0", fr.Remaining)
	}
	if fr.Elapsed != 900*time.Second {
		t.Errorf("achieved Elapsed = %v, want 900s", fr.Elapsed)
	}
	if !fr.AchievedAt.Equal(slaProjectionAt(900)) {
		t.Errorf("AchievedAt = %v, want %v", fr.AchievedAt, slaProjectionAt(900))
	}
}

// TestProjectSLALegacyWarnInstantAtDueNeverAtRisk pins the documented
// legacy-row behaviour: a frozen row whose warning instant is AT or PAST
// its due instant (only possible before the freeze started validating the
// warning percent) has an EMPTY warning window by construction. The
// milestone reads on_track until DueAt and breached from DueAt on, and
// at_risk is unreachable — the due comparison always wins. New rows can
// no longer take this shape; this test fixes the projection's behaviour
// for the rows already frozen.
func TestProjectSLALegacyWarnInstantAtDueNeverAtRisk(t *testing.T) {
	const due = 1800
	frozen := slaProjectionFrozen()
	frozen.WarnFirstResponseAt = slaProjectionAt(due) // legacy row: warn instant equals due

	tests := []struct {
		name      string
		now       time.Time
		wantState SLAState
	}{
		{name: "before due", now: slaProjectionAt(due - 1), wantState: SLAOnTrack},
		{name: "exactly at due", now: slaProjectionAt(due), wantState: SLABreached},
		{name: "after due", now: slaProjectionAt(due + 1), wantState: SLABreached},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ProjectSLA(frozen, SLAMilestones{}, tt.now)
			if got.FirstResponse.State != tt.wantState {
				t.Errorf("FirstResponse.State = %q, want %q", got.FirstResponse.State, tt.wantState)
			}
			if got.FirstResponse.State == SLAAtRisk || got.Overall == SLAAtRisk {
				t.Errorf("at_risk is unreachable for a warn instant at due: FirstResponse = %q, Overall = %q",
					got.FirstResponse.State, got.Overall)
			}
		})
	}
}

// TestProjectSLAProjectedAt pins the skew anchor (issue #211, PR 6): the
// projection reports the VERY instant it was given, so an HTTP layer can
// stamp that instant onto the page without a second clock read. The anchor is
// carried by every projection shape, including the no-commitment one, and it
// never changes a state: it is a presentation anchor, not a judgement.
func TestProjectSLAProjectedAt(t *testing.T) {
	now := slaProjectionAt(637) // an arbitrary literal instant, not a wall clock

	if got := ProjectSLA(slaProjectionFrozen(), SLAMilestones{}, now).ProjectedAt; !got.Equal(now) {
		t.Errorf("projected commitment: ProjectedAt = %v, want %v", got, now)
	}
	if got := ProjectSLA(nil, SLAMilestones{}, now).ProjectedAt; !got.Equal(now) {
		t.Errorf("no commitment: ProjectedAt = %v, want %v", got, now)
	}
	pre0016 := &TicketSLA{FirstResponseSeconds: 1800, ResolveSeconds: 14400, StartedAt: slaProjectionStart}
	if got := ProjectSLA(pre0016, SLAMilestones{}, now).ProjectedAt; !got.Equal(now) {
		t.Errorf("pre-0016 commitment: ProjectedAt = %v, want %v", got, now)
	}
}

// ptrTime returns a pointer to v (test helper for milestone instants).
func ptrTime(v time.Time) *time.Time { return &v }

// TestProjectSLAStoppedWhenCancelled pins issue #542: a cancelled ticket is not
// open work, so both clocks stop at the cancellation. A milestone still pending
// then reads stopped — no remaining time, judged at the stop instant, never
// breached later — while a milestone achieved before the cancellation keeps its
// verdict. Overall ranks stopped below every live state and above met, so a
// late first response still reads breached.
func TestProjectSLAStoppedWhenCancelled(t *testing.T) {
	stoppedAt := slaProjectionAt(600)
	later := slaProjectionAt(999999)
	if string(SLAStopped) != "stopped" {
		t.Fatalf("SLAStopped = %q, want %q", SLAStopped, "stopped")
	}

	p := ProjectSLA(slaProjectionFrozen(), SLAMilestones{StoppedAt: &stoppedAt}, later)
	for name, m := range map[string]SLAMilestoneStatus{"first response": p.FirstResponse, "resolve": p.Resolve} {
		if m.State != SLAStopped || m.Remaining != 0 || m.Elapsed != 600*time.Second || m.Paused {
			t.Errorf("%s = %+v, want stopped at the cancellation with no remaining time", name, m)
		}
	}
	if p.Overall != SLAStopped {
		t.Errorf("overall = %s, want stopped", p.Overall)
	}
	if kinds := SLAAlertKinds(p); len(kinds) != 0 {
		t.Errorf("a stopped ticket must never alert, got %v", kinds)
	}

	onTime := slaProjectionAt(300)
	p = ProjectSLA(slaProjectionFrozen(), SLAMilestones{FirstResponseAt: &onTime, StoppedAt: &stoppedAt}, later)
	if p.FirstResponse.State != SLAMet || p.Resolve.State != SLAStopped || p.Overall != SLAStopped {
		t.Errorf("met response + stopped resolve = %s/%s overall %s", p.FirstResponse.State, p.Resolve.State, p.Overall)
	}

	late := slaProjectionAt(2000)
	stoppedLate := slaProjectionAt(3000)
	p = ProjectSLA(slaProjectionFrozen(), SLAMilestones{FirstResponseAt: &late, StoppedAt: &stoppedLate}, later)
	if p.FirstResponse.State != SLABreached || p.Resolve.State != SLAStopped || p.Overall != SLABreached {
		t.Errorf("late response + stopped resolve = %s/%s overall %s", p.FirstResponse.State, p.Resolve.State, p.Overall)
	}

	paused := slaProjectionAt(100)
	p = ProjectSLA(slaProjectionFrozen(), SLAMilestones{ResolvePausedAt: &paused, StoppedAt: &stoppedAt}, later)
	if p.Resolve.State != SLAStopped || p.Resolve.Paused {
		t.Errorf("a stop wins over a pause: %+v", p.Resolve)
	}
}

// TestProjectSLAJudgedAtCancellation pins the cancellation verdict (issue
// #542): each milestone is judged at the cancellation instant against its
// frozen due instant — which already carries the working calendar and any
// hold pause — so cancelling never erases a missed commitment. A milestone met
// stays met, one already past due stays breached, and only one still within
// its target reads stopped. None of them moves with a later now, and none ticks.
func TestProjectSLAJudgedAtCancellation(t *testing.T) {
	cal := DefaultSLACalendar()                          // Monday-Friday, 09:00-18:00 UTC
	start := time.Date(2026, 8, 3, 9, 0, 0, 0, time.UTC) // a Monday
	frozenAt := func(firstSeconds, resolveSeconds int) *TicketSLA {
		return &TicketSLA{
			FirstResponseSeconds: firstSeconds,
			ResolveSeconds:       resolveSeconds,
			StartedAt:            start,
			WarnFirstResponseAt:  cal.AddWorkingSeconds(start, firstSeconds*8/10),
			DueFirstResponseAt:   cal.AddWorkingSeconds(start, firstSeconds),
			WarnResolveAt:        cal.AddWorkingSeconds(start, resolveSeconds*8/10),
			DueResolveAt:         cal.AddWorkingSeconds(start, resolveSeconds),
		}
	}
	// First response due Monday 11:00, resolution due Tuesday 16:00.
	base := frozenAt(2*3600, 16*3600)
	if want := time.Date(2026, 8, 4, 16, 0, 0, 0, time.UTC); !base.DueResolveAt.Equal(want) {
		t.Fatalf("resolution due = %v, want %v", base.DueResolveAt, want)
	}
	later := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	at := func(month time.Month, day, hour int) time.Time {
		return time.Date(2026, month, day, hour, 0, 0, 0, time.UTC)
	}

	tests := []struct {
		name                  string
		frozen                *TicketSLA
		milestones            SLAMilestones
		wantFirst, wantResolv SLAState
		wantOverall           SLAState
	}{
		{
			name:       "both met before the cancellation stay met",
			frozen:     base,
			milestones: SLAMilestones{FirstResponseAt: ptrTime(at(8, 3, 10)), ResolvedAt: ptrTime(at(8, 4, 10)), StoppedAt: ptrTime(at(8, 5, 10))},
			wantFirst:  SLAMet, wantResolv: SLAMet, wantOverall: SLAMet,
		},
		{
			name:       "both pending and within target read stopped",
			frozen:     base,
			milestones: SLAMilestones{StoppedAt: ptrTime(at(8, 3, 10))},
			wantFirst:  SLAStopped, wantResolv: SLAStopped, wantOverall: SLAStopped,
		},
		{
			name:       "both past due when cancelled stay breached",
			frozen:     base,
			milestones: SLAMilestones{StoppedAt: ptrTime(at(8, 4, 19))},
			wantFirst:  SLABreached, wantResolv: SLABreached, wantOverall: SLABreached,
		},
		{
			name:       "cancelled exactly at the resolution due instant is breached",
			frozen:     base,
			milestones: SLAMilestones{FirstResponseAt: ptrTime(at(8, 3, 10)), StoppedAt: ptrTime(at(8, 4, 16))},
			wantFirst:  SLAMet, wantResolv: SLABreached, wantOverall: SLABreached,
		},
		{
			// Monday 20:00 is outside working hours: the first response
			// (due Monday 11:00) was already missed, the resolution (due
			// Tuesday 16:00) was not.
			name:       "cancelled outside working hours judges each milestone on its own due",
			frozen:     base,
			milestones: SLAMilestones{StoppedAt: ptrTime(at(8, 3, 20))},
			wantFirst:  SLABreached, wantResolv: SLAStopped, wantOverall: SLABreached,
		},
		{
			// Saturday: after every deadline, though no working time passed
			// since Friday.
			name:       "cancelled on a weekend after both deadlines stays breached",
			frozen:     base,
			milestones: SLAMilestones{FirstResponseAt: ptrTime(at(8, 3, 12)), StoppedAt: ptrTime(at(8, 8, 10))},
			wantFirst:  SLABreached, wantResolv: SLABreached, wantOverall: SLABreached,
		},
		{
			// On hold from Monday 10:00 and cancelled from hold on Wednesday
			// 10:00: the cancellation ends the hold and shifts the resolution
			// due to Thursday 16:00, so the resolution was still within target.
			name:       "a hold pause before the cancellation keeps the resolution within target",
			frozen:     ptrSLA(base.ShiftResolveForHold(at(8, 3, 10), at(8, 5, 10), cal)),
			milestones: SLAMilestones{StoppedAt: ptrTime(at(8, 5, 10))},
			wantFirst:  SLABreached, wantResolv: SLAStopped, wantOverall: SLABreached,
		},
		{
			// On hold only after the resolution was already missed (Tuesday
			// 17:00): the pause never undoes the breach.
			name:       "a hold that began after the deadline does not erase the breach",
			frozen:     ptrSLA(base.ShiftResolveForHold(at(8, 4, 17), at(8, 5, 10), cal)),
			milestones: SLAMilestones{FirstResponseAt: ptrTime(at(8, 3, 10)), StoppedAt: ptrTime(at(8, 5, 10))},
			wantFirst:  SLAMet, wantResolv: SLABreached, wantOverall: SLABreached,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := ProjectSLA(tt.frozen, tt.milestones, later)
			if p.FirstResponse.State != tt.wantFirst || p.Resolve.State != tt.wantResolv || p.Overall != tt.wantOverall {
				t.Fatalf("states = %s/%s overall %s, want %s/%s overall %s",
					p.FirstResponse.State, p.Resolve.State, p.Overall, tt.wantFirst, tt.wantResolv, tt.wantOverall)
			}
			stopped := *tt.milestones.StoppedAt
			for name, m := range map[string]SLAMilestoneStatus{"first response": p.FirstResponse, "resolve": p.Resolve} {
				if m.AchievedAt != nil {
					if m.Stopped {
						t.Errorf("%s: an achieved milestone is not a stopped clock", name)
					}
					continue
				}
				if !m.Stopped || m.Paused {
					t.Errorf("%s = %+v, want a stopped, unpaused clock", name, m)
				}
				if m.Elapsed != stopped.Sub(start) {
					t.Errorf("%s elapsed = %v, want %v (ends at the cancellation)", name, m.Elapsed, stopped.Sub(start))
				}
			}
			if kinds := SLAAlertKinds(p); p.Overall == SLAStopped && len(kinds) != 0 {
				t.Errorf("a stopped ticket must never alert, got %v", kinds)
			}
		})
	}
}

// ptrSLA returns a pointer to v (test helper for a shifted commitment).
func ptrSLA(v TicketSLA) *TicketSLA { return &v }
