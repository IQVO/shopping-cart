package usecases_test

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/shopping-cart/internal/application/usecases"
	"github.com/IQVO/shopping-cart/internal/domain/cart"
	"github.com/IQVO/shopping-cart/internal/domain/shared"
)

// The actions of the cart service model test.

var errSvcUpstream = errors.New("delivery-promise unreachable")

func (h *svcHarness) tick(t *rapid.T) {
	h.clock.Advance(time.Duration(rapid.IntRange(0, 90).Draw(t, "tick"))*time.Minute + time.Duration(rapid.IntRange(0, 999).Draw(t, "nanos")))
}

func (h *svcHarness) create(t *rapid.T) {
	h.tick(t)
	shopper := rapid.SampledFrom([]string{"", "shopper-1", "shopper-1", "shopper-2", "bad id"}).Draw(t, "shopper")
	var want error
	if shopper != "" && !shared.ValidID(shopper) {
		want = shared.ErrValidation
	}
	v, err := usecases.CreateCart{Deps: h.deps}.Execute(h.ctx, shopper)
	if want == nil && err == nil {
		// The service mints the id (a refused create may consume one): it must be new.
		if _, known := h.carts[v.CartID]; known || v.CartID == "" || slices.Contains(h.order, v.CartID) {
			t.Fatalf("CreateCart returned a used id %q", v.CartID)
		}
		h.carts[v.CartID] = &svcCart{shopper: shopper, state: cart.StateOpen, version: 1, last: h.at()}
		h.order = append(h.order, v.CartID)
	}
	h.expect("create", v, err, want, v.CartID)
}

// fact consumes one offer-availability or pricing fact about an item, sometimes redelivering an
// earlier CloudEvents id (which must change nothing).
func (h *svcHarness) fact(t *rapid.T) {
	h.tick(t)
	id := fmt.Sprintf("fact-%d", len(h.facts)+1)
	redeliver := len(h.facts) > 0 && rapid.IntRange(0, 4).Draw(t, "redeliver") == 0
	if redeliver {
		id = rapid.SampledFrom(h.facts).Draw(t, "factID")
	}
	item := rapid.SampledFrom(svcItems).Draw(t, "factItem")
	kind := rapid.SampledFrom([]string{"created", "created", "price", "price", "discontinued", "withdrawn"}).Draw(t, "factKind")
	version := rapid.Int64Range(1, 4).Draw(t, "priceVersion")
	price := rapid.SampledFrom([]int64{0, 1, 250, 1999}).Draw(t, "price")
	m := usecases.Meta{EventID: id, Type: kind, At: h.clock.Now()}
	c := usecases.Consumer{Deps: h.deps}
	var err error
	switch kind {
	case "created":
		err = c.ApplyCatalogItemCreated(h.ctx, m, usecases.CatalogItemCreated{CatalogItemID: item})
	case "discontinued":
		err = c.ApplyCatalogItemDiscontinued(h.ctx, m, usecases.CatalogItemDiscontinued{CatalogItemID: item})
	case "price":
		err = c.ApplyItemPriceChanged(h.ctx, m, usecases.ItemPriceChanged{CatalogItemID: item, Currency: "USD", EffectivePriceMinor: price, Version: version})
	default:
		err = c.ApplyItemPriceWithdrawn(h.ctx, m, usecases.ItemPriceWithdrawn{CatalogItemID: item, Version: version})
	}
	if err != nil {
		t.Fatalf("consume %s %s: %v", kind, id, err)
	}
	if redeliver {
		h.cov.hit("fact:redelivered")
		return
	}
	h.facts = append(h.facts, id)
	h.applyFact(kind, item, version, price)
}

func (h *svcHarness) applyFact(kind, item string, version, price int64) {
	it := h.items[item]
	switch {
	case kind == "created":
		it.catalogued = true
	case kind == "discontinued":
		it.discontinued = true
	case version <= it.priceVersion: // a price fact older than the stored one is ignored
		h.cov.hit("fact:stale")
		return
	case kind == "price":
		it.priced, it.price, it.priceVersion = true, price, version
	default:
		it.priced, it.price, it.priceVersion = false, 0, version
	}
	h.cov.hit("fact:ok")
}

func svcQty(t *rapid.T) int {
	return rapid.SampledFrom([]int{0, 1, 2, 3, 50, 99, 100}).Draw(t, "qty")
}

func (h *svcHarness) add(t *rapid.T) {
	h.tick(t)
	id := h.pick(t, "cart")
	item := rapid.SampledFrom(append([]string{"item-z"}, svcItems...)).Draw(t, "item")
	h.addTo(t, id, item, svcQty(t))
}

func (h *svcHarness) addTo(t *rapid.T, id, item string, qty int) {
	h.t.Helper()
	c, want := h.open(id)
	i, merged := -1, qty
	if want == nil {
		i = slices.IndexFunc(c.lines, func(l cart.Line) bool { return l.CatalogItemID == item })
		if i >= 0 {
			merged += c.lines[i].Quantity
		}
		want = svcAddRule(qty, merged, h.items[item])
	}
	v, err := usecases.AddLine{Deps: h.deps}.Execute(h.ctx, id, item, qty)
	if want == nil {
		if i >= 0 {
			c.lines[i].Quantity = merged
		} else {
			c.lines = append(c.lines, cart.Line{CatalogItemID: item, Quantity: merged})
		}
		c.offers, c.sel = nil, nil
		h.touch(c)
		h.emit("CartLineAdded", id)
	}
	h.expect("add", v, err, want, id)
}

// svcAddRule is AddLine's rule on an open cart: the quantity, then purchasability, then the merged quantity.
func svcAddRule(qty, merged int, it *svcItem) error {
	switch {
	case qty < 1 || qty > cart.MaxQuantity:
		return cart.ErrQuantityOutOfRange
	case it == nil || !it.purchasable():
		return cart.ErrItemNotPurchasable
	case merged > cart.MaxQuantity:
		return cart.ErrQuantityOutOfRange
	}
	return nil
}

func (h *svcHarness) setQty(t *rapid.T) {
	h.tick(t)
	h.setQtyOf(t, h.pick(t, "cart"), rapid.SampledFrom(svcItems).Draw(t, "item"), svcQty(t))
}

func (h *svcHarness) setQtyOf(t *rapid.T, id, item string, qty int) {
	h.t.Helper()
	c, want := h.open(id)
	i := -1
	if want == nil {
		i = slices.IndexFunc(c.lines, func(l cart.Line) bool { return l.CatalogItemID == item })
		switch {
		case qty < 1 || qty > cart.MaxQuantity:
			want = cart.ErrQuantityOutOfRange
		case i < 0:
			want = cart.ErrLineNotFound
		}
	}
	v, err := usecases.SetLineQuantity{Deps: h.deps}.Execute(h.ctx, id, item, qty)
	if want == nil {
		c.lines[i].Quantity = qty
		c.offers, c.sel = nil, nil
		h.touch(c)
	}
	h.expect("setQty", v, err, want, id)
}

func (h *svcHarness) remove(t *rapid.T) {
	h.tick(t)
	h.removeFrom(t, h.pick(t, "cart"), rapid.SampledFrom(svcItems).Draw(t, "item"))
}

func (h *svcHarness) removeFrom(t *rapid.T, id, item string) {
	h.t.Helper()
	c, want := h.open(id)
	i := -1
	if want == nil {
		if i = slices.IndexFunc(c.lines, func(l cart.Line) bool { return l.CatalogItemID == item }); i < 0 {
			want = cart.ErrLineNotFound
		}
	}
	v, err := usecases.RemoveLine{Deps: h.deps}.Execute(h.ctx, id, item)
	if want == nil {
		c.lines = slices.Delete(c.lines, i, i+1)
		if len(c.lines) == 0 {
			c.lines = nil
		}
		c.offers, c.sel = nil, nil
		h.touch(c)
	}
	h.expect("remove", v, err, want, id)
}

func (h *svcHarness) setDest(t *rapid.T) {
	h.tick(t)
	h.setDestTo(t, h.pick(t, "cart"), rapid.SampledFrom([]string{"787", "787", "A1", "", "bad!"}).Draw(t, "prefix"))
}

func (h *svcHarness) setDestTo(_ *rapid.T, id, prefix string) {
	h.t.Helper()
	c, want := h.open(id)
	if want == nil && !cart.ValidPrefix(prefix) {
		want = shared.ErrValidation
	}
	v, err := usecases.SetDestination{Deps: h.deps}.Execute(h.ctx, id, prefix)
	if want == nil {
		c.dest, c.offers, c.sel = prefix, nil, nil
		h.touch(c)
	}
	h.expect("setDest", v, err, want, id)
}

// svcQuote is delivery-promise's answer: groups covering the lines round-robin, or (broken) a line
// number past the last line.
func svcQuote(t *rapid.T, now time.Time, lines int, broken bool) (cart.DeliveryQuote, map[int][]string) {
	k := rapid.IntRange(1, 2).Draw(t, "quoteGroups")
	q := cart.DeliveryQuote{QuotedAt: now}
	offers := map[int][]string{}
	for g := 1; g <= k; g++ {
		qg := cart.QuoteGroup{GroupNo: g}
		offers[g] = []string{}
		for n := range rapid.IntRange(1, 2).Draw(t, "quoteOffers") {
			id := fmt.Sprintf("o%d-%d", g, n)
			qg.Offers = append(qg.Offers, cart.QuotedOffer{OfferID: id, GroupNo: g, Tier: cart.TierStandard,
				DeliverByEarliest: "2026-10-27", DeliverByLatest: "2026-10-28", ExpiresAt: now.Add(time.Hour)})
			offers[g] = append(offers[g], id)
		}
		q.Groups = append(q.Groups, qg)
	}
	for ln := 1; ln <= lines; ln++ {
		q.Groups[(ln-1)%k].LineNos = append(q.Groups[(ln-1)%k].LineNos, ln)
	}
	if broken {
		q.Groups[0].LineNos = append(q.Groups[0].LineNos, lines+1)
	}
	return q, offers
}

func (h *svcHarness) quote(t *rapid.T) {
	h.tick(t)
	id, key := h.pick(t, "cart"), rapid.SampledFrom([]string{"k-1", "k-2"}).Draw(t, "key")
	h.quoteTo(t, id, key, rapid.SampledFrom([]string{"ok", "ok", "ok", "down", "broken"}).Draw(t, "answer"))
}

func (h *svcHarness) quoteTo(t *rapid.T, id, key, answer string) {
	h.t.Helper()
	c, want := h.open(id)
	if want == nil && c.dest == "" {
		want = cart.ErrNoDestination
	}
	var offers map[int][]string
	calls := len(h.quoter.Calls())
	if want == nil {
		var q cart.DeliveryQuote
		q, offers = svcQuote(t, h.clock.Now(), len(c.lines), answer == "broken")
		switch answer {
		case "down":
			h.quoter.Respond(cart.DeliveryQuote{}, errSvcUpstream)
			want = errSvcUpstream
		case "broken":
			h.quoter.Respond(q, nil)
			want = shared.ErrValidation
		default:
			h.quoter.Respond(q, nil)
		}
	}
	v, err := usecases.QuoteDelivery{Deps: h.deps}.Execute(h.ctx, id, key)
	h.checkQuoterCalls(calls, c, id, key, err)
	if want == nil {
		c.offers, c.sel = offers, nil
		h.touch(c)
		h.emit("CartDeliveryQuoted", id)
	}
	h.expect("quote", v, err, want, id)
}

// checkQuoterCalls: delivery-promise is asked exactly once, with the caller's Idempotency-Key, the
// destination and the lines, and only for an OPEN cart that has a destination.
func (h *svcHarness) checkQuoterCalls(before int, c *svcCart, id, key string, err error) {
	calls := h.quoter.Calls()[before:]
	asked := c != nil && c.state == cart.StateOpen && c.dest != ""
	switch {
	case !asked && len(calls) != 0:
		h.t.Fatalf("QuoteDelivery(%s) called delivery-promise without an open cart with a destination (%v)", id, err)
	case asked && (len(calls) != 1 || calls[0].IdempotencyKey != key || calls[0].Destination != c.dest || !slices.Equal(calls[0].Lines, c.lines)):
		h.t.Fatalf("QuoteDelivery(%s) calls = %+v, want one {%s %s %v}", id, calls, key, c.dest, c.lines)
	}
}

func (h *svcHarness) selectOffer(t *rapid.T) {
	h.tick(t)
	id := h.pick(t, "cart")
	c := h.carts[id]
	choices := [][2]string{{"1", "nope"}, {"3", "o1-0"}}
	if c != nil {
		for g, ids := range c.offers {
			for _, o := range ids {
				choices = append(choices, [2]string{fmt.Sprint(g), o}, [2]string{fmt.Sprint(g), o})
			}
		}
	}
	slices.SortFunc(choices, func(a, b [2]string) int { return compareStrings(a[0]+a[1], b[0]+b[1]) })
	ch := rapid.SampledFrom(choices).Draw(t, "choice")
	var group int
	if _, err := fmt.Sscan(ch[0], &group); err != nil {
		t.Fatalf("choice %v: %v", ch, err)
	}
	h.selectIn(t, id, group, ch[1])
}

func (h *svcHarness) selectIn(_ *rapid.T, id string, group int, offer string) {
	h.t.Helper()
	c, want := h.open(id)
	ch := [2]string{"", offer}
	if want == nil && !slices.Contains(c.offers[group], ch[1]) {
		want = cart.ErrStaleDeliverySelection
	}
	v, err := usecases.SelectDelivery{Deps: h.deps}.Execute(h.ctx, id, group, ch[1])
	if want == nil {
		if c.sel == nil {
			c.sel = map[int]string{}
		}
		c.sel[group] = ch[1]
		h.touch(c)
	}
	h.expect("select", v, err, want, id)
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
