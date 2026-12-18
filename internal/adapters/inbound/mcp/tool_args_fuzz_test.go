package mcp

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/claudioed/pick-face-replenishment/internal/adapters/outbound/memory"
	"github.com/claudioed/pick-face-replenishment/internal/application/usecases"
)

func fuzzDeps() Deps {
	policies, reqs, read := memory.NewPolicyRepo(), memory.NewRequestRepo(), memory.NewReadModel()
	readEval := usecases.Evaluator{Policies: policies, Requests: reqs, Read: read, Zones: usecases.DefaultZoneConfig()}
	return Deps{
		ListPolicies:  &usecases.ListPolicies{Policies: policies},
		GetPolicy:     &usecases.GetPolicy{Policies: policies},
		ListPickFaces: &usecases.ListPickFaces{Eval: readEval},
		ListRequests:  &usecases.ListRequests{Requests: reqs},
		GetRequest:    &usecases.GetRequest{Requests: reqs},
	}
}

// FuzzToolHandlersClassifyEveryArgument: any argument values reach one of two outcomes
// for each of the five read tools: an answer, or a tool error with a catalogue slug. A
// malformed argument is never "internal-error" (the in-memory read side cannot fail)
// and never a panic.
func FuzzToolHandlersClassifyEveryArgument(f *testing.F) {
	f.Add("SITE-1", "SKU-1", "repl-1", "BELOW_MIN", "Requested", "", 10)
	f.Add("", "", "", "", "", "", 0)
	f.Add(" ", "\u0085", "repl-a b", "x", "y", "!!", -1)
	f.Add("S", "K", "repl-ok", "OK", "Cancelled", usecases.EncodeCursor("a\x00b"), 501)
	f.Fuzz(func(t *testing.T, site, sku, id, status, state, cursor string, limit int) {
		d, ctx := fuzzDeps(), context.Background()
		_, e1 := d.listPolicies(ctx, listPoliciesInput{Limit: limit, Cursor: cursor, SiteID: site, SKU: sku})
		_, e2 := d.getPolicy(ctx, getPolicyInput{SiteID: site, SKU: sku})
		_, e3 := d.listPickFaces(ctx, listPickFacesInput{SiteID: site, Status: status, Limit: limit, Cursor: cursor})
		_, e4 := d.listReplenishments(ctx, listReplenishmentsInput{Limit: limit, Cursor: cursor, SiteID: site, SKU: sku, State: state})
		_, e5 := d.getReplenishment(ctx, getReplenishmentInput{RequestID: id})
		for i, err := range []error{e1, e2, e3, e4, e5} {
			if err == nil {
				continue
			}
			slug, _, _ := strings.Cut(err.Error(), ":")
			if !slices.ContainsFunc(errorCatalogue, func(c struct {
				target error
				slug   string
			}) bool {
				return c.slug == slug
			}) {
				t.Fatalf("tool %d failed with %q: not a catalogue slug (internal-error means an unclassified failure)", i, err)
			}
		}
	})
}
