// Package detection holds the pure replenishment detector (ADR 0002): given a
// pick face, its policy, the request already open for it, if any, and the
// reserve bins that could supply it, it says whether to raise a request and
// with what parameters. No I/O, no clock, no randomness: the same input in any
// slice order gives the same Outcome. Decision logic is written as if chains
// with early returns.
package detection

import (
	"github.com/claudioed/pick-face-replenishment/internal/domain/policy"
	"github.com/claudioed/pick-face-replenishment/internal/domain/replenishment"
)

// PickFace is one forward bin and the SKU it holds, with its current level
// from the event-fed bin stock copy.
type PickFace struct {
	Site       string
	ForwardBin string
	SKU        string
	OnHand     int64
	Reserved   int64
}

// OpenRequest is the request already open for the pick face: its quantity is
// inbound stock that has not arrived yet.
type OpenRequest struct {
	Quantity int64
	// Priority is read only when Input.Escalate is on.
	Priority replenishment.Priority
}

// ReserveBin is a candidate source: a reserve-zone bin of the pick face's site
// holding the SKU, with its level. The caller filters by site and zone; the
// detector only ranks.
type ReserveBin struct {
	Bin      string
	OnHand   int64
	Reserved int64
}

// Usable is the units the bin can give up now: on hand minus reserved.
func (b ReserveBin) Usable() int64 { return b.OnHand - b.Reserved }

// Input is everything one detection needs.
type Input struct {
	Face PickFace
	// Policy is the declared policy of the face's site and SKU; nil when none.
	Policy *policy.Policy
	// Open is the open request for this face, or nil.
	Open *OpenRequest
	// Reserve is the candidate source bins, in any order.
	Reserve []ReserveBin
	// DemandUnits is the net units of demand added for the face's site and
	// SKU over the DEMAND_COVER policy's demand window ending at the
	// evaluation instant (its rolling demand rate times the window). Only a
	// DEMAND_COVER policy reads it; 0 means no demand (ADR 0015).
	DemandUnits int64
	// Escalate allows the verdict Escalate (ADR 0019). Off, an open request
	// is always AlreadyOpen.
	Escalate bool
}

// Kind is the verdict of a detection.
type Kind string

// The six verdicts.
const (
	// KindRaise: raise a request with Outcome.Params.
	KindRaise Kind = "Raise"
	// KindHealthy: the projected level is above the minimum.
	KindHealthy Kind = "Healthy"
	// KindAlreadyOpen: a request is already open for the face.
	KindAlreadyOpen Kind = "AlreadyOpen"
	// KindEscalate: the open request is NORMAL and the face has emptied:
	// raise its priority.
	KindEscalate Kind = "Escalate"
	// KindNoPolicy: no usable policy is declared for the face.
	KindNoPolicy Kind = "NoPolicy"
	// KindNoSource: the face is low but nothing can be moved: no candidate
	// reserve bin, or less than one multiple of the policy fits.
	KindNoSource Kind = "NoSource"
)

// Params are the parameters of a request to raise; the face's site, forward bin
// and SKU come from the input.
type Params struct {
	SourceBin    string
	SourceUsable int64
	Quantity     int64
	Priority     replenishment.Priority
	PolicyMin    int64
	PolicyMax    int64
}

// Outcome is the result of one detection. Available and Projected are always
// set; Params only when Kind is KindRaise.
type Outcome struct {
	Kind Kind
	// Available is OnHand - Reserved of the forward bin.
	Available int64
	// Projected is Available plus the open request's quantity, if any.
	Projected int64
	Params    Params
}

// Detect runs the detector with the given source bin policy.
//
// Rules (final): Available = OnHand - Reserved; Projected = Available + the
// open request quantity (else 0). Without a usable policy the verdict is
// NoPolicy; with an open request, AlreadyOpen, or Escalate when Input.Escalate
// is on, the request is NORMAL and Available <= 0 (a DEMAND_COVER face with no
// demand stays AlreadyOpen: nothing is waiting). A MIN_MAX policy raises a
// request only when Projected <= MinQty: need = MaxQty - Projected, rounded
// down to a multiple; the source is chosen by src and the quantity capped at
// its usable stock and rounded down again; a quantity below 1 or no source is
// NoSource. The priority is URGENT when Available <= 0, else NORMAL. A
// DEMAND_COVER policy runs the cover rules of ADR 0015 (see cover).
func Detect(in Input, src SourceBinPolicy) Outcome {
	out := Outcome{Available: in.Face.OnHand - in.Face.Reserved}
	out.Projected = out.Available
	if in.Open != nil {
		out.Projected += in.Open.Quantity
	}
	if in.Policy == nil || in.Policy.Multiple < 1 {
		out.Kind = KindNoPolicy
		return out
	}
	if in.Open != nil {
		out.Kind = openKind(in, out.Available)
		return out
	}
	if in.Policy.Kind == policy.KindDemandCover {
		return cover(in, src, out)
	}
	if out.Projected > in.Policy.MinQty {
		out.Kind = KindHealthy
		return out
	}
	return raise(in, src, out)
}

// openKind is the verdict for a face that already has an open request.
func openKind(in Input, available int64) Kind {
	if !in.Escalate || available > 0 {
		return KindAlreadyOpen
	}
	if in.Open.Priority != replenishment.PriorityNormal {
		return KindAlreadyOpen
	}
	if in.Policy.Kind == policy.KindDemandCover && in.DemandUnits <= 0 {
		return KindAlreadyOpen
	}
	return KindEscalate
}

// cover is the DEMAND_COVER rule (ADR 0015), all integer arithmetic: the
// demand rate is DemandUnits / DemandWindowDays units/day, coverDays is
// Projected / rate, and every comparison cross-multiplies. No demand
// (DemandUnits <= 0) or a cover at or above the target is Healthy: nothing to
// replenish. Otherwise shortfall = targetDays * DemandUnits -
// Projected * windowDays (the units needed to reach target cover), the
// quantity is its ceiling over the window, capped at the chosen source's
// usable stock, the request's bounds are the cover equivalents (min 0, max
// the target-cover units — Projected + quantity never exceeds it), and the
// priority is URGENT when the face covers at most half the target days.
func cover(in Input, src SourceBinPolicy, out Outcome) Outcome {
	p := in.Policy
	u, w := in.DemandUnits, p.DemandWindowDays
	if u <= 0 {
		out.Kind = KindHealthy
		return out
	}
	shortfall := p.TargetDaysOfCover*u - out.Projected*w
	if shortfall <= 0 {
		out.Kind = KindHealthy
		return out
	}
	bin, ok := src.Choose(in.Face.ForwardBin, in.Reserve)
	if !ok {
		out.Kind = KindNoSource
		return out
	}
	qty := min((shortfall+w-1)/w, bin.Usable())
	if qty < 1 {
		out.Kind = KindNoSource
		return out
	}
	out.Kind = KindRaise
	out.Params = Params{
		SourceBin:    bin.Bin,
		SourceUsable: bin.Usable(),
		Quantity:     qty,
		Priority:     coverPriority(out.Projected, p.TargetDaysOfCover, u, w),
		PolicyMin:    0,
		PolicyMax:    (p.TargetDaysOfCover*u + w - 1) / w,
	}
	return out
}

// coverPriority is the DEMAND_COVER urgency: URGENT when the face covers at
// most half the target days of cover (2 * Projected * window <= target *
// demand units), else NORMAL. A face with nothing usable is always URGENT.
func coverPriority(projected, target, u, w int64) replenishment.Priority {
	if 2*projected*w <= target*u {
		return replenishment.PriorityUrgent
	}
	return replenishment.PriorityNormal
}

func raise(in Input, src SourceBinPolicy, out Outcome) Outcome {
	p := in.Policy
	qty := p.RoundDown(p.MaxQty - out.Projected)
	bin, ok := src.Choose(in.Face.ForwardBin, in.Reserve)
	if !ok {
		out.Kind = KindNoSource
		return out
	}
	qty = min(qty, bin.Usable())
	qty = p.RoundDown(qty)
	if qty < 1 {
		out.Kind = KindNoSource
		return out
	}
	out.Kind = KindRaise
	out.Params = Params{
		SourceBin:    bin.Bin,
		SourceUsable: bin.Usable(),
		Quantity:     qty,
		Priority:     priorityFor(out.Available),
		PolicyMin:    p.MinQty,
		PolicyMax:    p.MaxQty,
	}
	return out
}

func priorityFor(available int64) replenishment.Priority {
	if available <= 0 {
		return replenishment.PriorityUrgent
	}
	return replenishment.PriorityNormal
}
