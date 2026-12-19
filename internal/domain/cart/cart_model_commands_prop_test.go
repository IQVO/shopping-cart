package cart_test

import (
	"fmt"
	"sort"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/shopping-cart/internal/domain/cart"
	"github.com/IQVO/shopping-cart/internal/domain/shared"
)

// The command actions of the cart model test. Each one predicts the outcome from the model first
// (the first failing rule wins, in the documented order), runs the command, then applies the
// model update; the invariant action compares the whole aggregate after every step.

// addExpect is the spec of AddLine.
func (h *propHarness) addExpect(item string, qty int, purchasable bool) (merged int, want error) {
	merged = qty
	i := h.m.index(item)
	if i >= 0 {
		merged += h.m.lines[i].Quantity
	}
	switch {
	case h.closedErr() != nil:
		return 0, cart.ErrCartClosed
	case !shared.ValidID(item):
		return 0, shared.ErrValidation
	case !propValidQty(qty):
		return 0, cart.ErrQuantityOutOfRange
	case !purchasable:
		return 0, cart.ErrItemNotPurchasable
	case !propValidQty(merged):
		return 0, cart.ErrQuantityOutOfRange
	case i < 0 && len(h.m.lines) >= cart.MaxLines:
		return 0, cart.ErrTooManyLines
	}
	return merged, nil
}

func (h *propHarness) addOp(item string, qty int, purchasable bool) {
	h.t.Helper()
	merged, want := h.addExpect(item, qty, purchasable)
	i := h.m.index(item)
	if i >= 0 && h.closedErr() == nil && propValidQty(qty) && purchasable {
		h.cov.hit(map[bool]string{true: "add:merged", false: "add:mergedPast"}[want == nil])
	}
	if !h.expect("add", h.c.AddLine(item, qty, purchasable, h.now), want) {
		return
	}
	if i >= 0 {
		h.m.lines[i].Quantity = merged
	} else {
		h.m.lines = append(h.m.lines, cart.Line{CatalogItemID: item, Quantity: merged})
	}
	h.m.dropQuote()
	h.m.touch(propUTC(h.now))
	h.wantEvents("AddLine", cart.CartLineAdded{Header: h.header(), CartID: h.m.id, CatalogItemID: item, Quantity: merged})
}

func (h *propHarness) add(t *rapid.T) {
	h.tick()
	item := rapid.SampledFrom(append([]string{"", "bad id", "-x"}, propItems...)).Draw(t, "item")
	existing := 0
	if i := h.m.index(item); i >= 0 {
		existing = h.m.lines[i].Quantity
	}
	qty := propQty(t, existing)
	purchasable := rapid.IntRange(0, 5).Draw(t, "purchasable") != 0
	h.addOp(item, qty, purchasable)
}

// bulk adds many distinct items so the MaxLines bound is reached.
func (h *propHarness) bulk(t *rapid.T) {
	h.tick()
	n := rapid.SampledFrom([]int{0, 3, cart.MaxLines - 1, cart.MaxLines, cart.MaxLines + 2}).Draw(t, "n")
	for i := range n {
		h.addOp(fmt.Sprintf("bulk-%d", i), 1, true)
	}
}

func (h *propHarness) setQty(t *rapid.T) {
	h.tick()
	item := rapid.SampledFrom(propItems).Draw(t, "item")
	qty := rapid.SampledFrom([]int{-1, 0, 1, 2, 50, 98, 99, 100}).Draw(t, "qty")
	i := h.m.index(item)
	var want error
	switch {
	case h.closedErr() != nil:
		want = cart.ErrCartClosed
	case !propValidQty(qty):
		want = cart.ErrQuantityOutOfRange
	case i < 0:
		want = cart.ErrLineNotFound
	}
	if h.expect("setQty", h.c.SetLineQuantity(item, qty, h.now), want) {
		h.m.lines[i].Quantity = qty
		h.m.dropQuote()
		h.m.touch(propUTC(h.now))
		h.wantEvents("SetLineQuantity")
	}
}

func (h *propHarness) remove(t *rapid.T) {
	h.tick()
	item := rapid.SampledFrom(propItems).Draw(t, "item")
	i := h.m.index(item)
	var want error
	switch {
	case h.closedErr() != nil:
		want = cart.ErrCartClosed
	case i < 0:
		want = cart.ErrLineNotFound
	}
	if h.expect("remove", h.c.RemoveLine(item, h.now), want) {
		h.m.lines = append(h.m.lines[:i:i], h.m.lines[i+1:]...)
		h.m.dropQuote()
		h.m.touch(propUTC(h.now))
		h.wantEvents("RemoveLine")
	}
}

// propValidPrefix is the documented grammar of a destination prefix (propPrefixPattern).
func propValidPrefix(s string) bool { return propPrefixPattern.MatchString(s) }

func (h *propHarness) setDest(t *rapid.T) {
	h.tick()
	h.setDestOp(rapid.SampledFrom(propPrefix).Draw(t, "prefix"))
}

func (h *propHarness) setDestOp(prefix string) {
	var want error
	switch {
	case h.closedErr() != nil:
		want = cart.ErrCartClosed
	case !propValidPrefix(prefix):
		want = shared.ErrValidation
	}
	if h.expect("setDest", h.c.SetDestination(prefix, h.now), want) {
		h.m.dest = prefix
		h.m.dropQuote()
		h.m.touch(propUTC(h.now))
		h.wantEvents("SetDestination")
	}
}

func (h *propHarness) quote(t *rapid.T) {
	h.tick()
	q := h.genQuote(t)
	broken := len(q.Unavailable) > 0 && q.Unavailable[0].GroupNo < 0 // an unavailable tier of a negative group
	if kind := rapid.IntRange(0, 2*(propQuoteFaults+propOfferFaults)).Draw(t, "break"); kind < propQuoteFaults+propOfferFaults {
		broken = breakQuote(&q, kind, len(h.m.lines)) || broken
	}
	h.quoteOp(q, broken)
}

func (h *propHarness) quoteOp(q cart.DeliveryQuote, broken bool) {
	var want error
	switch {
	case h.closedErr() != nil:
		want = cart.ErrCartClosed
	case h.m.dest == "":
		want = cart.ErrNoDestination
	case broken:
		want = shared.ErrValidation
	}
	if !h.expect("quote", h.c.QuoteDelivery(q, h.now), want) {
		return
	}
	h.m.quote, h.m.sel = propCopyQuote(&q, propUTC), nil
	h.m.touch(propUTC(h.now))
	h.wantEvents("QuoteDelivery", cart.CartDeliveryQuoted{Header: h.header(), CartID: h.m.id, DestinationPostalPrefix: h.m.dest, GroupCount: len(q.Groups)})
	// The cart owns its copy: changing the caller's quote afterwards changes nothing.
	s := cart.Snapshot{Quote: &q}
	propScribble(&s)
}

type propChoice struct {
	group int
	offer string
}

// choices lists every (group, offer) of the model quote, the same offer under the next group,
// and a few that name nothing.
func (h *propHarness) choices() []propChoice {
	out := []propChoice{{9, "nope"}, {1, "nope"}, {0, "o1-0"}}
	if h.m.quote != nil {
		for _, g := range h.m.quote.Groups {
			for _, o := range g.Offers {
				out = append(out, propChoice{g.GroupNo, o.OfferID}, propChoice{g.GroupNo, o.OfferID}, propChoice{g.GroupNo + 1, o.OfferID})
			}
		}
	}
	return out
}

func (h *propHarness) selectOffer(t *rapid.T) {
	h.tick()
	h.selectOp(rapid.SampledFrom(h.choices()).Draw(t, "choice"))
}

func (h *propHarness) selectOp(ch propChoice) {
	_, known := h.m.offer(ch.group, ch.offer)
	var want error
	switch {
	case h.closedErr() != nil:
		want = cart.ErrCartClosed
	case !known:
		want = cart.ErrStaleDeliverySelection
	}
	if h.expect("select", h.c.SelectDelivery(ch.group, ch.offer, h.now), want) {
		if h.m.sel == nil {
			h.m.sel = map[int]string{}
		}
		h.m.sel[ch.group] = ch.offer
		h.m.touch(propUTC(h.now))
		h.wantEvents("SelectDelivery")
	}
}

// requoteLines is the documented rule: a group keeps the line numbers of the previous quote's
// group of the same number; a single new group with no predecessor spans every line.
func (h *propHarness) requoteLines(group, groups int) []int {
	if h.m.quote != nil {
		for _, g := range h.m.quote.Groups {
			if g.GroupNo == group {
				if len(g.LineNos) > 0 {
					h.cov.hit("requote:keep")
				}
				return g.LineNos
			}
		}
	}
	if groups != 1 || len(h.m.lines) == 0 {
		return nil
	}
	h.cov.hit("requote:span")
	all := make([]int, len(h.m.lines))
	for i := range all {
		all[i] = i + 1
	}
	return all
}

func (h *propHarness) genRequote(t *rapid.T) (offers []cart.QuotedOffer, invalid bool) {
	n := rapid.IntRange(0, 3).Draw(t, "n")
	groups, ids := map[int]bool{}, map[string]bool{}
	for range n {
		g := rapid.IntRange(1, 3).Draw(t, "group")
		id := rapid.SampledFrom([]string{"r1", "r2", "r3"}).Draw(t, "id")
		o := h.genOffer(t, g, id)
		if kind := rapid.IntRange(0, 4*propOfferFaults).Draw(t, "fault"); kind < propOfferFaults {
			breakOffer(&o, kind)
			invalid = true
		}
		if groups[o.GroupNo] || ids[o.OfferID] {
			invalid = true
		}
		groups[o.GroupNo], ids[o.OfferID] = true, true
		offers = append(offers, o)
	}
	return offers, invalid || n == 0
}

func (h *propHarness) requote(t *rapid.T) {
	h.tick()
	// Observation O1 (PBT.md): AcceptRequotedOffers on an OPEN cart without a destination stores a quote
	// that Restore rejects ("a quote needs a destination"), so the cart can never be loaded again. Changing
	// that is an API contract decision, so the model does not drive the command in that one state.
	if h.m.dest == "" && h.m.state == cart.StateOpen {
		return
	}
	offers, invalid := h.genRequote(t)
	h.requoteOp(offers, invalid)
}

func (h *propHarness) requoteOp(offers []cart.QuotedOffer, invalid bool) {
	var want error
	switch {
	case h.closedErr() != nil:
		want = cart.ErrCartClosed
	case invalid:
		want = shared.ErrValidation
	}
	if !h.expect("requote", h.c.AcceptRequotedOffers(offers, h.now), want) {
		return
	}
	q := &cart.DeliveryQuote{QuotedAt: propUTC(h.now)}
	sel := map[int]string{}
	for _, o := range offers {
		q.Groups = append(q.Groups, cart.QuoteGroup{GroupNo: o.GroupNo, LineNos: h.requoteLines(o.GroupNo, len(offers)), Offers: []cart.QuotedOffer{propCopyOffer(o, propUTC)}})
		sel[o.GroupNo] = o.OfferID
	}
	sort.Slice(q.Groups, func(i, j int) bool { return q.Groups[i].GroupNo < q.Groups[j].GroupNo })
	h.m.quote, h.m.sel = q, sel
	h.m.touch(propUTC(h.now))
	h.wantEvents("AcceptRequotedOffers")
	for i := range offers { // the cart owns its copy of every offer
		if f := offers[i].ConsolidationEligible; f != nil {
			*f = !*f
		}
		offers[i].OfferID = "scribbled"
	}
}

// abandon first moves the clock to just before, on, or after the idle boundary.
func (h *propHarness) abandon(t *rapid.T) {
	h.tick()
	if !h.rare() {
		return
	}
	boundary := h.m.last.Add(cart.IdleAfter)
	target := rapid.SampledFrom([]time.Time{h.now, boundary.Add(-time.Nanosecond), boundary, boundary.Add(time.Hour)}).Draw(t, "idle")
	if target.After(h.now) {
		h.now = target.In(h.now.Location())
	}
	var want error
	switch {
	case h.closedErr() != nil:
		want = cart.ErrCartClosed
	case h.now.Before(boundary):
		want = cart.ErrNotIdle
	}
	last := h.m.last
	if !h.expect("abandon", h.c.AbandonInactive(h.now), want) {
		return
	}
	h.m.state = cart.StateAbandoned
	h.m.touch(propUTC(h.now))
	h.wantEvents("AbandonInactive", cart.CartAbandoned{Header: h.header(), CartID: h.m.id, LastChangedAt: last})
}

func (h *propHarness) checkout(t *rapid.T) {
	h.tick()
	if !h.rare() {
		return
	}
	h.checkoutOp(rapid.SampledFrom([]string{"sess-1", "S", "", "bad id", "-s"}).Draw(t, "session"))
}

func (h *propHarness) checkoutOp(session string) {
	var want error
	switch {
	case h.closedErr() != nil:
		want = cart.ErrCartClosed
	case !shared.ValidID(session):
		want = shared.ErrValidation
	}
	if !h.expect("checkout", h.c.CloseOnCheckoutCompleted(session, h.now), want) {
		return
	}
	h.m.state = cart.StateCheckedOut
	h.m.touch(propUTC(h.now))
	h.wantEvents("CloseOnCheckoutCompleted", cart.CartCheckedOut{Header: h.header(), CartID: h.m.id, CheckoutSessionID: session})
}
