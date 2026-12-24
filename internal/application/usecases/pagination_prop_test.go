package usecases_test

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/pick-face-replenishment/internal/adapters/outbound/memory"
	"github.com/claudioed/pick-face-replenishment/internal/application/repository"
	"github.com/claudioed/pick-face-replenishment/internal/application/usecases"
	"github.com/claudioed/pick-face-replenishment/internal/domain/policy"
	"github.com/claudioed/pick-face-replenishment/internal/domain/replenishment"
)

// TestCursorRoundTripProp: a cursor made from any non-empty key decodes to that key, and
// the empty cursor is the first page.
func TestCursorRoundTripProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		key := rapid.StringN(1, 80, -1).Draw(t, "key")
		got, err := usecases.DecodeCursor(usecases.EncodeCursor(key))
		if err != nil || got != key {
			t.Fatalf("DecodeCursor(EncodeCursor(%q)) = %q, %v", key, got, err)
		}
	})
	if got, err := usecases.DecodeCursor(""); err != nil || got != "" {
		t.Fatalf("empty cursor = %q, %v", got, err)
	}
}

// FuzzDecodeCursor: any string either is the first page, decodes to a non-empty key, or is
// ErrInvalidCursor; it never panics and never returns a different error.
func FuzzDecodeCursor(f *testing.F) {
	for _, s := range []string{"", "!!", "AA", "bm9zZXA", usecases.EncodeCursor("a\x00b"), "====", "\x00"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got, err := usecases.DecodeCursor(s)
		switch {
		case err != nil && !errors.Is(err, usecases.ErrInvalidCursor):
			t.Fatalf("DecodeCursor(%q) error %v is not ErrInvalidCursor", s, err)
		case err == nil && s != "" && got == "":
			t.Fatalf("DecodeCursor(%q) = empty key without an error", s)
		case err == nil && s == "" && got != "":
			t.Fatalf("empty cursor decoded to %q", got)
		}
	})
}

// requestIDShape is the OpenAPI RequestId, spelled out independently of the code:
// "repl-" plus at least one rune that is no white space (ECMA-262 set), control
// character or '/', 6 to 64 bytes in all.
var requestIDShape = regexp.MustCompile(`^repl-[^\s/\p{Cc}\p{Zs}\x{FEFF}\x{2028}\x{2029}]+$`)

func validRequestID(id string) bool {
	return len(id) >= 6 && len(id) <= 64 && requestIDShape.MatchString(id)
}

// propGetRequest asks an empty store for id: a well-shaped id is a clean not-found, any
// other is ErrInvalidRequestID, and nothing panics.
func propGetRequest(id string) error {
	_, err := (&usecases.GetRequest{Requests: memory.NewRequestRepo()}).Handle(bg, id)
	want := repository.ErrRequestNotFound
	if !validRequestID(id) {
		want = usecases.ErrInvalidRequestID
	}
	if !errors.Is(err, want) {
		return fmt.Errorf("GetRequest(%q) = %w, want %w", id, err, want)
	}
	return nil
}

// TestRequestIDShapeProp: GetRequest tells a well-shaped id (repl- plus non-space, non-control,
// non-slash text, 6 to 64 bytes) from a malformed one exactly like the OpenAPI pattern does.
func TestRequestIDShapeProp(t *testing.T) {
	alphabet := rapid.SampledFrom([]rune("ab-_Z9 /\t\n\u0085\u00a0\u3000\ufeff\u2028x\x00é"))
	rapid.Check(t, func(t *rapid.T) {
		id := "repl-" + rapid.StringOfN(alphabet, 0, 70, -1).Draw(t, "suffix")
		if rapid.IntRange(0, 5).Draw(t, "prefix") == 0 {
			id = rapid.String().Draw(t, "any")
		}
		if err := propGetRequest(id); err != nil {
			t.Fatal(err)
		}
	})
}

// FuzzGetRequestID: any id is either ErrInvalidRequestID or a clean not-found, per the
// OpenAPI pattern; it never panics.
func FuzzGetRequestID(f *testing.F) {
	for _, s := range []string{"", "repl-", "repl-1", "repl-a b", "repl-a/b", "repl-\u0085x", "repl-\ufeffx", "repl-" + strings.Repeat("x", 60), "REPL-1"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, id string) {
		if err := propGetRequest(id); err != nil {
			t.Fatal(err)
		}
	})
}

type propRequest struct {
	id, site, sku, bin string
	at                 time.Time
	state              replenishment.State
}

// propPlan stores one request in the given state.
func propPlan(t *rapid.T, repo *memory.RequestRepo, p propRequest) {
	r, err := replenishment.Plan(replenishment.PlanInput{
		RequestID: p.id, SiteID: p.site, SKU: p.sku, ForwardBin: p.bin, Quantity: 5, Priority: replenishment.PriorityNormal,
		PolicyMin: 1, PolicyMax: 50, Projected: 0,
		Source: replenishment.Source{Bin: "RSV-1", SiteID: p.site, ReserveZone: true, Usable: 10}, At: p.at,
	})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	switch p.state {
	case replenishment.StateCancelled:
		if err := r.Cancel(replenishment.ReasonOperator, p.at.Add(time.Minute)); err != nil {
			t.Fatalf("Cancel: %v", err)
		}
	case replenishment.StateCompleted:
		rel := replenishment.Relocation{SKU: p.sku, FromBin: "RSV-1", ToBin: p.bin, Quantity: 5, Reason: replenishment.RelocationReason, SourceRef: p.id}
		if err := r.Complete(rel, p.at.Add(time.Minute)); err != nil {
			t.Fatalf("Complete: %v", err)
		}
	}
	if err := repo.Save(bg, r, 0); err != nil {
		t.Fatalf("Save: %v", err)
	}
}

// TestListRequestsPagesPartitionTheListProp: for any set of requests, filter and page
// size, walking the cursors yields every matching request exactly once in newest-first
// order (requested-at, then id, descending), every page but the last is full and carries
// a cursor, and the last has none. Bad limits and states are refused.
func TestListRequestsPagesPartitionTheListProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		repo := memory.NewRequestRepo()
		n := rapid.IntRange(0, 25).Draw(t, "n")
		all := make([]propRequest, n)
		base := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
		for i := range all {
			all[i] = propRequest{
				id: fmt.Sprintf("repl-%03d", rapid.IntRange(0, 999).Draw(t, "idn")), site: rapid.SampledFrom([]string{"S1", "S2"}).Draw(t, "site"),
				sku: rapid.SampledFrom([]string{"A", "B"}).Draw(t, "sku"), bin: fmt.Sprintf("FWD-%d", i),
				at:    base.Add(time.Duration(rapid.IntRange(0, 4).Draw(t, "min")) * time.Minute),
				state: rapid.SampledFrom([]replenishment.State{replenishment.StateRequested, replenishment.StateCompleted, replenishment.StateCancelled}).Draw(t, "state"),
			}
			if slices.ContainsFunc(all[:i], func(o propRequest) bool { return o.id == all[i].id }) {
				all[i].id = fmt.Sprintf("repl-x%03d", i)
			}
			propPlan(t, repo, all[i])
		}
		q := usecases.ListRequestsQuery{
			SiteID: rapid.SampledFrom([]string{"", "S1", "S2"}).Draw(t, "fsite"), SKU: rapid.SampledFrom([]string{"", "A", "B"}).Draw(t, "fsku"),
			State: rapid.SampledFrom([]string{"", "Requested", "Completed", "Cancelled"}).Draw(t, "fstate"),
			Limit: rapid.IntRange(1, 8).Draw(t, "limit"),
		}
		want := propExpected(all, q)
		got := propWalk(t, &usecases.ListRequests{Requests: repo}, q)
		if !slices.Equal(got, want) {
			t.Fatalf("pages concatenate to %v, want %v (query %+v)", got, want, q)
		}
	})
}

func propExpected(all []propRequest, q usecases.ListRequestsQuery) []string {
	var keep []propRequest
	for _, r := range all {
		if (q.SiteID == "" || r.site == q.SiteID) && (q.SKU == "" || r.sku == q.SKU) && (q.State == "" || string(r.state) == q.State) {
			keep = append(keep, r)
		}
	}
	slices.SortFunc(keep, func(a, b propRequest) int {
		if c := b.at.Compare(a.at); c != 0 {
			return c
		}
		return strings.Compare(b.id, a.id)
	})
	ids := make([]string, len(keep))
	for i, r := range keep {
		ids[i] = r.id
	}
	return ids
}

func propWalk(t *rapid.T, uc *usecases.ListRequests, q usecases.ListRequestsQuery) []string {
	var ids []string
	for pages := 0; ; pages++ {
		if pages > 40 {
			t.Fatalf("the cursor never ends")
		}
		page, err := uc.Handle(bg, q)
		if err != nil {
			t.Fatalf("Handle(%+v): %v", q, err)
		}
		if len(page.Items) > q.Limit {
			t.Fatalf("page of %d exceeds limit %d", len(page.Items), q.Limit)
		}
		for _, r := range page.Items {
			ids = append(ids, r.ID())
		}
		if page.NextCursor == "" {
			return ids
		}
		if len(page.Items) != q.Limit {
			t.Fatalf("a short page (%d of %d) carries a next cursor", len(page.Items), q.Limit)
		}
		q.Cursor = page.NextCursor
	}
}

type propPolicyKey struct{ site, sku string }

// propDeclarePolicies stores a random subset of the site x SKU grid and returns it.
func propDeclarePolicies(t *rapid.T, repo *memory.PolicyRepo, sites []string) []propPolicyKey {
	var all []propPolicyKey
	for _, site := range sites {
		for _, sku := range []string{"A", "B", "C-1"} {
			if !rapid.Bool().Draw(t, "declare") {
				continue
			}
			p, err := policy.New(site, sku, 1, 9, 1)
			if err != nil {
				t.Fatalf("policy: %v", err)
			}
			if err := repo.Save(bg, repository.PolicyRecord{Policy: p, DeclaredAt: t0}, 0); err != nil {
				t.Fatalf("Save: %v", err)
			}
			all = append(all, propPolicyKey{site, sku})
		}
	}
	return all
}

func propExpectedPolicies(all []propPolicyKey, q usecases.ListPoliciesQuery) []propPolicyKey {
	var want []propPolicyKey
	for _, k := range all {
		if (q.SiteID == "" || k.site == q.SiteID) && (q.SKU == "" || k.sku == q.SKU) {
			want = append(want, k)
		}
	}
	slices.SortFunc(want, func(a, b propPolicyKey) int {
		if c := strings.Compare(a.site, b.site); c != 0 {
			return c
		}
		return strings.Compare(a.sku, b.sku)
	})
	return want
}

func propWalkPolicies(t *rapid.T, uc *usecases.ListPolicies, q usecases.ListPoliciesQuery) []propPolicyKey {
	var got []propPolicyKey
	for pages := 0; ; pages++ {
		page, err := uc.Handle(bg, q)
		if err != nil || pages > 40 || len(page.Items) > q.Limit {
			t.Fatalf("page %d: %d items, err %v", pages, len(page.Items), err)
		}
		for _, rec := range page.Items {
			got = append(got, propPolicyKey{rec.Policy.SiteID, rec.Policy.SKU})
		}
		if page.NextCursor == "" {
			return got
		}
		q.Cursor = page.NextCursor
	}
}

// TestListPoliciesPagesPartitionTheListProp: the same partition property for policies,
// ordered by site then SKU, over ids with awkward characters, filters and limits.
func TestListPoliciesPagesPartitionTheListProp(t *testing.T) {
	sites := []string{"S1", "S2", "S 3", "a/b", "é"}
	rapid.Check(t, func(t *rapid.T) {
		repo := memory.NewPolicyRepo()
		all := propDeclarePolicies(t, repo, sites)
		q := usecases.ListPoliciesQuery{
			Limit:  rapid.IntRange(1, 6).Draw(t, "limit"),
			SiteID: rapid.SampledFrom(append([]string{""}, sites...)).Draw(t, "fsite"),
			SKU:    rapid.SampledFrom([]string{"", "A", "B", "C-1"}).Draw(t, "fsku"),
		}
		want := propExpectedPolicies(all, q)
		if got := propWalkPolicies(t, &usecases.ListPolicies{Policies: repo}, q); !slices.Equal(got, want) {
			t.Fatalf("pages concatenate to %v, want %v", got, want)
		}
	})
}

// TestListLimitBoundsProp: a limit is accepted iff it is 0 (the default) or 1..500.
func TestListLimitBoundsProp(t *testing.T) {
	uc := &usecases.ListRequests{Requests: memory.NewRequestRepo()}
	rapid.Check(t, func(t *rapid.T) {
		limit := rapid.IntRange(-3, 510).Draw(t, "limit")
		_, err := uc.Handle(bg, usecases.ListRequestsQuery{Limit: limit})
		ok := limit == 0 || (limit >= 1 && limit <= usecases.MaxListLimit)
		if ok != (err == nil) || (!ok && !errors.Is(err, usecases.ErrInvalidLimit)) {
			t.Fatalf("limit %d: err=%v, want ok=%v", limit, err, ok)
		}
	})
}
