package cart_test

import (
	"fmt"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/shopping-cart/internal/domain/cart"
)

// Generators and single-fault corruptions of the cart model test. Every corruption breaks exactly
// one documented rule of a quote or an offer, so the model can predict a shared.ErrValidation.

var (
	propItems  = []string{"item-a", "item-b", "item-c", "item-d", "item-e"}
	propTiers  = []cart.Tier{cart.TierSameDay, cart.TierNextDay, cart.TierTwoDay, cart.TierStandard, cart.TierConsolidated}
	propBands  = []cart.CapacityBand{"", cart.BandAmple, cart.BandTight, cart.BandScarce}
	propZone   = time.FixedZone("BRT", -3*60*60)
	propPrefix = []string{
		"787", "A", "0123456789", "09AZaz", "ZZZ", "z", // accepted: 1..10 letters or digits, range ends included
		"", "01234567890", "ab cd", "x-1", "é", "/", ":", "@", "[", "`", "{", // refused
	}
)

// propUTC is the model's rule for every stored instant: UTC, truncated to the microsecond.
func propUTC(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC().Truncate(time.Microsecond)
}

// propQty draws a quantity: a boundary, any value in -1..100, or the complement that brings an
// existing line exactly to MaxQuantity or one past it (the merge bound).
func propQty(t *rapid.T, existing int) int {
	switch rapid.IntRange(0, 3).Draw(t, "qtyKind") {
	case 0:
		return rapid.SampledFrom([]int{-1, 0, 1, 2, 98, 99, 100}).Draw(t, "qtyEdge")
	case 1, 2:
		if existing > 0 {
			return cart.MaxQuantity - existing + rapid.IntRange(0, 1).Draw(t, "qtyPast")
		}
	}
	return rapid.IntRange(-1, 100).Draw(t, "qty")
}

func (h *propHarness) genOffer(t *rapid.T, group int, id string) cart.QuotedOffer {
	tier := rapid.SampledFrom(propTiers).Draw(t, "tier")
	o := cart.QuotedOffer{
		OfferID: id, GroupNo: group, Tier: tier, DeliverByEarliest: "2026-10-27",
		DeliverByLatest: rapid.SampledFrom([]string{"2026-10-27", "2026-10-28"}).Draw(t, "latest"),
		ExpiresAt:       h.now.Add(time.Duration(rapid.SampledFrom([]int{-5, 0, 5, 60, 600}).Draw(t, "expiry")) * time.Minute),
		CapacityBand:    rapid.SampledFrom(propBands).Draw(t, "band"),
	}
	if tier == cart.TierConsolidated && rapid.Bool().Draw(t, "flagged") {
		eligible := rapid.Bool().Draw(t, "eligible")
		o.ConsolidationEligible = &eligible
	}
	return o
}

func (h *propHarness) genQuote(t *rapid.T) cart.DeliveryQuote {
	k := rapid.IntRange(0, 3).Draw(t, "groups")
	q := cart.DeliveryQuote{QuotedAt: h.now}
	for g := 1; g <= k; g++ {
		qg := cart.QuoteGroup{GroupNo: g}
		for n := range rapid.IntRange(0, 2).Draw(t, "offers") {
			qg.Offers = append(qg.Offers, h.genOffer(t, g, fmt.Sprintf("o%d-%d", g, n)))
		}
		q.Groups = append(q.Groups, qg)
	}
	if k > 0 {
		for ln := 1; ln <= len(h.m.lines); ln++ {
			if g := rapid.IntRange(0, k).Draw(t, "lineGroup"); g > 0 {
				q.Groups[g-1].LineNos = append(q.Groups[g-1].LineNos, ln)
			}
		}
	}
	if rapid.Bool().Draw(t, "unavailable") {
		q.Unavailable = []cart.TierUnavailable{{Tier: cart.TierSameDay, Constraint: "PAST_ORDER_DEADLINE", GroupNo: rapid.IntRange(-1, k).Draw(t, "uGroup")}}
	}
	return q
}

// propOfferFaults is the number of offer corruptions breakOffer knows.
const propOfferFaults = 9

// breakOffer breaks one rule of an offer.
func breakOffer(o *cart.QuotedOffer, kind int) {
	switch kind {
	case 0:
		o.Tier = "WARP"
	case 1:
		o.OfferID = "bad id"
	case 2:
		o.GroupNo = 0
	case 3: // the eligibility flag belongs to the CONSOLIDATED tier only
		f := true
		o.Tier, o.ConsolidationEligible = cart.TierStandard, &f
	case 4:
		o.CapacityBand = "HUGE"
	case 5:
		o.DeliverByEarliest = "2026-13-01"
	case 6:
		o.DeliverByLatest = "2026-10-26"
	case 7:
		o.DeliverByLatest = "soon"
	default:
		o.ExpiresAt = time.Time{}
	}
}

// propQuoteFaults is the number of quote-level corruptions breakQuote knows (offer faults follow).
const propQuoteFaults = 11

// breakQuote corrupts a generated quote in one way; it reports whether the corruption applied
// (some need a group, a line, two groups or two offers).
func breakQuote(q *cart.DeliveryQuote, kind, lines int) bool {
	var offers []*cart.QuotedOffer
	for gi := range q.Groups {
		for oi := range q.Groups[gi].Offers {
			offers = append(offers, &q.Groups[gi].Offers[oi])
		}
	}
	switch {
	case kind >= propQuoteFaults && len(offers) > 0:
		breakOffer(offers[0], kind-propQuoteFaults)
		return true
	case kind < 5:
		return breakQuoteGroups(q, kind, lines)
	}
	return breakQuoteRest(q, kind, offers)
}

// breakQuoteGroups breaks a rule on group and line numbers (kinds 0..4).
func breakQuoteGroups(q *cart.DeliveryQuote, kind, lines int) bool {
	groups := len(q.Groups)
	switch {
	case kind == 0 && groups > 0: // a repeated group number
		q.Groups = append(q.Groups, cart.QuoteGroup{GroupNo: q.Groups[0].GroupNo})
	case kind == 1 && groups > 0: // a line number past the last line
		q.Groups[0].LineNos = append(q.Groups[0].LineNos, lines+1)
	case kind == 2 && groups > 0: // line number 0
		q.Groups[0].LineNos = append(q.Groups[0].LineNos, 0)
	case kind == 3 && groups > 1 && lines > 0: // one line in two groups
		q.Groups[0].LineNos = []int{1}
		q.Groups[1].LineNos = []int{1}
	case kind == 4 && groups > 0: // group number 0
		q.Groups[0].GroupNo = 0
	default:
		return false
	}
	return true
}

// breakQuoteRest breaks a rule on the instant, the unavailable tiers or the offer ids (kinds 5..10).
func breakQuoteRest(q *cart.DeliveryQuote, kind int, offers []*cart.QuotedOffer) bool {
	switch {
	case kind == 5: // no quote instant
		q.QuotedAt = time.Time{}
	case kind == 6: // an unavailable tier without a constraint
		q.Unavailable = append(q.Unavailable, cart.TierUnavailable{Tier: cart.TierSameDay})
	case kind == 7: // an unknown unavailable tier
		q.Unavailable = append(q.Unavailable, cart.TierUnavailable{Tier: "WARP", Constraint: "X"})
	case kind == 8: // an unavailable tier of a negative group
		q.Unavailable = append(q.Unavailable, cart.TierUnavailable{Tier: cart.TierSameDay, Constraint: "X", GroupNo: -1})
	case kind == 9 && len(offers) > 1: // a repeated offer id
		offers[1].OfferID = offers[0].OfferID
	case kind == 10 && len(q.Groups) > 1 && len(q.Groups[0].Offers) > 0: // an offer filed under another group
		q.Groups[1].Offers = append(q.Groups[1].Offers, q.Groups[0].Offers[0])
		q.Groups[1].Offers[len(q.Groups[1].Offers)-1].OfferID = "moved"
	default:
		return false
	}
	return true
}

// propCopyQuote deep-copies a quote, mapping every instant through at. Empty slices become nil,
// which is how the aggregate hands a quote back.
func propCopyQuote(q *cart.DeliveryQuote, at func(time.Time) time.Time) *cart.DeliveryQuote {
	if q == nil {
		return nil
	}
	out := &cart.DeliveryQuote{QuotedAt: at(q.QuotedAt)}
	if len(q.Unavailable) > 0 {
		out.Unavailable = append(out.Unavailable, q.Unavailable...)
	}
	for _, g := range q.Groups {
		ng := cart.QuoteGroup{GroupNo: g.GroupNo}
		if len(g.LineNos) > 0 {
			ng.LineNos = append(ng.LineNos, g.LineNos...)
		}
		for _, o := range g.Offers {
			ng.Offers = append(ng.Offers, propCopyOffer(o, at))
		}
		out.Groups = append(out.Groups, ng)
	}
	return out
}

func propCopyOffer(o cart.QuotedOffer, at func(time.Time) time.Time) cart.QuotedOffer {
	o.ExpiresAt = at(o.ExpiresAt)
	if o.ConsolidationEligible != nil {
		v := *o.ConsolidationEligible
		o.ConsolidationEligible = &v
	}
	return o
}

// propCopySnapshot deep-copies a snapshot, mapping every instant through at.
func propCopySnapshot(s cart.Snapshot, at func(time.Time) time.Time) cart.Snapshot {
	out := s
	out.Lines = append([]cart.Line(nil), s.Lines...)
	out.Selections = append([]cart.Selection(nil), s.Selections...)
	out.Quote = propCopyQuote(s.Quote, at)
	out.CreatedAt, out.LastChangedAt = at(s.CreatedAt), at(s.LastChangedAt)
	return out
}

// propRezone moves an instant to another zone and adds a sub-microsecond offset: the same stored
// instant once Restore normalises it.
func propRezone(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.In(propZone).Add(321 * time.Nanosecond)
}

// propScribble overwrites one element of every slice of a snapshot, to prove nobody shares them.
func propScribble(s *cart.Snapshot) {
	if len(s.Lines) > 0 {
		s.Lines[0].Quantity = -7
	}
	if len(s.Selections) > 0 {
		s.Selections[0].OfferID = "scribbled"
	}
	if s.Quote == nil {
		return
	}
	s.Quote.QuotedAt = time.Time{}
	if len(s.Quote.Unavailable) > 0 {
		s.Quote.Unavailable[0].Constraint = "scribbled"
	}
	for gi := range s.Quote.Groups {
		g := &s.Quote.Groups[gi]
		if len(g.LineNos) > 0 {
			g.LineNos[0] = -1
		}
		for oi := range g.Offers {
			g.Offers[oi].OfferID = "scribbled"
			if f := g.Offers[oi].ConsolidationEligible; f != nil {
				*f = !*f
			}
		}
	}
}
