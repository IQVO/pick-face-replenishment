package replenishment_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/pick-face-replenishment/internal/domain/replenishment"
)

var propAt = time.Date(2026, 10, 17, 9, 30, 0, 0, time.UTC)

func drawName(t *rapid.T, label string) string {
	return rapid.SampledFrom([]string{"", " ", "\t\u00a0", "A", "SKU-1", "WH1-FWD-01", "WH1-RSV-02", "x y"}).Draw(t, label)
}

func drawPlanInput(t *rapid.T) replenishment.PlanInput {
	at := propAt
	if rapid.IntRange(0, 9).Draw(t, "zeroAt") == 0 {
		at = time.Time{}
	}
	return replenishment.PlanInput{
		RequestID: drawName(t, "id"), SiteID: drawName(t, "site"), SKU: drawName(t, "sku"), ForwardBin: drawName(t, "fwd"),
		Quantity:  rapid.Int64Range(-2, 80).Draw(t, "qty"),
		Priority:  rapid.SampledFrom([]replenishment.Priority{replenishment.PriorityNormal, replenishment.PriorityUrgent, "", "HIGH"}).Draw(t, "prio"),
		PolicyMin: rapid.Int64Range(-2, 30).Draw(t, "min"), PolicyMax: rapid.Int64Range(-2, 70).Draw(t, "max"),
		Projected: rapid.Int64Range(-20, 70).Draw(t, "projected"),
		Source: replenishment.Source{
			Bin: drawName(t, "src"), SiteID: drawName(t, "srcSite"), ReserveZone: rapid.Bool().Draw(t, "reserve"),
			Usable: rapid.Int64Range(-5, 120).Draw(t, "usable"),
		},
		At: at,
	}
}

func propBlank(s string) bool { return s == "" || s == " " || s == "\t\u00a0" }

// planAccepted is the independent statement of invariants 2 and 3 (and the identity
// rules) that Plan must enforce.
func planAccepted(in replenishment.PlanInput) bool {
	return planIdentityOK(in) && planSizingOK(in) && planSourceOK(in)
}

func planIdentityOK(in replenishment.PlanInput) bool {
	names := !propBlank(in.RequestID) && !propBlank(in.SiteID) && !propBlank(in.SKU) && !propBlank(in.ForwardBin)
	prio := in.Priority == replenishment.PriorityNormal || in.Priority == replenishment.PriorityUrgent
	return names && prio && !in.At.IsZero()
}

func planSizingOK(in replenishment.PlanInput) bool {
	return in.PolicyMin >= 0 && in.PolicyMin < in.PolicyMax && in.Quantity >= 1 && in.Projected+in.Quantity <= in.PolicyMax
}

func planSourceOK(in replenishment.PlanInput) bool {
	s := in.Source
	return !propBlank(s.Bin) && s.Bin != in.ForwardBin && s.SiteID == in.SiteID && s.ReserveZone && in.Quantity <= s.Usable
}

// TestPlanAcceptsExactlyTheInvariantsProp: Plan succeeds iff every identity rule and
// invariants 2 and 3 hold; a refusal returns no aggregate; a success is Requested at
// version 1 with exactly one ReplenishmentRequested and a snapshot that restores.
func TestPlanAcceptsExactlyTheInvariantsProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		in := drawPlanInput(t)
		if rapid.IntRange(0, 2).Draw(t, "valid") > 0 { // bias toward valid inputs
			in.RequestID, in.SiteID, in.SKU, in.ForwardBin = "repl-1", "WH1", "SKU-1", "WH1-FWD-01"
			in.Source.SiteID, in.Source.Bin, in.Source.ReserveZone = "WH1", "WH1-RSV-02", rapid.Bool().Draw(t, "reserve2")
			in.At, in.Priority = propAt, replenishment.PriorityNormal
			in.PolicyMin = rapid.Int64Range(0, 10).Draw(t, "validMin")
			in.PolicyMax = rapid.Int64Range(11, 70).Draw(t, "validMax")
			// land on both sides of the two numeric boundaries: max and the source's stock
			in.Quantity = in.PolicyMax - in.Projected + rapid.Int64Range(-1, 1).Draw(t, "overMax")
			in.Source.Usable = in.Quantity + rapid.Int64Range(-1, 1).Draw(t, "overUsable")
		}
		r, err := replenishment.Plan(in)
		if want := planAccepted(in); (err == nil) != want {
			t.Fatalf("Plan(%+v): err=%v, want success=%v", in, err, want)
		}
		if err != nil {
			if r != nil {
				t.Fatalf("a refused Plan returned a request")
			}
			return
		}
		if r.State() != replenishment.StateRequested || r.Version() != 1 || r.Quantity() != in.Quantity || r.SourceBin() != in.Source.Bin {
			t.Fatalf("planned request %+v", r.Snapshot())
		}
		if evs := r.DomainEvents(); len(evs) != 1 || evs[0].EventName() != "ReplenishmentRequested" {
			t.Fatalf("events = %v, want exactly one ReplenishmentRequested", evs)
		}
		back, err := replenishment.Restore(r.Snapshot())
		if err != nil || !reflect.DeepEqual(back.Snapshot(), r.Snapshot()) || len(back.DomainEvents()) != 0 {
			t.Fatalf("snapshot did not round trip: %v", err)
		}
	})
}

// requestModel is the oracle for the lifecycle: open until the first accepted
// Complete or Cancel, version +1 per accepted transition, one event per transition.
type requestModel struct {
	r       *replenishment.Request
	state   replenishment.State
	version int64
	moved   int64
	reason  replenishment.CancelReason
	events  int
}

func (m *requestModel) relocation(t *rapid.T) replenishment.Relocation {
	rel := replenishment.Relocation{
		RelocationID: "rel-1", SKU: m.r.SKU(), FromBin: m.r.SourceBin(), ToBin: m.r.ForwardBin(),
		Quantity: rapid.Int64Range(-1, 40).Draw(t, "relQty"), Reason: replenishment.RelocationReason, SourceRef: m.r.ID(),
	}
	switch rapid.IntRange(0, 9).Draw(t, "break") {
	case 0:
		rel.Reason = "PUTAWAY"
	case 1:
		rel.SourceRef = "repl-other"
	case 2:
		rel.SKU = "SKU-other"
	case 3:
		rel.FromBin = "elsewhere"
	case 4:
		rel.ToBin = "elsewhere"
	}
	return rel
}

func relocationMatches(r *replenishment.Request, rel replenishment.Relocation) bool {
	return rel.Reason == replenishment.RelocationReason && rel.SourceRef == r.ID() && rel.SKU == r.SKU() &&
		rel.FromBin == r.SourceBin() && rel.ToBin == r.ForwardBin() && rel.Quantity >= 1
}

func (m *requestModel) complete(t *rapid.T) {
	rel := m.relocation(t)
	at := rapid.SampledFrom([]time.Time{propAt, propAt.Add(time.Hour), {}}).Draw(t, "at")
	err := m.r.Complete(rel, at)
	switch {
	case m.state != replenishment.StateRequested:
		if !errors.Is(err, replenishment.ErrNotOpen) {
			t.Fatalf("Complete on a %s request: err=%v, want ErrNotOpen", m.state, err)
		}
	case at.IsZero():
		if !errors.Is(err, replenishment.ErrNoTimestamp) {
			t.Fatalf("Complete without a timestamp: err=%v", err)
		}
	case !relocationMatches(m.r, rel):
		if err == nil {
			t.Fatalf("Complete accepted a non-matching relocation %+v", rel)
		}
	default:
		if err != nil {
			t.Fatalf("Complete(%+v): %v", rel, err)
		}
		m.state, m.version, m.moved, m.events = replenishment.StateCompleted, m.version+1, rel.Quantity, m.events+1
	}
}

func (m *requestModel) cancel(t *rapid.T) {
	reason := rapid.SampledFrom([]replenishment.CancelReason{
		replenishment.ReasonOperator, replenishment.ReasonAssignmentChanged, replenishment.ReasonPolicyRemoved, "", "BORED",
	}).Draw(t, "reason")
	at := rapid.SampledFrom([]time.Time{propAt, {}}).Draw(t, "at")
	err := m.r.Cancel(reason, at)
	switch {
	case m.state != replenishment.StateRequested:
		if !errors.Is(err, replenishment.ErrNotOpen) {
			t.Fatalf("Cancel on a %s request: err=%v, want ErrNotOpen", m.state, err)
		}
	case !reason.Valid():
		if !errors.Is(err, replenishment.ErrInvalidCancelReason) {
			t.Fatalf("Cancel(%q): err=%v, want ErrInvalidCancelReason", reason, err)
		}
	case at.IsZero():
		if !errors.Is(err, replenishment.ErrNoTimestamp) {
			t.Fatalf("Cancel without a timestamp: err=%v", err)
		}
	default:
		if err != nil {
			t.Fatalf("Cancel(%q): %v", reason, err)
		}
		m.state, m.version, m.reason, m.events = replenishment.StateCancelled, m.version+1, reason, m.events+1
	}
}

// check holds after every step: state, version, moved quantity, reason and event count
// match the model, a Completed/Cancelled request never changes again, and the snapshot
// restores to an identical request.
func (m *requestModel) check(t *rapid.T) {
	s := m.r.Snapshot()
	if s.State != m.state || s.Version != m.version || s.MovedQuantity != m.moved || s.CancelReason != m.reason || len(m.r.DomainEvents()) != m.events {
		t.Fatalf("snapshot %+v (events %d) does not match model %+v", s, len(m.r.DomainEvents()), m)
	}
	if (s.State == replenishment.StateCompleted) != (s.MovedQuantity >= 1) || (s.State == replenishment.StateCompleted) != !s.CompletedAt.IsZero() {
		t.Fatalf("completion stamps inconsistent: %+v", s)
	}
	back, err := replenishment.Restore(s)
	if err != nil || !reflect.DeepEqual(back.Snapshot(), s) {
		t.Fatalf("Restore(%+v) = %v", s, err)
	}
}

// TestRequestLifecycleModelProp: random Complete / Cancel attempts, with matching and
// mismatching relocations, bad reasons and zero times, keep a request equal to its
// model: final states are final, a refused call changes nothing, one event per transition.
func TestRequestLifecycleModelProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		r, err := replenishment.Plan(replenishment.PlanInput{
			RequestID: "repl-1", SiteID: "WH1", SKU: "SKU-1", ForwardBin: "WH1-FWD-01", Quantity: 24,
			Priority: replenishment.PriorityNormal, PolicyMin: 10, PolicyMax: 60, Projected: 5,
			Source: replenishment.Source{Bin: "WH1-RSV-02", SiteID: "WH1", ReserveZone: true, Usable: 100}, At: propAt,
		})
		if err != nil {
			t.Fatalf("Plan: %v", err)
		}
		m := &requestModel{r: r, state: replenishment.StateRequested, version: 1, events: 1}
		t.Repeat(map[string]func(*rapid.T){"complete": m.complete, "cancel": m.cancel, "": m.check})
	})
}

// drawSnapshot starts from a consistent snapshot of a random state and, half the time,
// corrupts one random field, so both the accepting and the refusing paths are reached.
func drawSnapshot(t *rapid.T) replenishment.Snapshot {
	s := replenishment.Snapshot{
		ID: "repl-1", SiteID: "WH1", SKU: "SKU-1", ForwardBin: "WH1-FWD-01", SourceBin: "WH1-RSV-02",
		Quantity: 24, Priority: replenishment.PriorityNormal, State: replenishment.StateRequested,
		PolicyMin: 10, PolicyMax: 60, RequestedAt: propAt, Version: 1,
	}
	switch rapid.IntRange(0, 2).Draw(t, "state") {
	case 1:
		s.State, s.MovedQuantity, s.CompletedAt, s.Version = replenishment.StateCompleted, 20, propAt, 2
	case 2:
		s.State, s.CancelReason, s.CancelledAt, s.Version = replenishment.StateCancelled, replenishment.ReasonOperator, propAt, 2
	}
	if rapid.Bool().Draw(t, "corrupt") {
		corruptSnapshot(t, &s)
	}
	return s
}

func corruptSnapshot(t *rapid.T, s *replenishment.Snapshot) {
	switch rapid.IntRange(0, 13).Draw(t, "field") {
	case 0:
		s.ID = drawName(t, "id")
	case 1:
		s.SiteID = drawName(t, "site")
	case 2:
		s.SKU = drawName(t, "sku")
	case 3:
		s.ForwardBin = drawName(t, "fwd")
	case 4:
		s.SourceBin = rapid.SampledFrom([]string{"", " ", s.ForwardBin}).Draw(t, "src")
	case 5:
		s.Quantity = rapid.Int64Range(-1, 2).Draw(t, "qty")
	case 6:
		s.MovedQuantity = rapid.Int64Range(-1, 2).Draw(t, "moved")
	case 7:
		s.Priority = rapid.SampledFrom([]replenishment.Priority{"", "HIGH"}).Draw(t, "prio")
	case 8:
		s.State = rapid.SampledFrom([]replenishment.State{"", "Lost"}).Draw(t, "state")
	case 9:
		s.PolicyMin, s.PolicyMax = rapid.Int64Range(-1, 70).Draw(t, "min"), rapid.Int64Range(-1, 70).Draw(t, "max")
	case 10:
		s.RequestedAt, s.CompletedAt, s.CancelledAt = time.Time{}, propAt, propAt
	case 11:
		s.CancelReason = rapid.SampledFrom([]replenishment.CancelReason{"", replenishment.ReasonPolicyRemoved, "BORED"}).Draw(t, "reason")
	case 12:
		s.Version = rapid.Int64Range(0, 3).Draw(t, "version")
	default:
		s.CompletedAt, s.CancelledAt = propAt, propAt
	}
}

// TestRestoreNeverBuildsAnInconsistentRequestProp: any snapshot Restore accepts is
// self-consistent (it snapshots back to itself) and satisfies the persisted invariants
// of its state; a refused snapshot returns no request.
func TestRestoreNeverBuildsAnInconsistentRequestProp(t *testing.T) {
	accepted := 0
	rapid.Check(t, func(t *rapid.T) {
		s := drawSnapshot(t)
		r, err := replenishment.Restore(s)
		if err != nil {
			if r != nil {
				t.Fatalf("refused snapshot returned a request")
			}
			return
		}
		accepted++
		if got := r.Snapshot(); !reflect.DeepEqual(got, s) {
			t.Fatalf("snapshot %+v restored to %+v", s, got)
		}
		if consistent(s) != nil {
			t.Fatalf("Restore accepted an inconsistent snapshot %+v: %v", s, consistent(s))
		}
	})
	if accepted == 0 {
		t.Fatal("no generated snapshot was accepted: the generator no longer reaches the accepting path")
	}
}

// consistent restates the persisted invariants independently of Restore.
func consistent(s replenishment.Snapshot) error {
	bad := errors.New("inconsistent")
	if propBlank(s.ID) || propBlank(s.SiteID) || propBlank(s.SKU) || propBlank(s.ForwardBin) || propBlank(s.SourceBin) || s.SourceBin == s.ForwardBin {
		return bad
	}
	if s.Quantity < 1 || s.PolicyMin < 0 || s.PolicyMin >= s.PolicyMax || s.Version < 1 || s.RequestedAt.IsZero() ||
		(s.Priority != replenishment.PriorityNormal && s.Priority != replenishment.PriorityUrgent) {
		return bad
	}
	if !stateStampsOK(s) {
		return bad
	}
	return nil
}

func stateStampsOK(s replenishment.Snapshot) bool {
	switch s.State {
	case replenishment.StateRequested:
		return s.CompletedAt.IsZero() && s.CancelledAt.IsZero() && s.MovedQuantity == 0 && s.CancelReason == ""
	case replenishment.StateCompleted:
		return !s.CompletedAt.IsZero() && s.CancelledAt.IsZero() && s.MovedQuantity >= 1 && s.CancelReason == ""
	case replenishment.StateCancelled:
		return s.CancelReason.Valid() && !s.CancelledAt.IsZero() && s.CompletedAt.IsZero() && s.MovedQuantity == 0
	}
	return false
}
