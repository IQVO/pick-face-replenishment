package http_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"

	inboundhttp "github.com/claudioed/pick-face-replenishment/internal/adapters/inbound/http"
	"github.com/claudioed/pick-face-replenishment/internal/adapters/outbound/memory"
	"github.com/claudioed/pick-face-replenishment/internal/application/repository"
	"github.com/claudioed/pick-face-replenishment/internal/application/usecases"
)

// The model-based test of the Idempotency-Key contract of the three POSTs (fleet standard
// section 2.8: the key guard lives in this adapter, not in a use case). The real router,
// middleware, use cases and in-memory adapters run behind httptest.NewRecorder; the model
// is the key table (key -> fingerprint and stored answer). Rules checked after every step:
//
//   - a key with a stored answer and the same method, path and body replays it byte for
//     byte with Idempotency-Replayed: true, runs nothing and writes no event;
//   - the same key with another request is 409 idempotency-key-reused, runs nothing;
//   - a new key runs the request; a 2xx answer or a FINAL-class refusal is stored, any other
//     refusal is not (the key stays free and the same request executes again);
//   - a refused request writes no event; an accepted one writes exactly its events.
//
// The domain outcomes themselves are modelled in usecases/service_model_prop_test.go.

type idmAnswer struct {
	fp     string
	status int
	raw    string
	loc    string
}

type idmCall struct{ method, path, body string }

type idmHarness struct {
	cov     *idmCoverage
	router  http.Handler
	store   *memory.IdempotencyStore
	log     *memory.EventLog
	read    *memory.ReadModel
	keys    map[string]idmAnswer
	last    *idmCall
	lastKey string
	ids     []string
	n       int
	version int64
	classes map[string]string
}

// idmCoverage counts outcomes for the coverage twin; nil counts nothing.
type idmCoverage struct{ seen map[string]int }

func (c *idmCoverage) ran(label string) {
	if c != nil {
		c.seen[label]++
	}
}

func newIdmHarness(t *rapid.T, cov *idmCoverage) *idmHarness {
	policies, reqs, read := memory.NewPolicyRepo(), memory.NewRequestRepo(), memory.NewReadModel()
	log, processed, store := memory.NewEventLog(), memory.NewProcessedEventRepo(), memory.NewIdempotencyStore()
	uow := memory.NewUnitOfWork(policies, reqs, read, log, processed)
	eval := usecases.Evaluator{Policies: policies, Requests: reqs, Read: read, Events: log, Clock: fixedClock{}, IDs: &seqIDs{}, Zones: usecases.DefaultZoneConfig()}
	s := &inboundhttp.Server{
		DeclarePolicy: &usecases.DeclarePolicy{Policies: policies, Events: log, UoW: uow, Clock: fixedClock{}},
		RemovePolicy:  &usecases.RemovePolicy{Policies: policies, Requests: reqs, Events: log, UoW: uow, Clock: fixedClock{}},
		GetPolicy:     &usecases.GetPolicy{Policies: policies}, ListPolicies: &usecases.ListPolicies{Policies: policies},
		ListPickFaces: &usecases.ListPickFaces{Eval: eval}, RaiseManual: &usecases.RaiseManualRequest{Eval: eval, UoW: uow},
		CancelRequest: &usecases.CancelRequest{Requests: reqs, Events: log, UoW: uow, Clock: fixedClock{}},
		GetRequest:    &usecases.GetRequest{Requests: reqs}, ListRequests: &usecases.ListRequests{Requests: reqs},
		EvaluateSite: &usecases.EvaluateSite{Eval: eval, UoW: uow},
	}
	s.Idempotency = inboundhttp.NewIdempotency(store, uow, fixedClock{}).Middleware
	h := &idmHarness{cov: cov, router: inboundhttp.NewRouter(s), store: store, log: log, read: read, keys: map[string]idmAnswer{}, classes: map[string]string{}}
	for _, e := range inboundhttp.ReplayCatalogue() {
		h.classes[fmt.Sprintf("%s/%d", e.Slug, e.Status)] = e.Class
	}
	h.seed(t)
	return h
}

func (h *idmHarness) seed(t *rapid.T) {
	ctx := context.Background()
	for _, err := range []error{
		h.read.SaveZone(ctx, repository.Zone{ID: "z-fwd", SiteCode: "SITE-1", ZoneCode: "FWD"}),
		h.read.SaveZone(ctx, repository.Zone{ID: "z-rsv", SiteCode: "SITE-1", ZoneCode: "RSV"}),
		h.read.SaveLocation(ctx, repository.Location{Code: "FWD-1", ZoneID: "z-fwd"}),
		h.read.SaveLocation(ctx, repository.Location{Code: "RSV-1", ZoneID: "z-rsv"}),
		h.read.ReplaceAssignments(ctx, "SITE-1", repository.MapStamp{PlanID: "plan-1", ApprovedAt: now},
			[]repository.Assignment{{SiteID: "SITE-1", SKU: "SKU-1", Bin: "FWD-1"}}),
	} {
		if err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	h.level(t, "FWD-1", rapid.Int64Range(0, 30).Draw(t, "fwd0"))
	h.level(t, "RSV-1", rapid.SampledFrom([]int64{0, 100}).Draw(t, "rsv0"))
	if rec := h.serve(http.MethodPut, "/policies/SITE-1/SKU-1", `{"minQty":10,"maxQty":60,"multiple":6}`, ""); rec.Code != http.StatusOK {
		t.Fatalf("declare: %d %s", rec.Code, rec.Body.String())
	}
}

func (h *idmHarness) level(t *rapid.T, bin string, onHand int64) {
	h.version++
	if _, err := h.read.ApplyBinLevel(context.Background(), repository.BinLevel{SiteCode: "SITE-1", Bin: bin, SKU: "SKU-1", OnHand: onHand, Version: h.version}); err != nil {
		t.Fatalf("level: %v", err)
	}
}

func (h *idmHarness) serve(method, path, body, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set(key1, key)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

// drawCall draws one of the three POSTs with bodies and ids that reach success, FINAL
// refusals (malformed body, bad id, unknown request) and RETRYABLE ones (already open,
// nothing to replenish, no source).
func (h *idmHarness) drawCall(t *rapid.T) idmCall {
	switch rapid.IntRange(0, 2).Draw(t, "route") {
	case 0:
		body := rapid.SampledFrom([]string{
			`{"siteId":"SITE-1","sku":"SKU-1"}`, `{"siteId":"SITE-1","sku":"SKU-1","quantity":6}`,
			`{"siteId":"SITE-1","sku":"SKU-1","quantity":0}`, `{"siteId":"SITE-1","sku":"SKU-1","quantity":600}`,
			`{"siteId":"SITE-1","sku":"SKU-9"}`, `{"siteId":"SITE-1"`,
		}).Draw(t, "raiseBody")
		return idmCall{http.MethodPost, "/replenishments", body}
	case 1:
		ids := append([]string{"repl-test-999", "x"}, h.ids...)
		return idmCall{http.MethodPost, "/replenishments/" + rapid.SampledFrom(ids).Draw(t, "cancelID") + "/cancellations", ""}
	}
	return idmCall{http.MethodPost, "/sites/" + rapid.SampledFrom([]string{"SITE-1", "SITE-1", "SITE-2"}).Draw(t, "evalSite") + "/evaluations", ""}
}

func (c idmCall) fingerprint() string { return c.method + " " + c.path + "\n" + c.body }

// send runs one POST under key and checks it against the key table.
func (h *idmHarness) send(t *rapid.T, c idmCall, key string) {
	before := len(h.log.Names())
	rec := h.serve(c.method, c.path, c.body, key)
	h.last, h.lastKey = &c, key
	if ans, stored := h.keys[key]; stored {
		h.answerStored(t, c, ans, rec, before)
		return
	}
	h.answerFresh(t, c, key, rec, before)
}

func (h *idmHarness) answerStored(t *rapid.T, c idmCall, ans idmAnswer, rec *httptest.ResponseRecorder, before int) {
	if got := len(h.log.Names()); got != before {
		t.Fatalf("%s %s under a used key wrote %d events", c.method, c.path, got-before)
	}
	if ans.fp != c.fingerprint() {
		if rec.Code != http.StatusConflict || !strings.HasSuffix(problemType(rec), "/idempotency-key-reused") {
			t.Fatalf("reused key with another request = %d %s, want 409 idempotency-key-reused", rec.Code, rec.Body.String())
		}
		h.cov.ran("reused")
		return
	}
	if rec.Code != ans.status || rec.Body.String() != ans.raw || rec.Header().Get(replayedHeader) != "true" || rec.Header().Get("Location") != ans.loc {
		t.Fatalf("replay = %d %q %v, want stored %d %q (Location %q) with %s: true", rec.Code, rec.Body.String(), rec.Header(), ans.status, ans.raw, ans.loc, replayedHeader)
	}
	h.cov.ran(fmt.Sprintf("replay:%d", ans.status/100))
}

func problemType(rec *httptest.ResponseRecorder) string {
	var p struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	return p.Type
}

func (h *idmHarness) answerFresh(t *rapid.T, c idmCall, key string, rec *httptest.ResponseRecorder, before int) {
	if _, replayed := rec.Header()[replayedHeader]; replayed {
		t.Fatalf("a first execution carries %s", replayedHeader)
	}
	ok := rec.Code >= 200 && rec.Code < 300
	slug := problemType(rec)
	slug = slug[strings.LastIndex(slug, "/")+1:]
	final := !ok && h.classes[fmt.Sprintf("%s/%d", slug, rec.Code)] == "FINAL"
	h.checkEvents(t, c, rec, before, ok)
	_, found, err := h.store.Lookup(context.Background(), key)
	if err != nil || found != (ok || final) {
		t.Fatalf("%s %s = %d %s: key stored=%v (%v), want %v (2xx or FINAL)", c.method, c.path, rec.Code, slug, found, err, ok || final)
	}
	switch {
	case ok:
		h.cov.ran("fresh:2xx")
	case final:
		h.cov.ran("fresh:final")
	default:
		h.cov.ran("fresh:unstored")
	}
	if found {
		h.keys[key] = idmAnswer{fp: c.fingerprint(), status: rec.Code, raw: rec.Body.String(), loc: rec.Header().Get("Location")}
	}
}

// checkEvents: a refusal writes nothing; a raise writes one ReplenishmentRequested, a
// cancellation one ReplenishmentCancelled, a sweep one ReplenishmentRequested per raise.
func (h *idmHarness) checkEvents(t *rapid.T, c idmCall, rec *httptest.ResponseRecorder, before int, ok bool) {
	fresh := h.log.Names()[before:]
	var want []string
	var body struct {
		ID     string `json:"requestId"`
		Raised int    `json:"raised"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	switch {
	case !ok:
	case strings.HasSuffix(c.path, "/cancellations"):
		want = []string{"ReplenishmentCancelled"}
		h.cov.ran("ok:cancel")
	case strings.HasSuffix(c.path, "/evaluations"):
		for range body.Raised {
			want = append(want, "ReplenishmentRequested")
		}
		if body.Raised > 0 {
			h.cov.ran("ok:sweep:raised")
		}
	default:
		want = []string{"ReplenishmentRequested"}
		if body.ID == "" {
			t.Fatalf("201 without a requestId: %s", rec.Body.String())
		}
		h.ids = append(h.ids, body.ID)
		h.cov.ran("ok:raise")
	}
	if !slices.Equal(fresh, want) {
		t.Fatalf("%s %s = %d wrote %v, want %v", c.method, c.path, rec.Code, fresh, want)
	}
}

func (h *idmHarness) fresh(t *rapid.T) {
	h.n++
	h.send(t, h.drawCall(t), fmt.Sprintf("k-%d", h.n))
}

// retry re-sends the previous request with the same key and body: a stored answer
// replays, an unstored refusal executes again.
func (h *idmHarness) retry(t *rapid.T) {
	if h.last == nil {
		return
	}
	if _, stored := h.keys[h.lastKey]; !stored {
		h.cov.ran("retry:reexec")
	}
	h.send(t, *h.last, h.lastKey)
}

// reuse sends another request under a key that holds a stored answer.
func (h *idmHarness) reuse(t *rapid.T) {
	if len(h.keys) == 0 {
		return
	}
	used := make([]string, 0, len(h.keys))
	for k := range h.keys {
		used = append(used, k)
	}
	slices.Sort(used)
	h.send(t, h.drawCall(t), rapid.SampledFrom(used).Draw(t, "usedKey"))
}

// restock moves the pick face and the reserve so the same request can change outcome.
func (h *idmHarness) restock(t *rapid.T) {
	h.level(t, rapid.SampledFrom([]string{"FWD-1", "RSV-1"}).Draw(t, "bin"), rapid.SampledFrom([]int64{0, 5, 100}).Draw(t, "onHand"))
}

// check is the invariant: every key the model holds is stored with the same answer kind.
func (h *idmHarness) check(t *rapid.T) {
	for k := range h.keys {
		if _, found, err := h.store.Lookup(context.Background(), k); err != nil || !found {
			t.Fatalf("key %s lost its stored answer (%v)", k, err)
		}
	}
}

func runIdempotencyModel(t *testing.T, cov *idmCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		h := newIdmHarness(t, cov)
		t.Repeat(map[string]func(*rapid.T){
			"fresh": h.fresh, "retry": h.retry, "reuse": h.reuse, "restock": h.restock, "": h.check,
		})
	})
}

// TestIdempotencyKeyModelProp: for any sequence of the three POSTs under new, retried and
// reused keys, with the pick face and reserve moving in between, the router keeps the key
// table of the model: replays are byte-identical and run nothing, a reused key is 409,
// only 2xx and FINAL refusals are stored, a refusal writes no event.
func TestIdempotencyKeyModelProp(t *testing.T) { runIdempotencyModel(t, nil) }

// TestIdempotencyKeyModelPropCoverage: at the default 100 checks every outcome happens.
func TestIdempotencyKeyModelPropCoverage(t *testing.T) {
	cov := &idmCoverage{seen: map[string]int{}}
	runIdempotencyModel(t, cov)
	var missing []string
	for _, l := range []string{"fresh:2xx", "fresh:final", "fresh:unstored", "replay:2", "replay:4", "reused", "retry:reexec", "ok:raise", "ok:cancel", "ok:sweep:raised"} {
		if cov.seen[l] == 0 {
			missing = append(missing, l)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("generator never reached %v (%v)", missing, cov.seen)
	}
}
