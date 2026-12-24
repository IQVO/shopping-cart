package a2a

import (
	"context"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
)

// FuzzSkillArguments feeds ANY bytes as the raw `arguments` of every advertised skill, over the
// seeded read-only fixture. Never a panic; the answer is exactly one of a result or a problem; a
// problem is a client class (400/404/422), never the 500 reserved for a failing store; a result
// carries a summary.
func FuzzSkillArguments(f *testing.F) {
	for _, s := range []string{
		``, `{}`, `null`, `[]`, `{"cartId":"cart-1"}`, `{"cartId":"a\u0000b"}`, `{"cartId":" "}`,
		`{"shopperId":"shopper-1"}`, `{"shopperId":"shopper-1","state":"OPEN"}`, `{"shopperId":"shopper-1","state":"X"}`,
		`{"shopperId":"s","stat":"OPEN"}`, `{"shopperId":"s"} {}`, `{"shopperId":"s"}}`,
	} {
		f.Add(uint8(0), []byte(s))
		f.Add(uint8(1), []byte(s))
	}
	f.Fuzz(func(t *testing.T, skillIdx uint8, raw []byte) {
		fx := newFixture(t)
		skills := []string{skillGetCart, skillListShopperCarts}
		skill := skills[int(skillIdx)%len(skills)]
		res, prob := skillTable[skill](context.Background(), fx.deps(), raw)
		if prob != nil {
			if prob.Status != 400 && prob.Status != 404 && prob.Status != 422 {
				t.Fatalf("%s %q: problem status %d (%s), want a client class", skill, raw, prob.Status, prob.Detail)
			}
			if prob.Type == "" || prob.Title == "" {
				t.Fatalf("%s %q: problem without type/title: %+v", skill, raw, prob)
			}
			return
		}
		if res.summary == "" || (res.data.Cart == nil) == (res.data.Carts == nil) {
			t.Fatalf("%s %q: a result must carry a summary and exactly one of cart/carts: %+v", skill, raw, res)
		}
	})
}

// FuzzParseSkillRequestText: any text in the first part is either a request naming a skill or a
// 400 malformed-request problem; never a panic and never both.
func FuzzParseSkillRequestText(f *testing.F) {
	for _, s := range []string{``, `{}`, `{"skill":"get_cart"}`, `{"skill":"get_cart","arguments":{"cartId":"c"}}`, `{"skill":""}`, `{"skill":"x","extra":1}`, `{"skill":"x"}}`, `not json`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		ec := &a2asrv.ExecutorContext{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(text))}
		req, prob := parseSkillRequest(ec)
		switch {
		case prob != nil && req.Skill != "":
			t.Fatalf("%q: both a request %+v and a problem %+v", text, req, prob)
		case prob != nil && prob.Status != 400:
			t.Fatalf("%q: problem status %d, want 400", text, prob.Status)
		case prob == nil && req.Skill == "":
			t.Fatalf("%q: accepted a request without a skill", text)
		}
	})
}
