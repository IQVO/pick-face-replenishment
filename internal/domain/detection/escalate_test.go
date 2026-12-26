package detection_test

import (
	"testing"

	"github.com/claudioed/pick-face-replenishment/internal/domain/detection"
	"github.com/claudioed/pick-face-replenishment/internal/domain/policy"
	"github.com/claudioed/pick-face-replenishment/internal/domain/replenishment"
)

// ADR 0019: an open NORMAL request escalates when nothing is available in its
// face; with the switch off the verdict stays AlreadyOpen.
func TestDetectEscalate(t *testing.T) {
	minMax := policy.Policy{MinQty: 10, MaxQty: 60, Multiple: 1}
	cover := policy.Policy{Kind: policy.KindDemandCover, Multiple: 1, TargetDaysOfCover: 3, DemandWindowDays: 7}
	const normal, urgent = replenishment.PriorityNormal, replenishment.PriorityUrgent
	cases := []struct {
		name             string
		p                policy.Policy
		onHand, reserved int64
		demand           int64
		prio             replenishment.Priority
		on               bool
		want             detection.Kind
	}{
		{"empty", minMax, 0, 0, 0, normal, true, detection.KindEscalate},
		{"all reserved", minMax, 5, 5, 0, normal, true, detection.KindEscalate},
		{"over reserved", minMax, 4, 5, 0, normal, true, detection.KindEscalate},
		{"one left", minMax, 1, 0, 0, normal, true, detection.KindAlreadyOpen},
		{"already urgent", minMax, 0, 0, 0, urgent, true, detection.KindAlreadyOpen},
		{"off", minMax, 0, 0, 0, normal, false, detection.KindAlreadyOpen},
		{"cover with demand", cover, 0, 0, 1, normal, true, detection.KindEscalate},
		{"cover without demand", cover, 0, 0, 0, normal, true, detection.KindAlreadyOpen},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := detection.Detect(detection.Input{
				Face:   detection.PickFace{Site: "WH1", ForwardBin: "F", SKU: "S", OnHand: c.onHand, Reserved: c.reserved},
				Policy: &c.p, DemandUnits: c.demand, Escalate: c.on,
				Open: &detection.OpenRequest{Quantity: 50, Priority: c.prio},
			}, detection.FullestReserve{})
			if got.Kind != c.want {
				t.Fatalf("Kind = %s, want %s", got.Kind, c.want)
			}
		})
	}
}
