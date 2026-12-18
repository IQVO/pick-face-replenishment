package a2a

import (
	"context"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
)

// FuzzAnswerNeverPanicsAndAlwaysAnswers: any text in the first message part gets a
// structured answer (a Data part with the envelope and a Text summary), never a panic. The
// envelope carries exactly one of data or problem, a problem is a 4xx of this context's
// problem catalogue (the seeded in-memory read side cannot fail, so 500 is a bug), and a
// result exists only for a skill this agent offers.
func FuzzAnswerNeverPanicsAndAlwaysAnswers(f *testing.F) {
	for _, s := range []string{
		``, `{}`, `not json`, `{"skill":"pick_face_status","arguments":{"siteId":"SITE-1"}}`,
		`{"skill":"pick_face_status","arguments":{"siteId":"SITE-1","status":"BELOW_MIN","limit":1}}`,
		`{"skill":"pick_face_status","arguments":{"siteId":"SITE-1","limit":-1}}`,
		`{"skill":"pick_face_status","arguments":{"siteId":"SITE-1","cursor":"!!"}}`,
		`{"skill":"replenishment_lookup","arguments":{"requestId":"repl-test-001"}}`,
		`{"skill":"replenishment_lookup","arguments":{"requestId":""}}`,
		`{"skill":"replenishment_lookup","arguments":{"requestId":"repl-x","limit":3}}`,
		`{"skill":"replenishment_lookup","arguments":{"state":"Requested","siteId":"SITE-1","sku":"SKU-1"}}`,
		`{"skill":"replenishment_lookup","arguments":{"state":"bogus"}}`,
		`{"skill":"declare_policy","arguments":{}}`, `{"skill":"pick_face_status"}}`, `{"skill":"x","extra":1}`,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		h := newHarness(t)
		h.seed(t)
		ec := &a2asrv.ExecutorContext{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(text))}
		ev := answer(context.Background(), h.deps, ec)
		msg, ok := ev.(*a2a.Message)
		if !ok || len(msg.Parts) != 2 {
			t.Fatalf("answer = %T, want a message with a data and a text part", ev)
		}
		env, ok := msg.Parts[0].Content.(a2a.Data).Value.(envelope)
		if !ok {
			t.Fatalf("first part is %T, want the envelope", msg.Parts[0].Content.(a2a.Data).Value)
		}
		hasData := env.Data.PickFaceStatus != nil || env.Data.Replenishment != nil || env.Data.Replenishments != nil
		if hasData == (env.Problem != nil) {
			t.Fatalf("envelope must hold exactly one of data or problem: %+v", env)
		}
		if env.Problem != nil {
			if (env.Problem.Status != 400 && env.Problem.Status != 404) || !strings.HasPrefix(env.Problem.Type, problemTypeBase) {
				t.Fatalf("problem %+v for %q is not a catalogue 4xx", env.Problem, text)
			}
			return
		}
		if env.Skill != skillPickFaceStatus && env.Skill != skillReplenishmentLookup {
			t.Fatalf("a result for the skill %q this agent does not offer", env.Skill)
		}
	})
}
