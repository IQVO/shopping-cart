package deliverypromise

import (
	"context"
	"sort"
	"time"

	"github.com/IQVO/shopping-cart/internal/domain/cart"
)

// toQuote maps the answer to a cart quote. Only QUOTED offers are kept; a
// shipment group is named by the offers (and constraints) that carry its
// groupNo, and its line numbers (1-based, cart order) are the cart lines whose
// item appears in the group's offers. A group known only through a constraint
// spans every line when it is the only group, else no known line.
func (g *Gateway) toQuote(ctx context.Context, resp quoteResponse, lines []cart.Line) cart.DeliveryQuote {
	groups := map[int]*cart.QuoteGroup{}
	items := map[int]map[string]bool{}
	var quotedAt time.Time
	ensure := func(no int) *cart.QuoteGroup {
		if groups[no] == nil {
			groups[no] = &cart.QuoteGroup{GroupNo: no}
			items[no] = map[string]bool{}
		}
		return groups[no]
	}
	for _, o := range resp.Offers {
		if o.State != "" && o.State != "QUOTED" {
			continue
		}
		grp := ensure(o.GroupNo)
		loc := g.zones.location(ctx, o.Window.TimeZone)
		grp.Offers = append(grp.Offers, cart.QuotedOffer{
			OfferID: o.OfferID, GroupNo: o.GroupNo, Tier: cart.Tier(o.Tier),
			DeliverByEarliest: o.Window.Earliest.In(loc).Format(cart.DateLayout), DeliverByLatest: o.Window.Latest.In(loc).Format(cart.DateLayout),
			ExpiresAt: o.ExpiresAt.UTC(), ConsolidationEligible: eligibility(o), CapacityBand: band(o),
		})
		for _, l := range o.Lines {
			items[o.GroupNo][l.CatalogItemID] = true
		}
		if quotedAt.IsZero() || (!o.QuotedAt.IsZero() && o.QuotedAt.Before(quotedAt)) {
			quotedAt = o.QuotedAt
		}
	}
	quote := cart.DeliveryQuote{QuotedAt: quotedAt.UTC()}
	if quotedAt.IsZero() {
		quote.QuotedAt = g.now().UTC()
	}
	for _, u := range resp.Unavailable {
		if u.GroupNo > 0 {
			ensure(u.GroupNo)
		}
		quote.Unavailable = append(quote.Unavailable, cart.TierUnavailable{Tier: cart.Tier(u.Tier), Constraint: u.Constraint, GroupNo: u.GroupNo})
	}
	nos := make([]int, 0, len(groups))
	for no := range groups {
		nos = append(nos, no)
	}
	sort.Ints(nos)
	for _, no := range nos {
		grp := groups[no]
		grp.LineNos = lineNos(lines, items[no], len(nos) == 1)
		quote.Groups = append(quote.Groups, *grp)
	}
	return quote
}

func lineNos(lines []cart.Line, items map[string]bool, only bool) []int {
	var out []int
	for i, l := range lines {
		if items[l.CatalogItemID] || (only && len(items) == 0) {
			out = append(out, i+1)
		}
	}
	return out
}

// eligibility keeps consolidationEligible only on the tier that defines it
// (delivery-promise ADR 0024); an offer of another tier never carries one.
func eligibility(o offerDTO) *bool {
	if o.Tier != string(cart.TierConsolidated) || o.ConsolidationEligible == nil {
		return nil
	}
	v := *o.ConsolidationEligible
	return &v
}

// band keeps capacityBand when it is one this service knows. The band is a
// signal only (ADR 0023), so a value added later is dropped rather than
// failing the whole quote.
func band(o offerDTO) cart.CapacityBand {
	if b := cart.CapacityBand(o.CapacityBand); b.Valid() {
		return b
	}
	return ""
}
