package usecases_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/claudioed/pick-face-replenishment/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/pick-face-replenishment/internal/adapters/outbound/events"
	"github.com/claudioed/pick-face-replenishment/internal/adapters/outbound/memory"
	"github.com/claudioed/pick-face-replenishment/internal/application/outbox"
	"github.com/claudioed/pick-face-replenishment/internal/application/repository"
	"github.com/claudioed/pick-face-replenishment/internal/application/usecases"
	"github.com/claudioed/pick-face-replenishment/internal/domain/policy"
	"github.com/claudioed/pick-face-replenishment/internal/domain/replenishment"
)

// The rig of the service model test (service_model_prop_test.go): the real use cases over
// the in-memory adapters, with the REAL CloudEvents encoder (events.Sink) writing into an
// in-memory outbox that takes part in the unit of work, so a refused command provably
// leaves no message behind. Site S1 has two pick faces (F-01 holds SKU-1, F-02 holds
// SKU-2) and one reserve bin R-01 holding both SKUs; SKU-3 has no forward assignment.

const (
	svcSite    = "S1"
	svcReserve = "R-01"
	typePrefix = "com.warehouse.wms.pick-face-replenishment."
	topicMain  = "warehouse.pick-face-replenishment.events"
	topicStats = "warehouse.pick-face-replenishment.analytics"
)

var svcBins = map[string]string{"SKU-1": "F-01", "SKU-2": "F-02"}

// svcOutbox is the in-memory outbox: a UoW participant, so a rollback drops the rows.
type svcOutbox struct {
	mu   sync.Mutex
	msgs []outbox.Message
}

func (o *svcOutbox) Insert(_ context.Context, msgs ...outbox.Message) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.msgs = append(o.msgs, msgs...)
	return nil
}

func (o *svcOutbox) Snapshot() func() {
	o.mu.Lock()
	defer o.mu.Unlock()
	saved := slices.Clone(o.msgs)
	return func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		o.msgs = saved
	}
}

func (o *svcOutbox) all() []outbox.Message {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.msgs)
}

type svcClock struct{ now time.Time }

func (c *svcClock) Now() time.Time { return c.now }

type svcIDs struct{ n int }

func (s *svcIDs) NewRequestID() string {
	s.n++
	return fmt.Sprintf("repl-svc-%03d", s.n)
}

type svcRig struct {
	clock     *svcClock
	policies  *memory.PolicyRepo
	requests  *memory.RequestRepo
	read      *memory.ReadModel
	out       *svcOutbox
	declare   *usecases.DeclarePolicy
	remove    *usecases.RemovePolicy
	raise     *usecases.RaiseManualRequest
	cancel    *usecases.CancelRequest
	relocate  *usecases.ApplyRelocation
	binLevel  *usecases.ApplyBinLevel
	sweep     *usecases.EvaluateSite
	seenCount int
}

func newSvcRig(start time.Time) (*svcRig, error) {
	r := &svcRig{
		clock: &svcClock{now: start}, policies: memory.NewPolicyRepo(), requests: memory.NewRequestRepo(),
		read: memory.NewReadModel(), out: &svcOutbox{},
	}
	processed := memory.NewProcessedEventRepo()
	uow := memory.NewUnitOfWork(r.policies, r.requests, r.read, processed, r.out)
	n := 0
	sink := &events.Sink{Outbox: r.out, NewID: func() string { n++; return fmt.Sprintf("ce-%04d", n) }}
	eval := usecases.Evaluator{
		Policies: r.policies, Requests: r.requests, Read: r.read, Events: sink,
		Clock: r.clock, IDs: &svcIDs{}, Zones: usecases.DefaultZoneConfig(),
	}
	intake := usecases.Intake{UoW: uow, Processed: processed}
	r.declare = &usecases.DeclarePolicy{Policies: r.policies, Events: sink, UoW: uow, Clock: r.clock}
	r.remove = &usecases.RemovePolicy{Policies: r.policies, Requests: r.requests, Events: sink, UoW: uow, Clock: r.clock}
	r.raise = &usecases.RaiseManualRequest{Eval: eval, UoW: uow}
	r.cancel = &usecases.CancelRequest{Requests: r.requests, Events: sink, UoW: uow, Clock: r.clock}
	r.relocate = &usecases.ApplyRelocation{Intake: intake, Requests: r.requests, Events: sink, Clock: r.clock}
	r.binLevel = &usecases.ApplyBinLevel{Intake: intake, Eval: eval}
	r.sweep = &usecases.EvaluateSite{Eval: eval, UoW: uow}
	return r, r.seed()
}

func (r *svcRig) seed() error {
	stamp := repository.MapStamp{PlanID: "plan-svc", ApprovedAt: r.clock.now}
	for _, err := range []error{
		r.read.SaveZone(bg, repository.Zone{ID: "z-fwd", SiteCode: svcSite, ZoneCode: "FWD"}),
		r.read.SaveZone(bg, repository.Zone{ID: "z-rsv", SiteCode: svcSite, ZoneCode: "RSV"}),
		r.read.SaveLocation(bg, repository.Location{Code: "F-01", ZoneID: "z-fwd"}),
		r.read.SaveLocation(bg, repository.Location{Code: "F-02", ZoneID: "z-fwd"}),
		r.read.SaveLocation(bg, repository.Location{Code: svcReserve, ZoneID: "z-rsv"}),
		r.read.ReplaceAssignments(bg, svcSite, stamp, []repository.Assignment{
			{SiteID: svcSite, SKU: "SKU-1", Bin: "F-01"}, {SiteID: svcSite, SKU: "SKU-2", Bin: "F-02"},
		}),
	} {
		if err != nil {
			return err
		}
	}
	return nil
}

// wantMsg is one outbox row the model predicts: its CloudEvents type, subject and topic,
// and the data fields that carry the decision (quantity, reason, version).
type wantMsg struct {
	typ, subject, topic string
	data                map[string]any
}

func requestMsgs(name, id string, data map[string]any) []wantMsg {
	typ := typePrefix + "replenishment." + name
	return []wantMsg{{typ, id, topicMain, data}, {typ, id, topicStats, data}}
}

func policyMsg(sku string, version int64) []wantMsg {
	return []wantMsg{{typePrefix + "policy.ReplenishmentPolicyDeclared", svcSite + "/" + sku, topicStats, map[string]any{"version": float64(version)}}}
}

// newMessages decodes every outbox row written since the last call through the real
// CloudEvents decoder and compares type, subject, topic and the predicted data fields.
func (r *svcRig) newMessages(want []wantMsg) error {
	all := r.out.all()
	fresh := all[r.seenCount:]
	r.seenCount = len(all)
	if len(fresh) != len(want) {
		return fmt.Errorf("outbox got %d new rows %v, want %d %v", len(fresh), typesOf(fresh), len(want), want)
	}
	for i, m := range fresh {
		e, err := cloudevents.Decode(m.Value)
		if err != nil {
			return fmt.Errorf("row %d is not a CloudEvent: %w", i, err)
		}
		w := want[i]
		if e.Type() != w.typ || e.Subject() != w.subject || m.Topic != w.topic || m.EventType != w.typ || m.Subject != w.subject {
			return fmt.Errorf("row %d = %s %s on %s, want %s %s on %s", i, e.Type(), e.Subject(), m.Topic, w.typ, w.subject, w.topic)
		}
		var data map[string]any
		if err := json.Unmarshal(e.Data(), &data); err != nil {
			return fmt.Errorf("row %d data: %w", i, err)
		}
		for k, v := range w.data {
			if !reflect.DeepEqual(data[k], v) {
				return fmt.Errorf("row %d data[%s] = %v, want %v (%v)", i, k, data[k], v, data)
			}
		}
	}
	return nil
}

func typesOf(msgs []outbox.Message) []string {
	out := make([]string, len(msgs))
	for i, m := range msgs {
		out[i] = m.EventType + "@" + m.Subject
	}
	return out
}

// ---- the model ----

type svcPolicyModel struct{ min, max, mult, version int64 }

type svcFaceModel struct {
	onHand, reserved, version int64
	rsvOnHand, rsvReserved    int64
	rsvVersion                int64
	policy                    *svcPolicyModel
	open                      string
}

type svcRequestModel struct {
	sku, bin   string
	qty, moved int64
	prio       replenishment.Priority
	min, max   int64
	state      replenishment.State
	reason     replenishment.CancelReason
	version    int64
}

// roundDown is the naive oracle: the largest multiple of m not above n, by counting down.
func roundDown(n, m int64) int64 {
	for x := n; x >= m; x-- {
		if x%m == 0 {
			return x
		}
	}
	return 0
}

// detect is the model's statement of the MIN_MAX detector rules (ADR 0002) for a face with
// no open request: Healthy above the minimum, else the need rounded down to a multiple,
// capped at the reserve's usable stock and rounded down again; nothing to move is
// NoSource. It returns the kind and, for a raise, the quantity and priority.
func (f *svcFaceModel) detect() (kind string, qty int64, prio replenishment.Priority) {
	p := f.policy
	switch {
	case p == nil:
		return "NoPolicy", 0, ""
	case f.open != "":
		return "AlreadyOpen", 0, ""
	}
	available := f.onHand - f.reserved
	if available > p.min {
		return "Healthy", 0, ""
	}
	usable := f.rsvOnHand - f.rsvReserved
	if usable < 1 {
		return "NoSource", 0, ""
	}
	qty = roundDown(min(roundDown(p.max-available, p.mult), usable), p.mult)
	if qty < 1 {
		return "NoSource", 0, ""
	}
	prio = replenishment.PriorityNormal
	if available <= 0 {
		prio = replenishment.PriorityUrgent
	}
	return "Raise", qty, prio
}

func (r svcRequestModel) snapshotMatches(s replenishment.Snapshot) bool {
	return s.SiteID == svcSite && s.SKU == r.sku && s.ForwardBin == r.bin && s.SourceBin == svcReserve &&
		s.Quantity == r.qty && s.MovedQuantity == r.moved && s.Priority == r.prio && s.PolicyMin == r.min &&
		s.PolicyMax == r.max && s.State == r.state && s.CancelReason == r.reason && s.Version == r.version
}

func (p *svcPolicyModel) matches(got policy.Policy, sku string) bool {
	want := policy.Policy{SiteID: svcSite, SKU: sku, MinQty: p.min, MaxQty: p.max, Multiple: p.mult, Version: p.version, Source: policy.SourceDeclared}
	return got == want
}
