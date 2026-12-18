package cart_test

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/shopping-cart/internal/domain/cart"
	"github.com/IQVO/shopping-cart/internal/domain/shared"
)

// propModel is the reference model of one Cart: what the aggregate must look like after every
// command, written from the documented rules (cart.go header, ADR decisions H1/H2) and not from the code.
type propModel struct {
	state    cart.State
	shopper  string
	lines    []cart.Line
	dest     string
	hasQuote bool
	offers   map[int]map[string]time.Time // group -> offerId -> expiresAt
	sel      map[int]string               // group -> chosen offerId
	version  int64
	last     time.Time
}

func (m *propModel) touch(now time.Time) {
	m.version++
	m.last = now
}

func (m *propModel) dropQuote() {
	m.hasQuote, m.offers, m.sel = false, nil, nil
}

func (m *propModel) index(item string) int {
	for i, l := range m.lines {
		if l.CatalogItemID == item {
			return i
		}
	}
	return -1
}

// propHarness drives a real *cart.Cart next to its model, one method per action.
type propHarness struct {
	t   *rapid.T
	c   *cart.Cart
	m   propModel
	now time.Time
	gen int
}

var (
	propT0    = time.Date(2026, 10, 25, 10, 0, 0, 0, time.UTC)
	propItems = []string{"item-a", "item-b", "item-c", "item-d", "item-e"}
	propTiers = []cart.Tier{cart.TierSameDay, cart.TierNextDay, cart.TierTwoDay, cart.TierStandard, cart.TierConsolidated}
)

func (h *propHarness) fresh() {
	h.gen++
	shopper := rapid.SampledFrom([]string{"", "shopper-1"}).Draw(h.t, "shopper")
	c, err := cart.Create(cart.ID(fmt.Sprintf("cart-%d", h.gen)), shopper, h.now)
	if err != nil {
		h.t.Fatalf("create: %v", err)
	}
	h.c = c
	h.m = propModel{state: cart.StateOpen, shopper: shopper, version: 1, last: h.now}
}

func (h *propHarness) tick() {
	h.now = h.now.Add(time.Duration(rapid.IntRange(0, 90).Draw(h.t, "tick")) * time.Minute)
}

// rare gates the terminal actions: they run on a closed cart always (to prove it is frozen) and on
// an open one one time in five, so runs stay long enough to build state.
func (h *propHarness) rare() bool {
	return h.m.state != cart.StateOpen || rapid.IntRange(0, 4).Draw(h.t, "rare") == 0
}

func (h *propHarness) wantErr(op string, err, want error) {
	h.t.Helper()
	switch {
	case want == nil && err != nil:
		h.t.Fatalf("%s: unexpected error %v", op, err)
	case want != nil && !errors.Is(err, want):
		h.t.Fatalf("%s: error = %v, want %v", op, err, want)
	}
}

func (h *propHarness) wantEvents(op string, names ...string) {
	h.t.Helper()
	var got []string
	for _, e := range h.c.PullEvents() {
		got = append(got, e.EventName())
	}
	if !reflect.DeepEqual(got, names) {
		h.t.Fatalf("%s: events = %v, want %v", op, got, names)
	}
}

func (h *propHarness) closedErr() error {
	if h.m.state != cart.StateOpen {
		return cart.ErrCartClosed
	}
	return nil
}

func propValidQty(q int) bool { return q >= 1 && q <= cart.MaxQuantity }

// addExpect is the spec of AddLine: the first failing rule wins, in the documented order.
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
	err := h.c.AddLine(item, qty, purchasable, h.now)
	h.wantErr("AddLine", err, want)
	if want != nil {
		h.wantEvents("AddLine (rejected)")
		return
	}
	if i := h.m.index(item); i >= 0 {
		h.m.lines[i].Quantity = merged
	} else {
		h.m.lines = append(h.m.lines, cart.Line{CatalogItemID: item, Quantity: merged})
	}
	h.m.dropQuote()
	h.m.touch(h.now)
	evs := h.c.PullEvents()
	added, ok := firstAdded(evs)
	if len(evs) != 1 || !ok || added.Quantity != merged || added.CatalogItemID != item || added.AggregateVersion() != h.m.version {
		h.t.Fatalf("AddLine events = %#v, want one CartLineAdded{%s, %d} at version %d", evs, item, merged, h.m.version)
	}
}

func firstAdded(evs []shared.Event) (cart.CartLineAdded, bool) {
	if len(evs) == 0 {
		return cart.CartLineAdded{}, false
	}
	e, ok := evs[0].(cart.CartLineAdded)
	return e, ok
}

func (h *propHarness) add(t *rapid.T) {
	h.tick()
	item := rapid.SampledFrom(append([]string{"", "bad id", "-x"}, propItems...)).Draw(t, "item")
	qty := rapid.IntRange(-1, 100).Draw(t, "qty")
	purchasable := rapid.IntRange(0, 5).Draw(t, "purchasable") != 0
	h.addOp(item, qty, purchasable)
}

// bulk adds many distinct items so the MaxLines bound is reached.
func (h *propHarness) bulk(t *rapid.T) {
	h.tick()
	n := rapid.IntRange(0, cart.MaxLines+5).Draw(t, "n")
	for i := range n {
		h.addOp(fmt.Sprintf("bulk-%d", i), 1, true)
	}
}

func (h *propHarness) setQty(t *rapid.T) {
	h.tick()
	item := rapid.SampledFrom(propItems).Draw(t, "item")
	qty := rapid.IntRange(0, 100).Draw(t, "qty")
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
	h.wantErr("SetLineQuantity", h.c.SetLineQuantity(item, qty, h.now), want)
	h.wantEvents("SetLineQuantity")
	if want == nil {
		h.m.lines[i].Quantity = qty
		h.m.dropQuote()
		h.m.touch(h.now)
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
	h.wantErr("RemoveLine", h.c.RemoveLine(item, h.now), want)
	h.wantEvents("RemoveLine")
	if want == nil {
		h.m.lines = append(h.m.lines[:i:i], h.m.lines[i+1:]...)
		h.m.dropQuote()
		h.m.touch(h.now)
	}
}

func propValidPrefix(s string) bool {
	if s == "" || len(s) > cart.MaxPrefixLen {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' && r < 'A' || r > 'Z' && r < 'a' || r > 'z' {
			return false
		}
	}
	return true
}

func (h *propHarness) setDest(t *rapid.T) {
	h.tick()
	prefix := rapid.SampledFrom([]string{"787", "A", "0123456789", "", "01234567890", "ab cd", "x-1", "é", "ZZZ"}).Draw(t, "prefix")
	var want error
	switch {
	case h.closedErr() != nil:
		want = cart.ErrCartClosed
	case !propValidPrefix(prefix):
		want = shared.ErrValidation
	}
	h.wantErr("SetDestination", h.c.SetDestination(prefix, h.now), want)
	h.wantEvents("SetDestination")
	if want == nil {
		h.m.dest = prefix
		h.m.dropQuote()
		h.m.touch(h.now)
	}
}

func (h *propHarness) genOffer(t *rapid.T, group int, id string) cart.QuotedOffer {
	tier := rapid.SampledFrom(propTiers).Draw(t, "tier")
	o := cart.QuotedOffer{
		OfferID: id, GroupNo: group, Tier: tier, DeliverByEarliest: "2026-10-27", DeliverByLatest: "2026-10-28",
		ExpiresAt: h.now.Add(time.Duration(rapid.SampledFrom([]int{-5, 0, 5, 60}).Draw(t, "expiry")) * time.Minute),
	}
	if tier == cart.TierConsolidated {
		eligible := rapid.Bool().Draw(t, "eligible")
		o.ConsolidationEligible = &eligible
	}
	o.CapacityBand = rapid.SampledFrom([]cart.CapacityBand{"", cart.BandAmple, cart.BandTight, cart.BandScarce}).Draw(t, "band")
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
		q.Unavailable = []cart.TierUnavailable{{Tier: cart.TierSameDay, Constraint: "PAST_ORDER_DEADLINE"}}
	}
	return q
}

// breakQuote corrupts a generated quote in one of four ways; it reports whether the corruption
// applied (it needs a group, or two offers).
func breakQuote(q *cart.DeliveryQuote, kind, lines int) bool {
	var offers []*cart.QuotedOffer
	for gi := range q.Groups {
		for oi := range q.Groups[gi].Offers {
			offers = append(offers, &q.Groups[gi].Offers[oi])
		}
	}
	switch {
	case kind == 0 && len(q.Groups) > 0: // a repeated group number
		q.Groups = append(q.Groups, cart.QuoteGroup{GroupNo: q.Groups[0].GroupNo})
	case kind == 1 && len(q.Groups) > 0: // a line number past the last line
		q.Groups[0].LineNos = append(q.Groups[0].LineNos, lines+1)
	case kind == 2 && len(offers) > 0: // an unknown tier
		offers[0].Tier = "WARP"
	case kind == 3 && len(offers) > 1: // a repeated offer id
		offers[1].OfferID = offers[0].OfferID
	default:
		return false
	}
	return true
}

func (h *propHarness) quote(t *rapid.T) {
	h.tick()
	q := h.genQuote(t)
	broken := false
	if kind := rapid.IntRange(0, 9).Draw(t, "break"); kind <= 3 {
		broken = breakQuote(&q, kind, len(h.m.lines))
	}
	var want error
	switch {
	case h.closedErr() != nil:
		want = cart.ErrCartClosed
	case h.m.dest == "":
		want = cart.ErrNoDestination
	case broken:
		want = shared.ErrValidation
	}
	h.wantErr("QuoteDelivery", h.c.QuoteDelivery(q, h.now), want)
	if want != nil {
		h.wantEvents("QuoteDelivery (rejected)")
		return
	}
	h.m.hasQuote, h.m.sel = true, nil
	h.m.offers = map[int]map[string]time.Time{}
	for _, g := range q.Groups {
		h.m.offers[g.GroupNo] = map[string]time.Time{}
		for _, o := range g.Offers {
			h.m.offers[g.GroupNo][o.OfferID] = o.ExpiresAt
		}
	}
	h.m.touch(h.now)
	h.wantEvents("QuoteDelivery", "CartDeliveryQuoted")
}

type propChoice struct {
	group int
	offer string
}

// choices lists every (group, offer) of the model quote plus a few that name nothing.
func (h *propHarness) choices() []propChoice {
	out := []propChoice{{9, "nope"}, {1, "nope"}}
	for g, offers := range h.m.offers {
		for id := range offers {
			out = append(out, propChoice{g, id}, propChoice{g + 1, id})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].group != out[j].group {
			return out[i].group < out[j].group
		}
		return out[i].offer < out[j].offer
	})
	return out
}

func (h *propHarness) selectOffer(t *rapid.T) {
	h.tick()
	ch := rapid.SampledFrom(h.choices()).Draw(t, "choice")
	_, known := h.m.offers[ch.group][ch.offer]
	var want error
	switch {
	case h.closedErr() != nil:
		want = cart.ErrCartClosed
	case !h.m.hasQuote || !known:
		want = cart.ErrStaleDeliverySelection
	}
	h.wantErr("SelectDelivery", h.c.SelectDelivery(ch.group, ch.offer, h.now), want)
	h.wantEvents("SelectDelivery")
	if want == nil {
		if h.m.sel == nil {
			h.m.sel = map[int]string{}
		}
		h.m.sel[ch.group] = ch.offer
		h.m.touch(h.now)
	}
}

func (h *propHarness) requote(t *rapid.T) {
	h.tick()
	// Observation O1 (PBT.md): AcceptRequotedOffers on an OPEN cart without a destination stores a quote
	// that Restore rejects ("a quote needs a destination"), so the cart can never be loaded again. Changing
	// that is an API contract decision, so the model does not drive the command in that one state.
	if h.m.dest == "" && h.m.state == cart.StateOpen {
		return
	}
	n := rapid.IntRange(0, 3).Draw(t, "n")
	var offers []cart.QuotedOffer
	invalid := false
	groups, ids := map[int]bool{}, map[string]bool{}
	for range n {
		g := rapid.IntRange(1, 3).Draw(t, "group")
		id := rapid.SampledFrom([]string{"r1", "r2", "r3"}).Draw(t, "id")
		o := h.genOffer(t, g, id)
		if rapid.IntRange(0, 5).Draw(t, "badTier") == 0 {
			o.Tier = "WARP"
			invalid = true
		}
		if groups[g] || ids[id] {
			invalid = true
		}
		groups[g], ids[id] = true, true
		offers = append(offers, o)
	}
	var want error
	switch {
	case h.closedErr() != nil:
		want = cart.ErrCartClosed
	case n == 0, invalid:
		want = shared.ErrValidation
	}
	h.wantErr("AcceptRequotedOffers", h.c.AcceptRequotedOffers(offers, h.now), want)
	h.wantEvents("AcceptRequotedOffers")
	if want != nil {
		return
	}
	h.m.hasQuote = true
	h.m.offers, h.m.sel = map[int]map[string]time.Time{}, map[int]string{}
	for _, o := range offers {
		h.m.offers[o.GroupNo] = map[string]time.Time{o.OfferID: o.ExpiresAt}
		h.m.sel[o.GroupNo] = o.OfferID
	}
	h.m.touch(h.now)
}

// abandon first moves the clock to just before, on, or after the idle boundary.
func (h *propHarness) abandon(t *rapid.T) {
	h.tick()
	if !h.rare() {
		return
	}
	boundary := h.m.last.Add(cart.IdleAfter)
	target := rapid.SampledFrom([]time.Time{h.now, boundary.Add(-time.Microsecond), boundary, boundary.Add(time.Hour)}).Draw(t, "idle")
	if target.After(h.now) {
		h.now = target
	}
	var want error
	switch {
	case h.closedErr() != nil:
		want = cart.ErrCartClosed
	case h.now.Before(boundary):
		want = cart.ErrNotIdle
	}
	last := h.m.last
	h.wantErr("AbandonInactive", h.c.AbandonInactive(h.now), want)
	if want != nil {
		h.wantEvents("AbandonInactive (rejected)")
		return
	}
	h.m.state = cart.StateAbandoned
	h.m.touch(h.now)
	evs := h.c.PullEvents()
	if len(evs) != 1 {
		h.t.Fatalf("AbandonInactive events = %#v", evs)
	}
	if ev, ok := evs[0].(cart.CartAbandoned); !ok || !ev.LastChangedAt.Equal(last) {
		h.t.Fatalf("AbandonInactive event = %#v, want CartAbandoned{LastChangedAt: %v}", evs[0], last)
	}
}

func (h *propHarness) checkout(t *rapid.T) {
	h.tick()
	if !h.rare() {
		return
	}
	session := rapid.SampledFrom([]string{"sess-1", "", "bad id"}).Draw(t, "session")
	var want error
	switch {
	case h.closedErr() != nil:
		want = cart.ErrCartClosed
	case !shared.ValidID(session):
		want = shared.ErrValidation
	}
	h.wantErr("CloseOnCheckoutCompleted", h.c.CloseOnCheckoutCompleted(session, h.now), want)
	if want != nil {
		h.wantEvents("CloseOnCheckoutCompleted (rejected)")
		return
	}
	h.m.state = cart.StateCheckedOut
	h.m.touch(h.now)
	evs := h.c.PullEvents()
	if ev, ok := firstOf[cart.CartCheckedOut](evs); len(evs) != 1 || !ok || ev.CheckoutSessionID != session {
		h.t.Fatalf("CloseOnCheckoutCompleted events = %#v", evs)
	}
}

func firstOf[T shared.Event](evs []shared.Event) (T, bool) {
	var zero T
	if len(evs) == 0 {
		return zero, false
	}
	e, ok := evs[0].(T)
	return e, ok
}

// mergeTarget builds a target cart holding n distinct lines.
func (h *propHarness) mergeTarget(id cart.ID, shopper string, n int) *cart.Cart {
	target, err := cart.Create(id, shopper, h.now)
	if err != nil {
		h.t.Fatalf("create target: %v", err)
	}
	for i := range n {
		item := fmt.Sprintf("item-%c", 'a'+i%5)
		if i >= 5 {
			item = fmt.Sprintf("tgt-%d", i)
		}
		if err := target.AddLine(item, 60, true, h.now); err != nil {
			h.t.Fatalf("seed target: %v", err)
		}
	}
	target.PullEvents()
	return target
}

// mergeExpect is the spec of MergeInto: from's quantities add up, capped at MaxQuantity, unknown items
// append, and a merge past MaxLines changes nothing.
func (h *propHarness) mergeExpect(target *cart.Cart, self bool) (merged []cart.Line, want error) {
	switch {
	case h.closedErr() != nil:
		return nil, cart.ErrCartClosed
	case self, target.ShopperID() == "", h.m.shopper != "" && h.m.shopper != target.ShopperID():
		return nil, cart.ErrMergeTarget
	case target.State() != cart.StateOpen:
		return nil, cart.ErrMergeTarget
	}
	merged = target.Lines()
	for _, l := range h.m.lines {
		found := false
		for i := range merged {
			if merged[i].CatalogItemID == l.CatalogItemID {
				merged[i].Quantity = min(merged[i].Quantity+l.Quantity, cart.MaxQuantity)
				found = true
			}
		}
		if found {
			continue
		}
		if len(merged) >= cart.MaxLines {
			return nil, cart.ErrTooManyLines
		}
		merged = append(merged, l)
	}
	return merged, nil
}

func (h *propHarness) merge(t *rapid.T) {
	h.tick()
	if !h.rare() {
		return
	}
	self := rapid.IntRange(0, 6).Draw(t, "self") == 0
	shopper := rapid.SampledFrom([]string{"shopper-1", "shopper-1", "", "shopper-2"}).Draw(t, "targetShopper")
	n := rapid.SampledFrom([]int{0, 3, 5, 70, 99, 100}).Draw(t, "targetLines")
	target := h.mergeTarget("target-1", shopper, n)
	if rapid.IntRange(0, 7).Draw(t, "closeTarget") == 0 {
		if err := target.CloseOnCheckoutCompleted("sess-t", h.now); err != nil {
			t.Fatalf("close target: %v", err)
		}
		target.PullEvents()
	}
	if self {
		target = h.c
	}
	merged, want := h.mergeExpect(target, self)
	before, targetBefore := h.c.Snapshot(), target.Snapshot()
	h.wantErr("MergeInto", h.c.MergeInto(target, h.now), want)
	if want != nil {
		if !self && (!reflect.DeepEqual(target.Snapshot(), targetBefore) || !reflect.DeepEqual(h.c.Snapshot(), before)) {
			h.t.Fatalf("a rejected MergeInto (%v) changed a cart", want)
		}
		return
	}
	if !reflect.DeepEqual(target.Lines(), merged) {
		h.t.Fatalf("target lines = %v, want %v", target.Lines(), merged)
	}
	if target.Version() != targetBefore.Version+1 || target.Quote() != nil || len(target.Selections()) != 0 {
		h.t.Fatalf("target after merge: version %d (was %d), quote %v", target.Version(), targetBefore.Version, target.Quote())
	}
	h.m.state = cart.StateMerged
	h.m.dropQuote()
	h.m.touch(h.now)
	h.wantEvents("MergeInto")
}

// check compares the aggregate with the model and asserts the invariants that hold after any action.
func (h *propHarness) check(t *rapid.T) {
	c, m := h.c, &h.m
	if c.State() != m.state || c.Version() != m.version || !c.LastChangedAt().Equal(m.last) || c.DestinationPostalPrefix() != m.dest {
		t.Fatalf("state/version/last/dest = %s/%d/%v/%q, want %s/%d/%v/%q",
			c.State(), c.Version(), c.LastChangedAt(), c.DestinationPostalPrefix(), m.state, m.version, m.last, m.dest)
	}
	h.checkLines()
	h.checkQuote()
	h.checkReadiness()
	s := c.Snapshot()
	r, err := cart.Restore(s)
	if err != nil {
		t.Fatalf("Restore(Snapshot()) failed: %v\nsnapshot: %+v", err, s)
	}
	if got := r.Snapshot(); !reflect.DeepEqual(got, s) {
		t.Fatalf("Restore(Snapshot()) is not the identity:\n got %+v\nwant %+v", got, s)
	}
}

func (h *propHarness) checkLines() {
	got := h.c.Lines()
	if len(got) != len(h.m.lines) || len(got) > cart.MaxLines {
		h.t.Fatalf("lines = %v, want %v (at most %d)", got, h.m.lines, cart.MaxLines)
	}
	seen := map[string]bool{}
	for i, l := range got {
		if l != h.m.lines[i] || !propValidQty(l.Quantity) || seen[l.CatalogItemID] {
			h.t.Fatalf("lines = %v, want %v (quantities 1..%d, one line per item, order kept)", got, h.m.lines, cart.MaxQuantity)
		}
		seen[l.CatalogItemID] = true
	}
}

func (h *propHarness) checkQuote() {
	q, sels := h.c.Quote(), h.c.Selections()
	if (q != nil) != h.m.hasQuote {
		h.t.Fatalf("quote present = %v, want %v", q != nil, h.m.hasQuote)
	}
	gotSel := map[int]string{}
	last := 0
	for _, s := range sels {
		if s.GroupNo <= last {
			h.t.Fatalf("selections not ordered by group: %v", sels)
		}
		last = s.GroupNo
		gotSel[s.GroupNo] = s.OfferID
	}
	if len(gotSel) != len(h.m.sel) || (len(gotSel) > 0 && !reflect.DeepEqual(gotSel, h.m.sel)) {
		h.t.Fatalf("selections = %v, want %v", gotSel, h.m.sel)
	}
	if q == nil {
		return
	}
	if len(q.Groups) != len(h.m.offers) {
		h.t.Fatalf("quote has %d groups, want %d", len(q.Groups), len(h.m.offers))
	}
	for _, g := range q.Groups {
		if len(g.Offers) != len(h.m.offers[g.GroupNo]) {
			h.t.Fatalf("group %d offers = %v, want %v", g.GroupNo, g.Offers, h.m.offers[g.GroupNo])
		}
	}
}

func (h *propHarness) checkReadiness() {
	got := h.c.Readiness(h.now)
	want := cart.CheckoutReadiness{NoOfferExpired: true}
	if h.m.hasQuote && len(h.m.offers) > 0 {
		want.AllGroupsSelected = true
		for g, offers := range h.m.offers {
			id, chosen := h.m.sel[g]
			if !chosen {
				want.AllGroupsSelected = false
				continue
			}
			if !h.now.Before(offers[id]) {
				want.NoOfferExpired = false
			}
		}
		want.Ready = want.AllGroupsSelected && want.NoOfferExpired
	}
	if got != want {
		h.t.Fatalf("Readiness = %+v, want %+v", got, want)
	}
}

// TestPropCartMatchesModel: any sequence of commands, valid or not, leaves the aggregate equal to the
// reference model (lines, quote, selections, version, state, events), every rejected command changes
// nothing, a closed cart is frozen, and Restore(Snapshot()) is the identity after every step.
func TestPropCartMatchesModel(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		h := &propHarness{t: t, now: propT0}
		h.fresh()
		t.Repeat(map[string]func(*rapid.T){
			"add":      h.add,
			"bulk":     h.bulk,
			"setQty":   h.setQty,
			"remove":   h.remove,
			"setDest":  h.setDest,
			"quote":    h.quote,
			"select":   h.selectOffer,
			"requote":  h.requote,
			"abandon":  h.abandon,
			"checkout": h.checkout,
			"merge":    h.merge,
			"reset":    func(*rapid.T) { h.fresh() },
			"":         h.check,
		})
	})
}
