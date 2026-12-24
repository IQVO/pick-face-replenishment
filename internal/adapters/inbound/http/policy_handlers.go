package http

import (
	"net/http"

	"github.com/claudioed/pick-face-replenishment/internal/application/usecases"
	"github.com/claudioed/pick-face-replenishment/internal/domain/policy"
)

// handleListPolicies backs GET /policies.
func (s *Server) handleListPolicies(w http.ResponseWriter, r *http.Request) {
	limit, cursor, err := pagingParams(r, "siteId", "sku")
	if err != nil {
		writeError(w, r, err)
		return
	}
	q := r.URL.Query()
	page, err := s.ListPolicies.Handle(r.Context(), usecases.ListPoliciesQuery{
		Limit: limit, Cursor: cursor, SiteID: q.Get("siteId"), SKU: q.Get("sku"),
	})
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toPolicyPage(page))
}

// handleDeclarePolicy backs PUT /policies/{siteId}/{sku}: 200 with the policy
// and its version as ETag.
func (s *Server) handleDeclarePolicy(w http.ResponseWriter, r *http.Request) {
	site, sku, err := policyKey(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	ifMatch, present, err := parseIfMatch(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	in, err := declareInput(r, site, sku)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if present {
		in.IfMatch = &ifMatch
	}
	rec, err := s.DeclarePolicy.Handle(r.Context(), in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	w.Header().Set("ETag", etag(rec.Policy.Version))
	writeJSON(w, http.StatusOK, toPolicy(rec))
}

// declareInput decodes and checks the PUT body. A MIN_MAX body (the default
// kind) requires minQty and maxQty, multiple optional but at least 1 when
// sent. A DEMAND_COVER body (ADR 0015) carries no bounds or multiple: its
// cover parameters are optional (defaults 3 and 7 days) and must be at least 1
// when sent.
func declareInput(r *http.Request, site, sku string) (usecases.DeclarePolicyInput, error) {
	var body declarePolicyBody
	if err := decodeJSON(r, &body); err != nil {
		return usecases.DeclarePolicyInput{}, err
	}
	in := usecases.DeclarePolicyInput{SiteID: site, SKU: sku, Source: policy.Source(body.Source)}
	if body.Kind == "" || body.Kind == string(policy.KindMinMax) {
		if body.MinQty == nil || body.MaxQty == nil {
			return usecases.DeclarePolicyInput{}, policy.ErrInvalidBounds
		}
		in.MinQty, in.MaxQty = *body.MinQty, *body.MaxQty
		if body.Multiple == nil {
			return in, nil
		}
		if *body.Multiple < 1 {
			return usecases.DeclarePolicyInput{}, policy.ErrInvalidMultiple
		}
		in.Multiple = *body.Multiple
		return in, nil
	}
	if body.Kind != string(policy.KindDemandCover) {
		return usecases.DeclarePolicyInput{}, policy.ErrInvalidKind
	}
	return coverInput(in, body)
}

// coverInput fills a DEMAND_COVER declaration from the body: no bounds or
// multiple, cover parameters optional (each 0 takes its ADR 0015 default)
// but at least 1 when sent.
func coverInput(in usecases.DeclarePolicyInput, body declarePolicyBody) (usecases.DeclarePolicyInput, error) {
	in.Kind = policy.KindDemandCover
	if body.MinQty != nil || body.MaxQty != nil || body.Multiple != nil {
		return usecases.DeclarePolicyInput{}, policy.ErrCoverHasBounds
	}
	if body.TargetDaysOfCover != nil && *body.TargetDaysOfCover < 1 {
		return usecases.DeclarePolicyInput{}, policy.ErrInvalidCoverParams
	}
	if body.DemandWindowDays != nil && *body.DemandWindowDays < 1 {
		return usecases.DeclarePolicyInput{}, policy.ErrInvalidCoverParams
	}
	if body.TargetDaysOfCover != nil {
		in.TargetDaysOfCover = *body.TargetDaysOfCover
	}
	if body.DemandWindowDays != nil {
		in.DemandWindowDays = *body.DemandWindowDays
	}
	return in, nil
}

// handleGetPolicy backs GET /policies/{siteId}/{sku}.
func (s *Server) handleGetPolicy(w http.ResponseWriter, r *http.Request) {
	site, sku, err := policyKey(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	rec, err := s.GetPolicy.Handle(r.Context(), site, sku)
	if err != nil {
		writeError(w, r, err)
		return
	}
	w.Header().Set("ETag", etag(rec.Policy.Version))
	writeJSON(w, http.StatusOK, toPolicy(rec))
}

// handleRemovePolicy backs DELETE /policies/{siteId}/{sku}: 204.
func (s *Server) handleRemovePolicy(w http.ResponseWriter, r *http.Request) {
	site, sku, err := policyKey(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	ifMatch, present, err := parseIfMatch(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !present {
		writeError(w, r, errIfMatchRequired)
		return
	}
	if _, err := s.RemovePolicy.Handle(r.Context(), site, sku, ifMatch); err != nil {
		writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
