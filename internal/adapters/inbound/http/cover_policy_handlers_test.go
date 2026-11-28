package http_test

import (
	"net/http"
	"testing"
)

// TestDeclareDemandCoverPolicy pins the DEMAND_COVER declaration surface of
// ADR 0015: the cover parameters, their defaults, the refusal of bounds and
// the kind switch under If-Match.
func TestDeclareDemandCoverPolicy(t *testing.T) {
	f := newFixture(t)

	created := f.mustCall(t, http.MethodPut, "/policies/SITE-1/SKU-1",
		`{"kind":"DEMAND_COVER"}`, http.StatusOK)
	if created.header.Get("ETag") != `"1"` {
		t.Fatalf("created etag = %q", created.header.Get("ETag"))
	}
	want := map[string]any{
		"kind": "DEMAND_COVER", "targetDaysOfCover": 3.0, "demandWindowDays": 7.0, "version": 1.0,
		"minQty": 0.0, "maxQty": 1.0, "multiple": 1.0,
	}
	for k, v := range want {
		if created.body[k] != v {
			t.Fatalf("created body[%s] = %v, want %v (%s)", k, created.body[k], v, created.raw)
		}
	}

	explicit := f.mustCall(t, http.MethodPut, "/policies/SITE-1/SKU-2",
		`{"kind":"DEMAND_COVER","targetDaysOfCover":5,"demandWindowDays":14}`, http.StatusOK)
	if explicit.body["targetDaysOfCover"] != 5.0 || explicit.body["demandWindowDays"] != 14.0 {
		t.Fatalf("explicit cover parameters: %s", explicit.raw)
	}

	// A redeclaration replaces the rule wholesale: bounds over cover (v2),
	// then cover over bounds (v3).
	if got := f.mustCall(t, http.MethodPut, "/policies/SITE-1/SKU-1",
		`{"minQty":10,"maxQty":60}`, http.StatusOK, "If-Match", `"1"`); got.body["kind"] != nil {
		t.Fatalf("a MIN_MAX redeclaration must drop the kind: %s", got.raw)
	}
	switched := f.mustCall(t, http.MethodPut, "/policies/SITE-1/SKU-1",
		`{"kind":"DEMAND_COVER","targetDaysOfCover":2}`, http.StatusOK, "If-Match", `"2"`)
	if switched.body["kind"] != "DEMAND_COVER" || switched.body["targetDaysOfCover"] != 2.0 ||
		switched.body["version"] != 3.0 || switched.body["demandWindowDays"] != 7.0 {
		t.Fatalf("the kind switch: %s", switched.raw)
	}

	if got := f.events.Declarations(); len(got) != 4 {
		t.Fatalf("declared facts = %d, want 4", len(got))
	}
}

func TestDeclareDemandCoverPolicyRejectsBadBodies(t *testing.T) {
	f := newFixture(t)
	cases := []struct {
		name, body, slug string
	}{
		{"unknown kind", `{"kind":"DEMAND"}`, "invalid-policy"},
		{"bounds typed", `{"kind":"DEMAND_COVER","minQty":1,"maxQty":5}`, "invalid-policy"},
		{"multiple typed", `{"kind":"DEMAND_COVER","multiple":6}`, "invalid-policy"},
		{"zero target", `{"kind":"DEMAND_COVER","targetDaysOfCover":0}`, "invalid-policy"},
		{"negative target", `{"kind":"DEMAND_COVER","targetDaysOfCover":-1}`, "invalid-policy"},
		{"zero window", `{"kind":"DEMAND_COVER","demandWindowDays":0}`, "invalid-policy"},
		{"pack derived", `{"kind":"DEMAND_COVER","source":"PACK_DERIVED"}`, "invalid-policy"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := f.call(t, http.MethodPut, "/policies/SITE-1/SKU-1", tc.body)
			expectProblem(t, r, http.StatusBadRequest, tc.slug)
		})
	}
}

// A MIN_MAX declaration over a fresh key with explicit kind stays MIN_MAX.
func TestDeclareMinMaxKindExplicitly(t *testing.T) {
	f := newFixture(t)
	created := f.mustCall(t, http.MethodPut, "/policies/SITE-1/SKU-1",
		`{"kind":"MIN_MAX","minQty":10,"maxQty":60}`, http.StatusOK)
	if created.body["kind"] != nil || created.body["minQty"] != 10.0 {
		t.Fatalf("an explicit MIN_MAX declaration: %s", created.raw)
	}
}
