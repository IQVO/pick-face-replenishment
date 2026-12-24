package usecases_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/pick-face-replenishment/internal/application/repository"
	"github.com/claudioed/pick-face-replenishment/internal/application/usecases"
	"github.com/claudioed/pick-face-replenishment/internal/domain/policy"
	"github.com/claudioed/pick-face-replenishment/internal/domain/replenishment"
)

// The application-layer model test (fleet standard section 2.8): random sequences of the
// service's commands and consumed facts (declare / remove a policy, raise a request by
// hand, cancel it, a StockRelocated that completes it, BinStockLevelChanged on the pick
// face or the reserve, a site sweep), each sometimes illegal, run against the real use
// cases and adapters (service_model_rig_test.go). After every step the model predicts the
// error or outcome, the stored requests and policies, and EXACTLY the CloudEvents rows the
// step wrote (type, subject, topic, count, key data). A redelivered CloudEvents id is a
// Duplicate that writes nothing; a refused command writes nothing.
//
// Idempotency-Key replay is enforced by the REST adapter, not by a use case: its model test
// is internal/adapters/inbound/http/idempotency_model_prop_test.go.

type svcDelivery struct {
	id    string
	reloc *usecases.RelocationChange
	level *usecases.BinLevelChange
}

type svcHarness struct {
	cov     *modelCoverage
	rig     *svcRig
	faces   map[string]*svcFaceModel
	reqs    map[string]*svcRequestModel
	ids     []string
	claimed map[string]bool
	last    *svcDelivery
	evN     int
}

func newSvcHarness(t *rapid.T, cov *modelCoverage) *svcHarness {
	rig, err := newSvcRig(time.Date(2026, 10, 17, 9, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("rig: %v", err)
	}
	h := &svcHarness{cov: cov, rig: rig, faces: map[string]*svcFaceModel{}, reqs: map[string]*svcRequestModel{}, claimed: map[string]bool{}}
	for _, sku := range []string{"SKU-1", "SKU-2"} {
		f := &svcFaceModel{
			onHand: rapid.Int64Range(0, 30).Draw(t, "onHand0"), version: 1,
			rsvOnHand: rapid.SampledFrom([]int64{0, rapid.Int64Range(1, 12).Draw(t, "rsvLow0"), rapid.Int64Range(1, 150).Draw(t, "rsvAny0")}).Draw(t, "rsvOnHand0"), rsvVersion: 1,
		}
		_, e1 := rig.read.ApplyBinLevel(bg, repository.BinLevel{SiteCode: svcSite, Bin: svcBins[sku], SKU: sku, OnHand: f.onHand, Version: 1})
		_, e2 := rig.read.ApplyBinLevel(bg, repository.BinLevel{SiteCode: svcSite, Bin: svcReserve, SKU: sku, OnHand: f.rsvOnHand, Version: 1})
		if e1 != nil || e2 != nil {
			t.Fatalf("seed levels: %v %v", e1, e2)
		}
		h.faces[sku] = f
	}
	return h
}

func (h *svcHarness) tick(t *rapid.T) {
	h.rig.clock.now = h.rig.clock.now.Add(time.Duration(rapid.IntRange(1, 30).Draw(t, "minutes")) * time.Minute)
}

// outcome asserts err is want (nil: no error), records the label and checks the rows.
func (h *svcHarness) outcome(t *rapid.T, label string, err, want error, msgs []wantMsg) {
	if want == nil && err != nil {
		t.Fatalf("%s: unexpected error %v", label, err)
	}
	if want != nil && !errors.Is(err, want) {
		t.Fatalf("%s: err = %v, want %v", label, err, want)
	}
	if e := h.rig.newMessages(msgs); e != nil {
		t.Fatalf("%s: %v", label, e)
	}
	h.cov.ran(label)
}

// register records a request the service just raised: its id must be fresh (ids are
// minted before validation, so they are not a counter the model can predict).
func (h *svcHarness) register(t *rapid.T, id, sku string, f *svcFaceModel, qty int64, prio replenishment.Priority) []wantMsg {
	if _, seen := h.reqs[id]; seen || id == "" {
		t.Fatalf("raised request id %q is not fresh", id)
	}
	h.reqs[id] = &svcRequestModel{sku: sku, bin: svcBins[sku], qty: qty, prio: prio, min: f.policy.min, max: f.policy.max,
		state: replenishment.StateRequested, version: 1}
	h.ids = append(h.ids, id)
	f.open = id
	return requestMsgs("ReplenishmentRequested", id, map[string]any{"quantity": float64(qty), "priority": string(prio)})
}

func (h *svcHarness) closeRequest(id string, state replenishment.State, reason replenishment.CancelReason, moved int64) {
	r := h.reqs[id]
	r.state, r.reason, r.moved, r.version = state, reason, moved, r.version+1
	h.faces[r.sku].open = ""
}

func drawFaceSKU(t *rapid.T) string {
	return rapid.SampledFrom([]string{"SKU-1", "SKU-2"}).Draw(t, "sku")
}

// ---- declare / remove ----

func drawDeclaration(t *rapid.T) (lo, hi, mult int64, why string, want error) {
	lo = rapid.Int64Range(0, 20).Draw(t, "min")
	hi = lo + rapid.Int64Range(1, 60).Draw(t, "span")
	mult = rapid.SampledFrom([]int64{0, 1, 1, rapid.Int64Range(2, 6).Draw(t, "multAny")}).Draw(t, "mult")
	switch rapid.IntRange(0, 7).Draw(t, "declFault") {
	case 0:
		lo, want, why = -1, policy.ErrInvalidBounds, "bounds"
	case 1:
		hi, want, why = lo, policy.ErrInvalidBounds, "bounds"
	case 2:
		mult, want, why = -1, policy.ErrInvalidMultiple, "multiple"
	}
	return lo, hi, mult, why, want
}

func (h *svcHarness) declare(t *rapid.T) {
	h.tick(t)
	sku := drawFaceSKU(t)
	f := h.faces[sku]
	lo, hi, mult, why, invalid := drawDeclaration(t)
	var ifMatch *int64
	cur := int64(0)
	if f.policy != nil {
		cur = f.policy.version
	}
	if k := rapid.IntRange(0, 3).Draw(t, "ifMatch"); k > 0 {
		v := cur + int64(k-1)%2 // k=1,3: current version; k=2: one past it
		ifMatch = &v
	}
	label, want := predictDeclare(f, ifMatch, invalid, why)
	rec, err := h.rig.declare.Handle(bg, usecases.DeclarePolicyInput{SiteID: svcSite, SKU: sku, MinQty: lo, MaxQty: hi, Multiple: mult, IfMatch: ifMatch})
	if want != nil {
		h.outcome(t, label, err, want, nil)
		return
	}
	if mult == 0 {
		mult = 1
	}
	f.policy = &svcPolicyModel{min: lo, max: hi, mult: mult, version: cur + 1}
	if !f.policy.matches(rec.Policy, sku) {
		t.Fatalf("declared %+v, model %+v", rec.Policy, f.policy)
	}
	h.outcome(t, label, err, nil, policyMsg(sku, cur+1))
}

func predictDeclare(f *svcFaceModel, ifMatch *int64, invalid error, why string) (string, error) {
	switch {
	case ifMatch == nil && invalid != nil:
		return "err:declare:" + why, invalid
	case ifMatch == nil && f.policy != nil:
		return "err:declare:exists", repository.ErrPolicyAlreadyExists
	case ifMatch == nil:
		return "ok:declare", nil
	case f.policy == nil || *ifMatch != f.policy.version:
		return "err:declare:conflict", repository.ErrConcurrentModification
	case invalid != nil:
		return "err:declare:" + why, invalid
	}
	return "ok:redeclare", nil
}

func (h *svcHarness) remove(t *rapid.T) {
	h.tick(t)
	sku := drawFaceSKU(t)
	f := h.faces[sku]
	ifMatch := int64(1)
	if f.policy != nil {
		ifMatch = f.policy.version + rapid.SampledFrom([]int64{0, 0, 1}).Draw(t, "removeOff")
	}
	n, err := h.rig.remove.Handle(bg, svcSite, sku, ifMatch)
	switch {
	case f.policy == nil:
		h.outcome(t, "err:remove:notFound", err, repository.ErrPolicyNotFound, nil)
		return
	case ifMatch != f.policy.version:
		h.outcome(t, "err:remove:conflict", err, repository.ErrConcurrentModification, nil)
		return
	}
	var msgs []wantMsg
	label, wantN := "ok:remove", 0
	if open := f.open; open != "" {
		h.closeRequest(open, replenishment.StateCancelled, replenishment.ReasonPolicyRemoved, 0)
		msgs = requestMsgs("ReplenishmentCancelled", open, map[string]any{"reason": "POLICY_REMOVED"})
		label, wantN = "ok:remove:cancelling", 1
	}
	f.policy = nil
	if n != wantN {
		t.Fatalf("RemovePolicy cancelled %d, want %d", n, wantN)
	}
	h.outcome(t, label, err, nil, msgs)
}

// ---- raise / cancel ----

func (h *svcHarness) raise(t *rapid.T) {
	sku := rapid.SampledFrom([]string{"SKU-1", "SKU-2", "SKU-1", "SKU-2", "SKU-3"}).Draw(t, "raiseSKU")
	h.raiseOn(t, sku, rapid.Bool().Draw(t, "explicit"))
}

// raiseReady is the operator raising for a face that can take a request (a policy and
// nothing open), when there is one, typing a quantity two times in three: the sizing and
// explicit-quantity rules sit behind three other refusals, so uniform draws reach them
// too rarely at 100 checks.
func (h *svcHarness) raiseReady(t *rapid.T) {
	var ready []string
	for _, sku := range []string{"SKU-1", "SKU-2"} {
		if f := h.faces[sku]; f.policy != nil && f.open == "" {
			ready = append(ready, sku)
		}
	}
	if len(ready) == 0 {
		ready = []string{drawFaceSKU(t)}
	}
	h.raiseOn(t, rapid.SampledFrom(ready).Draw(t, "readySKU"), rapid.IntRange(0, 2).Draw(t, "readyExplicit") > 0)
}

func (h *svcHarness) raiseOn(t *rapid.T, sku string, explicit bool) {
	h.tick(t)
	f := h.faces[sku]
	var qty *int64
	if explicit {
		q := drawExplicitQty(t, f)
		qty = &q
	}
	label, q, prio, want := predictRaise(f, qty)
	req, err := h.rig.raise.Handle(bg, usecases.RequestReplenishmentInput{SiteID: svcSite, SKU: sku, Quantity: qty})
	if want != nil {
		h.outcome(t, label, err, want, nil)
		return
	}
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
	h.outcome(t, label, nil, nil, h.register(t, req.ID(), sku, f, q, prio))
}

// drawExplicitQty draws the operator's quantity on the boundaries the model knows.
func drawExplicitQty(t *rapid.T, f *svcFaceModel) int64 {
	cands := []int64{0, 1, rapid.Int64Range(1, 80).Draw(t, "qtyAny")}
	if f != nil && f.policy != nil {
		room, usable := f.policy.max-(f.onHand-f.reserved), f.rsvOnHand-f.rsvReserved
		cands = append(cands, room, room, room+1, usable, usable+1, min(room, usable))
	}
	return rapid.SampledFrom(cands).Draw(t, "qty")
}

func predictRaise(f *svcFaceModel, qty *int64) (label string, q int64, prio replenishment.Priority, want error) {
	switch {
	case f == nil:
		return "err:raise:noAssignment", 0, "", usecases.ErrNoForwardAssignment
	case f.policy == nil:
		return "err:raise:noPolicy", 0, "", usecases.ErrNoPolicy
	case f.open != "":
		return "err:raise:open", 0, "", repository.ErrOpenRequestExists
	case qty == nil:
		return predictSized(f)
	}
	return predictExplicit(f, *qty)
}

func predictSized(f *svcFaceModel) (string, int64, replenishment.Priority, error) {
	kind, q, prio := f.detect()
	switch kind {
	case "Healthy":
		return "err:raise:nothing", 0, "", usecases.ErrNothingToReplenish
	case "NoSource":
		return "err:raise:noSource", 0, "", usecases.ErrNoSourceStock
	}
	return "ok:raise:sized", q, prio, nil
}

func predictExplicit(f *svcFaceModel, q int64) (string, int64, replenishment.Priority, error) {
	available, usable := f.onHand-f.reserved, f.rsvOnHand-f.rsvReserved
	switch {
	case usable < 1:
		return "err:raise:noSource", 0, "", usecases.ErrNoSourceStock
	case q < 1:
		return "err:raise:belowOne", 0, "", replenishment.ErrQuantityBelowOne
	case available+q > f.policy.max:
		return "err:raise:overMax", 0, "", replenishment.ErrExceedsMax
	case q > usable:
		return "err:raise:overStock", 0, "", replenishment.ErrExceedsSourceStock
	}
	prio := replenishment.PriorityNormal
	if available <= 0 {
		prio = replenishment.PriorityUrgent
	}
	return "ok:raise:explicit", q, prio, nil
}

func (h *svcHarness) cancel(t *rapid.T) {
	h.tick(t)
	cands := []string{"repl-svc-999", "repl bad"}
	cands = append(cands, h.ids...)
	cands = append(cands, h.ids...)
	id := rapid.SampledFrom(cands).Draw(t, "cancelID")
	_, err := h.rig.cancel.Handle(bg, id)
	r := h.reqs[id]
	switch {
	case id == "repl bad":
		h.outcome(t, "err:cancel:badID", err, usecases.ErrInvalidRequestID, nil)
	case r == nil:
		h.outcome(t, "err:cancel:unknown", err, repository.ErrRequestNotFound, nil)
	case r.state != replenishment.StateRequested:
		h.outcome(t, "err:cancel:notOpen", err, replenishment.ErrNotOpen, nil)
	default:
		h.closeRequest(id, replenishment.StateCancelled, replenishment.ReasonOperator, 0)
		h.outcome(t, "ok:cancel", err, nil, requestMsgs("ReplenishmentCancelled", id, map[string]any{"reason": "OPERATOR"}))
	}
}

func (h *svcHarness) freshEventID() string {
	h.evN++
	return fmt.Sprintf("ev-%d", h.evN)
}

// ---- consumed facts ----

func (h *svcHarness) relocation(t *rapid.T) (string, usecases.RelocationChange) {
	if h.last != nil && h.last.reloc != nil && rapid.IntRange(0, 3).Draw(t, "redeliverReloc") == 0 {
		return h.last.id, *h.last.reloc
	}
	id := "repl-svc-999"
	if len(h.ids) > 0 {
		cands := slices.Clone(h.ids)
		for _, f := range h.faces { // open requests twice as likely: they are the ones a relocation can complete
			if f.open != "" {
				cands = append(cands, f.open, f.open)
			}
		}
		id = rapid.SampledFrom(cands).Draw(t, "relocReq")
	}
	c := usecases.RelocationChange{RelocationID: "rel-1", SiteCode: svcSite, SKU: "SKU-1", FromBin: svcReserve, ToBin: "F-01",
		Quantity: rapid.Int64Range(1, 60).Draw(t, "relocQty"), Reason: replenishment.RelocationReason, SourceRef: id}
	if r := h.reqs[id]; r != nil {
		c.SKU, c.ToBin = r.sku, r.bin
		c.Quantity = rapid.SampledFrom([]int64{1, r.qty, c.Quantity}).Draw(t, "relocQtyB")
	}
	switch rapid.IntRange(0, 10).Draw(t, "relocFault") {
	case 0:
		c.Reason = "PUTAWAY"
	case 1:
		c.SourceRef = "repl x"
	case 2:
		c.Quantity = 0
	case 3:
		c.SiteCode = "S2"
	case 4:
		c.SKU += "-other"
	case 5:
		c.FromBin = "R-99"
	case 6:
		c.ToBin = "F-99"
	}
	return h.freshEventID(), c
}

func (h *svcHarness) relocate(t *rapid.T) {
	h.tick(t)
	evID, c := h.relocation(t)
	h.last = &svcDelivery{id: evID, reloc: &c}
	got, err := h.rig.relocate.Handle(bg, evID, c)
	want, label := h.predictRelocation(evID, c)
	if label == "reloc:invalid" {
		h.outcome(t, label, err, usecases.ErrInvalidEvent, nil)
		return
	}
	var msgs []wantMsg
	if want == usecases.OutcomeApplied {
		h.closeRequest(c.SourceRef, replenishment.StateCompleted, "", c.Quantity)
		msgs = requestMsgs("ReplenishmentCompleted", c.SourceRef, map[string]any{"quantity": float64(c.Quantity)})
	}
	if got != want {
		t.Fatalf("%s: outcome %q, want %q (%+v)", label, got, want, c)
	}
	h.outcome(t, label, err, nil, msgs)
}

// predictRelocation is the model of ApplyRelocation: the reason and the source_ref shape are
// checked before anything is claimed, then the quantity; a claimed id is a Duplicate; after
// the claim, anything that is not exactly this open request's relocation is Ignored.
func (h *svcHarness) predictRelocation(evID string, c usecases.RelocationChange) (usecases.Outcome, string) {
	switch {
	case c.Reason != replenishment.RelocationReason:
		return usecases.OutcomeIgnored, "reloc:ignoredReason"
	case c.SourceRef == "repl x":
		return usecases.OutcomeIgnored, "reloc:ignoredRef"
	case c.Quantity < 1:
		return "", "reloc:invalid"
	case h.claimed[evID]:
		return usecases.OutcomeDuplicate, "reloc:duplicate"
	}
	h.claimed[evID] = true
	r := h.reqs[c.SourceRef]
	switch {
	case r == nil:
		return usecases.OutcomeIgnored, "reloc:ignoredUnknown"
	case c.SiteCode != svcSite:
		return usecases.OutcomeIgnored, "reloc:ignoredSite"
	case r.state != replenishment.StateRequested:
		return usecases.OutcomeIgnored, "reloc:ignoredNotOpen"
	case c.SKU != r.sku || c.FromBin != svcReserve || c.ToBin != r.bin:
		return usecases.OutcomeIgnored, "reloc:ignoredMismatch"
	}
	return usecases.OutcomeApplied, "reloc:applied"
}

func (h *svcHarness) levelChange(t *rapid.T) (string, usecases.BinLevelChange) {
	if h.last != nil && h.last.level != nil && rapid.IntRange(0, 3).Draw(t, "redeliverLevel") == 0 {
		return h.last.id, *h.last.level
	}
	sku := drawFaceSKU(t)
	f := h.faces[sku]
	c := usecases.BinLevelChange{SiteCode: svcSite, Bin: svcBins[sku], SKU: sku, Version: f.version}
	if rapid.Bool().Draw(t, "reserveBin") {
		c.Bin, c.Version = svcReserve, f.rsvVersion
	}
	c.OnHand = rapid.SampledFrom([]int64{0, 1, rapid.Int64Range(0, 12).Draw(t, "onHandLow"), rapid.Int64Range(0, 120).Draw(t, "onHandAny")}).Draw(t, "onHand")
	c.Reserved = rapid.SampledFrom([]int64{0, 0, rapid.Int64Range(0, c.OnHand+3).Draw(t, "reservedAny")}).Draw(t, "reserved")
	c.Version += rapid.SampledFrom([]int64{1, 1, 1, 2, 0, -1}).Draw(t, "levelStep")
	switch rapid.IntRange(0, 9).Draw(t, "levelFault") {
	case 0:
		c.OwnerRef = "SELLER-1"
	case 1:
		c.OnHand = -1
	}
	return h.freshEventID(), c
}

func (h *svcHarness) binLevel(t *rapid.T) {
	h.tick(t)
	evID, c := h.levelChange(t)
	h.last = &svcDelivery{id: evID, level: &c}
	got, err := h.rig.binLevel.Handle(bg, evID, c)
	f := h.faces[c.SKU]
	stored := &f.version
	onHand, reserved := &f.onHand, &f.reserved
	if c.Bin == svcReserve {
		stored, onHand, reserved = &f.rsvVersion, &f.rsvOnHand, &f.rsvReserved
	}
	var want usecases.Outcome
	var label string
	switch {
	case c.OnHand < 0 || c.Reserved < 0 || c.Version < 1:
		h.outcome(t, "level:invalid", err, usecases.ErrInvalidEvent, nil)
		return
	case h.claimed[evID]:
		want, label = usecases.OutcomeDuplicate, "level:duplicate"
	case c.OwnerRef != "":
		want, label = usecases.OutcomeIgnored, "level:ignoredOwner"
	case c.Version <= *stored:
		want, label = usecases.OutcomeStale, "level:stale"
	default:
		want, label = usecases.OutcomeApplied, "level:applied"
		*onHand, *reserved, *stored = c.OnHand, c.Reserved, c.Version
	}
	h.claimed[evID] = true
	if got != want {
		t.Fatalf("%s: outcome %q, want %q (%+v)", label, got, want, c)
	}
	var msgs []wantMsg
	if want == usecases.OutcomeApplied {
		msgs, label = h.evaluateFace(t, c.SKU, label)
	}
	h.outcome(t, label, err, nil, msgs)
}

// evaluateFace is the model of the evaluation a level change triggers: a Raise verdict
// stores a request, whose id is read from the repository and must be fresh.
func (h *svcHarness) evaluateFace(t *rapid.T, sku, label string) ([]wantMsg, string) {
	f := h.faces[sku]
	kind, q, prio := f.detect()
	if kind != "Raise" {
		return nil, label
	}
	open, found, err := h.rig.requests.OpenFor(bg, svcSite, svcBins[sku], sku)
	if err != nil || !found {
		t.Fatalf("the model predicts a raise of %d on %s, the repository has none (%v)", q, sku, err)
	}
	return h.register(t, open.ID(), sku, f, q, prio), label + ":raised"
}

func (h *svcHarness) sweep(t *rapid.T) {
	h.tick(t)
	type step struct {
		kind string
		q    int64
		prio replenishment.Priority
	}
	plan := map[string]step{}
	counts := map[string]int{}
	for _, sku := range []string{"SKU-1", "SKU-2"} { // forward-bin order: F-01, F-02
		k, q, p := h.faces[sku].detect()
		plan[sku] = step{k, q, p}
		counts[k]++
	}
	sum, err := h.rig.sweep.Handle(bg, svcSite)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	got := map[string]int{"Raise": sum.Raised, "Healthy": sum.Healthy, "AlreadyOpen": sum.AlreadyOpen, "NoPolicy": sum.NoPolicy, "NoSource": sum.NoSource}
	for k, n := range got {
		if n != counts[k] {
			t.Fatalf("sweep summary %+v, model %v", sum, counts)
		}
		if n > 0 {
			h.cov.ran("sweep:" + k)
		}
	}
	if sum.Evaluated != 2 || len(sum.RequestIDs) != counts["Raise"] {
		t.Fatalf("sweep summary %+v, model %v", sum, counts)
	}
	var msgs []wantMsg
	i := 0
	for _, sku := range []string{"SKU-1", "SKU-2"} {
		if s := plan[sku]; s.kind == "Raise" {
			msgs = append(msgs, h.register(t, sum.RequestIDs[i], sku, h.faces[sku], s.q, s.prio)...)
			i++
		}
	}
	h.outcome(t, "sweep", nil, nil, msgs)
}

// check is the invariant: every request, policy, open-request slot and bin level in the
// adapters equals the model, and no step left an unpredicted outbox row.
func (h *svcHarness) check(t *rapid.T) {
	for _, id := range h.ids {
		r := h.reqs[id]
		got, err := h.rig.requests.Get(bg, id)
		if err != nil || !r.snapshotMatches(got.Snapshot()) {
			t.Fatalf("request %s = %+v (%v), model %+v", id, got, err, r)
		}
		h.cov.reached(string(r.state))
	}
	for sku, f := range h.faces {
		h.checkFace(t, sku, f)
	}
	if err := h.rig.newMessages(nil); err != nil {
		t.Fatalf("invariant: %v", err)
	}
}

func (h *svcHarness) checkFace(t *rapid.T, sku string, f *svcFaceModel) {
	rec, err := h.rig.policies.Get(bg, svcSite, sku)
	if (f.policy == nil) != errors.Is(err, repository.ErrPolicyNotFound) || (f.policy != nil && !f.policy.matches(rec.Policy, sku)) {
		t.Fatalf("policy %s = %+v (%v), model %+v", sku, rec.Policy, err, f.policy)
	}
	open, found, err := h.rig.requests.OpenFor(bg, svcSite, svcBins[sku], sku)
	if err != nil || found != (f.open != "") || (found && open.ID() != f.open) {
		t.Fatalf("open request of %s = %v/%v (%v), model %q", sku, open, found, err, f.open)
	}
	h.checkLevels(t, sku, f)
}

func (h *svcHarness) checkLevels(t *rapid.T, sku string, f *svcFaceModel) {
	fwd, err1 := h.rig.read.BinLevel(bg, svcSite, svcBins[sku], sku)
	rsv, err2 := h.rig.read.BinLevel(bg, svcSite, svcReserve, sku)
	if err1 != nil || err2 != nil || fwd.OnHand != f.onHand || fwd.Reserved != f.reserved || fwd.Version != f.version ||
		rsv.OnHand != f.rsvOnHand || rsv.Reserved != f.rsvReserved || rsv.Version != f.rsvVersion {
		t.Fatalf("levels of %s = %+v / %+v, model %+v", sku, fwd, rsv, f)
	}
}

func runServiceModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		h := newSvcHarness(t, cov)
		t.Repeat(cov.wrap(map[string]func(*rapid.T){
			"declare": h.declare, "remove": h.remove, "raise": h.raise, "raiseReady": h.raiseReady, "cancel": h.cancel,
			"relocate": h.relocate, "binLevel": h.binLevel, "sweep": h.sweep, "": h.check,
		}))
	})
}

// TestServiceModelProp: any sequence of policy declarations and removals, manual raises,
// cancellations, StockRelocated and BinStockLevelChanged deliveries (fresh, redelivered,
// stale, seller-owned or malformed) and site sweeps keeps the service equal to the model:
// each refusal is the documented error and writes nothing, each outcome is the predicted
// one, a redelivered CloudEvents id is a Duplicate that writes nothing, raised quantities
// follow the MIN_MAX rules, and each step writes exactly the predicted CloudEvents rows
// (type, subject, topic, count, quantity/reason/version).
func TestServiceModelProp(t *testing.T) { runServiceModel(t, nil) }

// TestServiceModelPropCoverage: across five 100-check runs (pooled, see PBT.md) every
// command and every outcome the model distinguishes happens and every request state is
// reached.
func TestServiceModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	for range 5 {
		runServiceModel(t, cov)
	}
	also := []string{
		"ok:declare", "ok:redeclare", "err:declare:exists", "err:declare:conflict", "err:declare:bounds", "err:declare:multiple",
		"ok:remove", "ok:remove:cancelling", "err:remove:notFound", "err:remove:conflict",
		"ok:raise:sized", "ok:raise:explicit", "err:raise:noAssignment", "err:raise:noPolicy", "err:raise:open",
		"err:raise:nothing", "err:raise:noSource", "err:raise:belowOne", "err:raise:overMax", "err:raise:overStock",
		"ok:cancel", "err:cancel:badID", "err:cancel:unknown", "err:cancel:notOpen",
		"reloc:applied", "reloc:ignoredReason", "reloc:ignoredRef", "reloc:invalid", "reloc:duplicate",
		"reloc:ignoredUnknown", "reloc:ignoredSite", "reloc:ignoredNotOpen", "reloc:ignoredMismatch",
		"level:applied", "level:applied:raised", "level:duplicate", "level:ignoredOwner", "level:stale", "level:invalid",
		"sweep:Raise", "sweep:Healthy", "sweep:AlreadyOpen", "sweep:NoPolicy", "sweep:NoSource",
	}
	cov.require(t, also, []string{string(replenishment.StateRequested), string(replenishment.StateCompleted), string(replenishment.StateCancelled)})
}
