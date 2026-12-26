package replenishment_test

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/pick-face-replenishment/internal/domain/replenishment"
)

// The model-based test of the Request aggregate (fleet standard section 2). The model is a
// plain record per request: the input that was accepted, the state, the version, the moved
// quantity, the cancel reason, the stamps and the list of events it must have raised. It
// never reads a value back from the aggregate to predict the next one: every expected
// event and snapshot is built from the model's own fields.

// planFaults are the single rule a generated PlanInput breaks (or "" for none), each with
// the error the documented rule order returns.
var planFaults = []struct {
	name string
	want error
}{
	{"blankID", replenishment.ErrBlankRequestID},
	{"blankSite", replenishment.ErrBlankSite},
	{"blankSKU", replenishment.ErrBlankSKU},
	{"blankForward", replenishment.ErrBlankForwardBin},
	{"badPriority", replenishment.ErrInvalidPriority},
	{"zeroAt", replenishment.ErrNoTimestamp},
	{"minNegative", replenishment.ErrInvalidPolicyBounds},
	{"minNotBelowMax", replenishment.ErrInvalidPolicyBounds},
	{"quantityBelowOne", replenishment.ErrQuantityBelowOne},
	{"overMax", replenishment.ErrExceedsMax},
	{"blankSource", replenishment.ErrBlankSourceBin},
	{"sourceIsForward", replenishment.ErrSourceIsForwardBin},
	{"sourceOtherSite", replenishment.ErrSourceOtherSite},
	{"sourceNotReserve", replenishment.ErrSourceNotReserve},
	{"overUsable", replenishment.ErrExceedsSourceStock},
}

// relocationFaults are the single rule a generated Relocation breaks.
var relocationFaults = []struct {
	name string
	want error
}{
	{"reason", replenishment.ErrReasonMismatch},
	{"sourceRef", replenishment.ErrSourceRefMismatch},
	{"sku", replenishment.ErrSKUMismatch},
	{"fromBin", replenishment.ErrFromBinMismatch},
	{"toBin", replenishment.ErrToBinMismatch},
	{"quantity", replenishment.ErrQuantityBelowOne},
}

type requestRecord struct {
	in          replenishment.PlanInput
	state       replenishment.State
	version     int64
	moved       int64
	reason      replenishment.CancelReason
	completedAt time.Time
	cancelledAt time.Time
	events      []replenishment.Event
}

type requestHarness struct {
	cov    *modelCoverage
	reqs   []*replenishment.Request
	models []*requestRecord
	seq    int
	clock  time.Time
}

var modelZone = time.FixedZone("BRT", -3*60*60)

// now advances the harness clock and returns it, in UTC or in a -03:00 zone, so every
// stamp the aggregate stores must be the UTC form of the instant it was given.
func (h *requestHarness) now(t *rapid.T) time.Time {
	h.clock = h.clock.Add(time.Duration(rapid.IntRange(1, 90).Draw(t, "minutes")) * time.Minute)
	if rapid.Bool().Draw(t, "zoned") {
		return h.clock.In(modelZone)
	}
	return h.clock
}

// validPlan draws a PlanInput that satisfies every rule, with the quantity on both numeric
// boundaries (1 and exactly max - projected) and the source stock at or just above it.
func (h *requestHarness) validPlan(t *rapid.T) replenishment.PlanInput {
	h.seq++
	lo := rapid.Int64Range(0, 10).Draw(t, "min")
	hi := lo + rapid.Int64Range(1, 50).Draw(t, "span")
	projected := rapid.Int64Range(-5, hi-1).Draw(t, "projected")
	room := hi - projected
	qty := rapid.SampledFrom([]int64{1, room, rapid.Int64Range(1, room).Draw(t, "qtyAny")}).Draw(t, "qty")
	return replenishment.PlanInput{
		RequestID: fmt.Sprintf("repl-%d", h.seq), SiteID: "WH1",
		SKU:        rapid.SampledFrom([]string{"SKU-1", "SKU-2"}).Draw(t, "sku"),
		ForwardBin: rapid.SampledFrom([]string{"WH1-FWD-01", "WH1-FWD-02"}).Draw(t, "fwd"),
		Quantity:   qty,
		Priority:   rapid.SampledFrom([]replenishment.Priority{replenishment.PriorityNormal, replenishment.PriorityUrgent}).Draw(t, "prio"),
		PolicyMin:  lo, PolicyMax: hi, Projected: projected,
		Source: replenishment.Source{
			Bin: rapid.SampledFrom([]string{"WH1-RSV-01", "WH1-RSV-02"}).Draw(t, "src"), SiteID: "WH1",
			ReserveZone: true, Usable: qty + rapid.Int64Range(0, 2).Draw(t, "spare"),
		},
		At: h.now(t),
	}
}

// breakPlan makes in break exactly the named rule.
func breakPlan(t *rapid.T, in *replenishment.PlanInput, fault string) {
	blank := rapid.SampledFrom([]string{"", " ", "\t\u00a0"}).Draw(t, "blank")
	switch fault {
	case "blankID":
		in.RequestID = blank
	case "blankSite":
		in.SiteID, in.Source.SiteID = blank, blank
	case "blankSKU":
		in.SKU = blank
	case "blankForward":
		in.ForwardBin = blank
	case "badPriority":
		in.Priority = rapid.SampledFrom([]replenishment.Priority{"", "HIGH", "normal"}).Draw(t, "badPrio")
	case "zeroAt":
		in.At = time.Time{}
	default:
		breakPlanSizing(t, in, fault, blank)
	}
}

func breakPlanSizing(t *rapid.T, in *replenishment.PlanInput, fault, blank string) {
	switch fault {
	case "minNegative":
		in.PolicyMin = -1
	case "minNotBelowMax":
		in.PolicyMax = in.PolicyMin - rapid.Int64Range(0, 1).Draw(t, "under")
	case "quantityBelowOne":
		in.Quantity = rapid.Int64Range(-1, 0).Draw(t, "qtyLow")
	case "overMax":
		in.Quantity = in.PolicyMax - in.Projected + 1
		in.Source.Usable = in.Quantity
	case "blankSource":
		in.Source.Bin = blank
	case "sourceIsForward":
		in.Source.Bin = in.ForwardBin
	case "sourceOtherSite":
		in.Source.SiteID = "WH2"
	case "sourceNotReserve":
		in.Source.ReserveZone = false
	case "overUsable":
		in.Source.Usable = in.Quantity - 1
	}
}

func (h *requestHarness) plan(t *rapid.T) {
	in := h.validPlan(t)
	fault := ""
	var want error
	if rapid.Bool().Draw(t, "faulty") {
		f := planFaults[rapid.IntRange(0, len(planFaults)-1).Draw(t, "planFault")]
		fault, want = f.name, f.want
		breakPlan(t, &in, fault)
	}
	r, err := replenishment.Plan(in)
	if want != nil {
		if !errors.Is(err, want) || r != nil {
			t.Fatalf("Plan breaking %s: (%v, %v), want (nil, %v)", fault, r, err, want)
		}
		h.cov.ran("err:plan:" + fault)
		return
	}
	if err != nil {
		t.Fatalf("Plan(%+v): %v", in, err)
	}
	h.cov.ran("ok:plan")
	m := &requestRecord{in: in, state: replenishment.StateRequested, version: 1}
	m.events = []replenishment.Event{replenishment.ReplenishmentRequested{
		Header: replenishment.Header{Request: in.RequestID, Site: in.SiteID, Version: 1, At: in.At.UTC()},
		SKU:    in.SKU, ForwardBin: in.ForwardBin, SourceBin: in.Source.Bin, Quantity: in.Quantity,
		Priority: in.Priority, PolicyMin: in.PolicyMin, PolicyMax: in.PolicyMax,
	}}
	h.reqs, h.models = append(h.reqs, r), append(h.models, m)
}

func (h *requestHarness) pick(t *rapid.T) (*replenishment.Request, *requestRecord) {
	i := rapid.IntRange(0, len(h.reqs)-1).Draw(t, "request")
	return h.reqs[i], h.models[i]
}

// relocation is the matching relocation of m with, half the time, exactly one rule broken.
func (h *requestHarness) relocation(t *rapid.T, m *requestRecord) (replenishment.Relocation, string, error) {
	in := m.in
	rel := replenishment.Relocation{
		RelocationID: "rel-1", SKU: in.SKU, FromBin: in.Source.Bin, ToBin: in.ForwardBin,
		Quantity: rapid.SampledFrom([]int64{1, in.Quantity, rapid.Int64Range(1, in.Quantity+5).Draw(t, "relAny")}).Draw(t, "relQty"),
		Reason:   replenishment.RelocationReason, SourceRef: in.RequestID,
	}
	if !rapid.Bool().Draw(t, "relFaulty") {
		return rel, "", nil
	}
	f := relocationFaults[rapid.IntRange(0, len(relocationFaults)-1).Draw(t, "relFault")]
	switch f.name {
	case "reason":
		rel.Reason = rapid.SampledFrom([]string{"PUTAWAY", "", "replenishment"}).Draw(t, "relReason")
	case "sourceRef":
		rel.SourceRef = in.RequestID + "x"
	case "sku":
		rel.SKU = in.SKU + "-other"
	case "fromBin":
		rel.FromBin = in.ForwardBin
	case "toBin":
		rel.ToBin = in.Source.Bin
	case "quantity":
		rel.Quantity = rapid.Int64Range(-1, 0).Draw(t, "relLow")
	}
	return rel, f.name, f.want
}

func (h *requestHarness) complete(t *rapid.T) {
	r, m := h.pick(t)
	rel, fault, want := h.relocation(t, m)
	at := h.now(t)
	if rapid.IntRange(0, 7).Draw(t, "zeroCompleteAt") == 0 {
		at = time.Time{}
	}
	label := "err:complete:" + fault
	switch {
	case m.state != replenishment.StateRequested:
		want, label = replenishment.ErrNotOpen, "err:complete:notOpen"
	case at.IsZero():
		want, label = replenishment.ErrNoTimestamp, "err:complete:noTime"
	}
	err := r.Complete(rel, at)
	if want != nil {
		h.refused(t, "Complete", err, want, label)
		return
	}
	if err != nil {
		t.Fatalf("Complete(%+v): %v", rel, err)
	}
	h.cov.ran("ok:complete")
	m.state, m.version, m.moved, m.completedAt = replenishment.StateCompleted, m.version+1, rel.Quantity, at.UTC()
	m.events = append(m.events, replenishment.ReplenishmentCompleted{
		Header: replenishment.Header{Request: m.in.RequestID, Site: m.in.SiteID, Version: m.version, At: at.UTC()},
		SKU:    m.in.SKU, ForwardBin: m.in.ForwardBin, SourceBin: m.in.Source.Bin, Quantity: rel.Quantity,
	})
}

func (h *requestHarness) raisePriority(t *rapid.T) {
	r, m := h.pick(t)
	at := h.now(t)
	if rapid.IntRange(0, 7).Draw(t, "zeroRaiseAt") == 0 {
		at = time.Time{}
	}
	var want error
	label := ""
	switch {
	case m.state != replenishment.StateRequested:
		want, label = replenishment.ErrNotOpen, "err:raise:notOpen"
	case m.in.Priority == replenishment.PriorityUrgent:
		want, label = replenishment.ErrAlreadyUrgent, "err:raise:urgent"
	case at.IsZero():
		want, label = replenishment.ErrNoTimestamp, "err:raise:noTime"
	}
	err := r.RaisePriority(at)
	if want != nil {
		h.refused(t, "RaisePriority", err, want, label)
		return
	}
	if err != nil {
		t.Fatalf("RaisePriority: %v", err)
	}
	h.cov.ran("ok:raise")
	m.in.Priority, m.version = replenishment.PriorityUrgent, m.version+1
	m.events = append(m.events, replenishment.ReplenishmentPriorityRaised{
		Header: replenishment.Header{Request: m.in.RequestID, Site: m.in.SiteID, Version: m.version, At: at.UTC()},
		SKU:    m.in.SKU, Priority: replenishment.PriorityUrgent,
	})
}

func (h *requestHarness) cancel(t *rapid.T) {
	r, m := h.pick(t)
	reason := rapid.SampledFrom([]replenishment.CancelReason{
		replenishment.ReasonOperator, replenishment.ReasonAssignmentChanged, replenishment.ReasonPolicyRemoved,
		replenishment.ReasonOperator, "", "BORED",
	}).Draw(t, "reason")
	at := h.now(t)
	if rapid.IntRange(0, 7).Draw(t, "zeroCancelAt") == 0 {
		at = time.Time{}
	}
	var want error
	label := ""
	switch {
	case m.state != replenishment.StateRequested:
		want, label = replenishment.ErrNotOpen, "err:cancel:notOpen"
	case reason != replenishment.ReasonOperator && reason != replenishment.ReasonAssignmentChanged && reason != replenishment.ReasonPolicyRemoved:
		want, label = replenishment.ErrInvalidCancelReason, "err:cancel:reason"
	case at.IsZero():
		want, label = replenishment.ErrNoTimestamp, "err:cancel:noTime"
	}
	err := r.Cancel(reason, at)
	if want != nil {
		h.refused(t, "Cancel", err, want, label)
		return
	}
	if err != nil {
		t.Fatalf("Cancel(%q): %v", reason, err)
	}
	h.cov.ran("ok:cancel")
	m.state, m.version, m.reason, m.cancelledAt = replenishment.StateCancelled, m.version+1, reason, at.UTC()
	m.events = append(m.events, replenishment.ReplenishmentCancelled{
		Header: replenishment.Header{Request: m.in.RequestID, Site: m.in.SiteID, Version: m.version, At: at.UTC()},
		SKU:    m.in.SKU, Reason: reason,
	})
}

// refused asserts the documented error; that nothing changed is the next invariant check
// (the model was not touched, so any change to the request shows up there).
func (h *requestHarness) refused(t *rapid.T, what string, err, want error, label string) {
	if !errors.Is(err, want) {
		t.Fatalf("%s: err = %v, want %v", what, err, want)
	}
	h.cov.ran(label)
}

// expected is the snapshot the model predicts, built from the model's own fields.
func (m *requestRecord) expected() replenishment.Snapshot {
	in := m.in
	return replenishment.Snapshot{
		ID: in.RequestID, SiteID: in.SiteID, SKU: in.SKU, ForwardBin: in.ForwardBin, SourceBin: in.Source.Bin,
		Quantity: in.Quantity, MovedQuantity: m.moved, Priority: in.Priority, State: m.state,
		PolicyMin: in.PolicyMin, PolicyMax: in.PolicyMax, RequestedAt: in.At.UTC(),
		CompletedAt: m.completedAt, CancelledAt: m.cancelledAt, CancelReason: m.reason, Version: m.version,
	}
}

func viewOf(r *replenishment.Request) replenishment.Snapshot {
	s := r.Snapshot()
	s.ID, s.SiteID, s.SKU, s.ForwardBin, s.SourceBin = r.ID(), r.SiteID(), r.SKU(), r.ForwardBin(), r.SourceBin()
	s.Quantity, s.MovedQuantity, s.Priority, s.State, s.Version = r.Quantity(), r.MovedQuantity(), r.Priority(), r.State(), r.Version()
	return s
}

// check is the invariant: every request equals its model (getters and snapshot), has
// raised exactly the model's events, and survives Restore(Snapshot) unchanged with no
// pending events.
func (h *requestHarness) check(t *rapid.T) {
	for i, r := range h.reqs {
		m := h.models[i]
		want := m.expected()
		if got := r.Snapshot(); !reflect.DeepEqual(got, want) {
			t.Fatalf("snapshot\n got %+v\nwant %+v", got, want)
		}
		if got := viewOf(r); !reflect.DeepEqual(got, want) {
			t.Fatalf("getters\n got %+v\nwant %+v", got, want)
		}
		if got := r.DomainEvents(); !reflect.DeepEqual(got, m.events) {
			t.Fatalf("events of %s\n got %+v\nwant %+v", m.in.RequestID, got, m.events)
		}
		back, err := replenishment.Restore(r.Snapshot())
		if err != nil {
			t.Fatalf("Restore refused a state the commands reached: %+v: %v", want, err)
		}
		if !reflect.DeepEqual(viewOf(back), want) || len(back.DomainEvents()) != 0 {
			t.Fatalf("Restore(Snapshot) = %+v (events %d), want %+v and none", viewOf(back), len(back.DomainEvents()), want)
		}
		h.cov.reached(string(m.state))
	}
}

func runRequestModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		h := &requestHarness{cov: cov, clock: propAt}
		for len(h.reqs) == 0 {
			h.plan(t)
		}
		t.Repeat(cov.wrap(map[string]func(*rapid.T){
			"plan": h.plan, "complete": h.complete, "cancel": h.cancel, "raisePriority": h.raisePriority, "": h.check,
		}))
	})
}

// TestRequestModelProp: any sequence of Plan / Complete / Cancel over several requests,
// with exactly-one-rule-broken inputs, mismatching relocations, invalid reasons, zero and
// zoned times, keeps every request equal to the model: each refusal is the documented
// error and changes nothing, Completed and Cancelled are final, the version grows by one
// per transition, each transition raises exactly the predicted event, and every reached
// state restores.
func TestRequestModelProp(t *testing.T) { runRequestModel(t, nil) }

// TestRequestModelPropCoverage: at the default 100 checks, the generator runs every
// command, accepts each at least once, hits every refusal and reaches every state.
func TestRequestModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runRequestModel(t, cov)
	also := []string{"ok:plan", "ok:complete", "ok:cancel", "err:complete:notOpen", "err:complete:noTime",
		"err:cancel:notOpen", "err:cancel:reason", "err:cancel:noTime",
		"ok:raise", "err:raise:notOpen", "err:raise:urgent", "err:raise:noTime"}
	for _, f := range planFaults {
		also = append(also, "err:plan:"+f.name)
	}
	for _, f := range relocationFaults {
		also = append(also, "err:complete:"+f.name)
	}
	cov.require(t, also, []string{string(replenishment.StateRequested), string(replenishment.StateCompleted), string(replenishment.StateCancelled)})
}
