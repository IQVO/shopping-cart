package cart_test

import (
	"fmt"
	"sort"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/shopping-cart/internal/domain/cart"
)

// advance runs the next legal command of the happy path through the same checked operations as the
// random actions (same predictions, same postconditions): a closed cart is replaced by a fresh one,
// then lines, a destination, a quote, the selections and finally a requote of the same groups or a
// terminal command. Uniform random commands alone leave a cart closed or unquoted most of the time,
// so the deep states (every group selected, an expired selection, a requote keeping line numbers)
// would be rare at rapid's default 100 checks.
func (h *propHarness) advance(t *rapid.T) {
	h.tick()
	m := &h.m
	switch {
	case m.state != cart.StateOpen:
		h.fresh()
	case len(m.lines) == 0 || len(m.lines) < 3 && rapid.Bool().Draw(t, "more"):
		item := rapid.SampledFrom(propItems).Draw(t, "item")
		h.addOp(item, rapid.IntRange(1, 3).Draw(t, "qty"), true)
	case m.dest == "":
		h.setDestOp(rapid.SampledFrom(propPrefix[:6]).Draw(t, "prefix"))
	case m.quote == nil || len(m.quote.Groups) == 0:
		// One time in three the quote breaks exactly one rule, so every refusal kind of a quote
		// is drawn often on a cart that has the lines and the destination to get that far.
		q, broken := h.happyQuote(t), false
		if rapid.IntRange(0, 2).Draw(t, "happyFault") == 0 {
			broken = breakQuote(&q, rapid.IntRange(0, propQuoteFaults+propOfferFaults-1).Draw(t, "happyKind"), len(m.lines))
		}
		h.quoteOp(q, broken)
	default:
		h.advanceQuoted(t)
	}
}

// advanceQuoted selects an unselected group, or (all selected) requotes the same groups, reselects,
// or ends the cart.
func (h *propHarness) advanceQuoted(t *rapid.T) {
	if len(h.m.sel) > 0 && rapid.Bool().Draw(t, "boundary") {
		h.toExpiry(t) // the clock lands exactly on (or just before) a selected offer's expiry
		return
	}
	for _, g := range h.m.quote.Groups {
		if _, ok := h.m.sel[g.GroupNo]; !ok && len(g.Offers) > 0 {
			h.selectOp(propChoice{g.GroupNo, rapid.SampledFrom(g.Offers).Draw(t, "pick").OfferID})
			return
		}
	}
	switch rapid.IntRange(0, 6).Draw(t, "next") {
	case 0, 1: // a checkout requote of the same groups (they keep their line numbers)
		var offers []cart.QuotedOffer
		for i, g := range h.m.quote.Groups {
			offers = append(offers, h.genOffer(t, g.GroupNo, fmt.Sprintf("r%d", i+1)))
		}
		h.requoteOp(offers, false)
	case 2: // a requote of one new group: it has no predecessor, so it spans every line
		h.requoteOp([]cart.QuotedOffer{h.genOffer(t, 3, "r9")}, false)
	case 3:
		h.checkoutOp(rapid.SampledFrom([]string{"sess-1", "S"}).Draw(t, "session"))
	case 4:
		h.quoteOp(h.happyQuote(t), false)
	case 5: // the clock lands exactly on (or just before) a selected offer's expiry
		h.toExpiry(t)
	default:
		h.tick()
	}
}

// toExpiry moves the clock forward to exactly the expiry of a selected offer, or one nanosecond
// before it, so readiness is checked on the boundary.
func (h *propHarness) toExpiry(t *rapid.T) {
	var at []time.Time
	for g, id := range h.m.sel {
		if o, ok := h.m.offer(g, id); ok {
			at = append(at, o.ExpiresAt, o.ExpiresAt, o.ExpiresAt.Add(-time.Nanosecond))
		}
	}
	sort.Slice(at, func(i, j int) bool { return at[i].Before(at[j]) })
	if len(at) == 0 {
		return
	}
	if target := rapid.SampledFrom(at).Draw(t, "expiry"); target.After(h.now) {
		h.now = target.In(h.now.Location())
		h.cov.hit("expiry:boundary")
	}
}

// happyQuote is a valid quote of one or two groups, each with at least one offer, splitting the
// lines between them.
func (h *propHarness) happyQuote(t *rapid.T) cart.DeliveryQuote {
	k := rapid.IntRange(1, 2).Draw(t, "happyGroups")
	q := cart.DeliveryQuote{QuotedAt: h.now}
	for g := 1; g <= k; g++ {
		qg := cart.QuoteGroup{GroupNo: g}
		for n := range rapid.IntRange(1, 2).Draw(t, "happyOffers") {
			qg.Offers = append(qg.Offers, h.genOffer(t, g, fmt.Sprintf("o%d-%d", g, n)))
		}
		q.Groups = append(q.Groups, qg)
	}
	for ln := 1; ln <= len(h.m.lines); ln++ {
		g := (ln-1)%k + 1
		q.Groups[g-1].LineNos = append(q.Groups[g-1].LineNos, ln)
	}
	return q
}
