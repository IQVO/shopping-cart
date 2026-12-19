package http_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	httpadapter "github.com/IQVO/shopping-cart/internal/adapters/inbound/http"
	"github.com/IQVO/shopping-cart/internal/adapters/kafka/cloudevents"
	"github.com/IQVO/shopping-cart/internal/adapters/outbound/kafka"
	"github.com/IQVO/shopping-cart/internal/adapters/outbound/memory"
	"github.com/IQVO/shopping-cart/internal/application/idempotency"
	"github.com/IQVO/shopping-cart/internal/application/usecases"
	"github.com/IQVO/shopping-cart/internal/domain/cart"
)

// The model-based test of the Idempotency-Key guard on the real router (every POST route, real
// handlers and use cases over the in-memory store, served through httptest.NewRecorder). The model
// keeps what the guard promises (ADR 0011), not how it does it: which keys hold a stored answer
// (a 2xx, or a problem whose catalogue class is FINAL or OUTCOME) and when it was stored. A retry with
// the same key and request inside the TTL replays the stored answer byte for byte, marked
// Idempotency-Replayed, and changes nothing (no cart, no version, no outbox row); the same key with
// another request is 409 idempotency-key-reused; a POST without a key is 400; an answer that is not
// stored leaves the key free and the request runs again. Every new outbox row is the event the
// answer implies, checked on the wire through the real encoder and cloudevents.Decode.

type rmRequest struct{ path, key, body string }

type rmStored struct {
	req    rmRequest
	status int
	body   string
	at     time.Time
}

type rmHarness struct {
	t       *rapid.T
	cov     *modelCoverage
	router  http.Handler
	store   *memory.Store
	clock   *memory.Clock
	quoter  *memory.Quoter
	classes map[string]string // problem slug -> replay class

	carts  []string // ids answered by a 2xx create
	keys   int
	stored map[string]rmStored
	// present is every key the store holds a row for: a live answer, or an expired one that a later
	// released run did not replace (the double keeps it; a replay ignores it).
	present map[string]bool
	last    *rmRequest // the previous keyed POST, for retry and reuse
	events  int        // outbox rows already checked
}

func newRMHarness(t *rapid.T, cov *modelCoverage) *rmHarness {
	clock := memory.NewClock(t0)
	s := memory.NewStore(clock)
	quoter := &memory.Quoter{}
	deps := usecases.Deps{
		Carts: s.Carts(), Items: s.Items(), Schedules: s.Schedules(), TaxTables: s.TaxTables(), Quoter: quoter,
		Inbox: s.Inbox(), Outbox: s.Outbox(), UoW: s.UnitOfWork(), Clock: clock, IDs: &memory.SequentialIDs{}, Currency: "USD",
	}
	ctx := context.Background()
	if err := s.Items().MarkCatalogued(ctx, "item-a", t0); err != nil {
		t.Fatal(err)
	}
	if err := s.Items().ApplyPrice(ctx, "item-a", "USD", 500, 1, t0); err != nil {
		t.Fatal(err)
	}
	api := &httpadapter.Server{
		CreateCart: usecases.CreateCart{Deps: deps}, AddLine: usecases.AddLine{Deps: deps},
		SetLineQuantity: usecases.SetLineQuantity{Deps: deps}, RemoveLine: usecases.RemoveLine{Deps: deps},
		SetDestination: usecases.SetDestination{Deps: deps}, QuoteDelivery: usecases.QuoteDelivery{Deps: deps},
		SelectDelivery: usecases.SelectDelivery{Deps: deps}, MergeInto: usecases.MergeInto{Deps: deps},
		AcceptRequotedOffers: usecases.AcceptRequotedOffers{Deps: deps}, GetCart: usecases.GetCart{Deps: deps},
		ListCarts: usecases.ListCarts{Deps: deps}, IdempotencyStore: s.Idempotency(), Clock: clock, Readiness: httpadapter.NewReadiness(0, 0),
	}
	classes := map[string]string{}
	for _, row := range httpadapter.Catalogue() {
		classes[row.Slug] = row.Class
	}
	return &rmHarness{
		t: t, cov: cov, router: httpadapter.NewRouter(api, slog.New(slog.DiscardHandler), ""), store: s, clock: clock,
		quoter: quoter, classes: classes, stored: map[string]rmStored{}, present: map[string]bool{},
	}
}

// TestIdempotencyKeyRouterModelProp: see the file comment.
func TestIdempotencyKeyRouterModelProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) { runRouterModel(t, nil) })
}

// TestIdempotencyKeyRouterModelPropCoverage is the generator check at rapid's default 100 checks.
func TestIdempotencyKeyRouterModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	rapid.Check(t, func(t *rapid.T) { runRouterModel(t, cov) })
	t.Logf("outcomes %v", cov.outcomes)
	cov.require(t, nil, "fresh:stored2xx", "fresh:storedProblem", "fresh:released", "retry:replayed", "retry:rerun",
		"retry:expired", "reuse:conflict", "reuse:free", "nokey:required", "event:CartLineAdded", "event:CartDeliveryQuoted")
}

func runRouterModel(t *rapid.T, cov *modelCoverage) {
	h := newRMHarness(t, cov)
	actions := map[string]func(*rapid.T){
		"create": h.create, "add": h.add, "add2": h.add, "quote": h.quote, "merge": h.merge, "destination": h.destination,
		"retry": h.retry, "retry2": h.retry, "reuse": h.reuse, "nokey": h.nokey, "clock": h.tick, "clock2": h.tick,
	}
	counted := map[string]func(*rapid.T){"": func(*rapid.T) {}}
	for name, act := range actions {
		cov.declare(name)
		counted[name] = func(t *rapid.T) { cov.ran(name); act(t) }
	}
	t.Repeat(counted)
}

func (h *rmHarness) send(method, path, key, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://example.test"+path, strings.NewReader(body))
	if key != "" {
		req.Header.Set(httpadapter.IdempotencyKeyHeader, key)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func (h *rmHarness) cartID(t *rapid.T) string {
	if len(h.carts) == 0 || rapid.IntRange(0, 5).Draw(t, "unknownCart") == 0 {
		return "cart-missing"
	}
	return rapid.SampledFrom(h.carts).Draw(t, "cart")
}

// problemSlug reads the slug of an application/problem+json answer ("" for any other answer).
func problemSlug(rec *httptest.ResponseRecorder) string {
	var p struct {
		Type string `json:"type"`
	}
	if rec.Header().Get("Content-Type") != "application/problem+json" || json.Unmarshal(rec.Body.Bytes(), &p) != nil {
		return ""
	}
	return strings.TrimPrefix(p.Type, "/problems/")
}

// fresh sends a keyed POST the guard has not stored and checks what it must do with the answer.
func (h *rmHarness) fresh(r rmRequest) *httptest.ResponseRecorder {
	before := h.store.Counts()
	rec := h.send(http.MethodPost, r.path, r.key, r.body)
	if rec.Header().Get(httpadapter.ReplayedHeader) != "" {
		h.t.Fatalf("POST %s (key %s): a first run is marked replayed", r.path, r.key)
	}
	ok := rec.Code >= 200 && rec.Code < 300
	class := h.classes[problemSlug(rec)]
	wantStored := ok || class == "FINAL" || class == "OUTCOME"
	switch present := h.storedKey(r.key); {
	case present != (wantStored || h.present[r.key]):
		h.t.Fatalf("POST %s -> %d %s (class %q): key row present = %v, want stored = %v", r.path, rec.Code, rec.Body.String(), class, present, wantStored)
	case wantStored:
		h.present[r.key] = true
		h.stored[r.key] = rmStored{req: r, status: rec.Code, body: rec.Body.String(), at: h.clock.Now()}
		h.cov.hit(map[bool]string{true: "fresh:stored2xx", false: "fresh:storedProblem"}[ok])
	default:
		delete(h.stored, r.key)
		h.cov.hit("fresh:released")
	}
	if !ok {
		if after := h.store.Counts(); after != before {
			h.t.Fatalf("POST %s -> %d changed the store: %+v -> %+v", r.path, rec.Code, before, after)
		}
	}
	h.checkEvents(r, ok, rec)
	h.last = &r
	return rec
}

func (h *rmHarness) storedKey(key string) bool {
	for _, k := range h.store.Idempotency().Keys() {
		if k == key {
			return true
		}
	}
	return false
}

// checkEvents: a 2xx add publishes one CartLineAdded and a 2xx quote one CartDeliveryQuoted, for the
// cart of the path; nothing else publishes anything.
func (h *rmHarness) checkEvents(r rmRequest, ok bool, rec *httptest.ResponseRecorder) {
	all := h.store.Outbox().Events()
	fresh := all[h.events:]
	h.events = len(all)
	var want []string
	switch {
	case ok && strings.HasSuffix(r.path, "/lines"):
		want = []string{"CartLineAdded"}
	case ok && strings.HasSuffix(r.path, "/delivery-quotes"):
		want = []string{"CartDeliveryQuoted"}
	}
	msgs, err := (&kafka.Encoder{NewID: func() string { return "ce-1" }}).Encode(fresh...)
	if err != nil {
		h.t.Fatalf("encode: %v", err)
	}
	var got []string
	for _, m := range msgs {
		ev, err := cloudevents.Decode(m.Value)
		if err != nil {
			h.t.Fatalf("outbox row is not a CloudEvent: %v", err)
		}
		name := strings.TrimPrefix(ev.Type(), "com.retailnetwork.storefront.shopping-cart.cart.")
		if subject := strings.Split(r.path, "/")[2]; ev.Subject() != subject {
			h.t.Fatalf("POST %s published %s for subject %q", r.path, ev.Type(), ev.Subject())
		}
		got = append(got, name)
		h.cov.hit("event:" + name)
	}
	if !reflect.DeepEqual(got, want) {
		h.t.Fatalf("POST %s -> %d %s published %v, want %v", r.path, rec.Code, rec.Body.String(), got, want)
	}
}

func (h *rmHarness) newKey() string {
	h.keys++
	return fmt.Sprintf("key-%d", h.keys)
}

func (h *rmHarness) create(t *rapid.T) {
	shopper := rapid.SampledFrom([]string{"", "shopper-1", "bad id"}).Draw(t, "shopper")
	rec := h.fresh(rmRequest{path: "/carts", key: h.newKey(), body: fmt.Sprintf(`{"shopperId":%q}`, shopper)})
	if rec.Code == http.StatusCreated {
		var v struct {
			CartID string `json:"cartId"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil || v.CartID == "" {
			t.Fatalf("create answered %s without a cartId", rec.Body.String())
		}
		h.carts = append(h.carts, v.CartID)
	}
}

func (h *rmHarness) add(t *rapid.T) {
	item := rapid.SampledFrom([]string{"item-a", "item-a", "item-z"}).Draw(t, "item")
	qty := rapid.SampledFrom([]int{1, 2, 0, 99, 100}).Draw(t, "qty")
	h.fresh(rmRequest{path: "/carts/" + h.cartID(t) + "/lines", key: h.newKey(), body: fmt.Sprintf(`{"catalogItemId":%q,"quantity":%d}`, item, qty)})
}

func (h *rmHarness) quote(t *rapid.T) {
	if rapid.IntRange(0, 3).Draw(t, "down") == 0 {
		h.quoter.Respond(cart.DeliveryQuote{}, errDown)
	} else {
		h.quoter.Respond(cart.DeliveryQuote{QuotedAt: h.clock.Now(), Groups: []cart.QuoteGroup{{GroupNo: 1, Offers: []cart.QuotedOffer{{
			OfferID: "o1", GroupNo: 1, Tier: cart.TierStandard, DeliverByEarliest: "2026-10-27", DeliverByLatest: "2026-10-28",
			ExpiresAt: h.clock.Now().Add(time.Hour),
		}}}}}, nil)
	}
	h.fresh(rmRequest{path: "/carts/" + h.cartID(t) + "/delivery-quotes", key: h.newKey(), body: ""})
}

func (h *rmHarness) merge(t *rapid.T) {
	h.fresh(rmRequest{path: "/carts/" + h.cartID(t) + "/merges", key: h.newKey(), body: fmt.Sprintf(`{"targetCartId":%q}`, h.cartID(t))})
}

// destination is a PUT: idempotent by method, it needs no key (and makes quotes possible).
func (h *rmHarness) destination(t *rapid.T) {
	id := h.cartID(t)
	before := len(h.store.Idempotency().Keys())
	rec := h.send(http.MethodPut, "/carts/"+id+"/destination", "", `{"destinationPostalPrefix":"787"}`)
	if rec.Code == http.StatusBadRequest && problemSlug(rec) == "idempotency-key-required" || len(h.store.Idempotency().Keys()) != before {
		t.Fatalf("PUT destination went through the Idempotency-Key guard: %d %s", rec.Code, rec.Body.String())
	}
}

// tick moves the clock, sometimes exactly to or past the TTL of the stored answers.
func (h *rmHarness) tick(t *rapid.T) {
	h.clock.Advance(rapid.SampledFrom([]time.Duration{time.Minute, idempotency.TTL, idempotency.TTL + time.Microsecond}).Draw(t, "advance"))
}

// retry re-sends the previous keyed POST with the same key and body.
func (h *rmHarness) retry(t *rapid.T) {
	if h.last == nil {
		return
	}
	r := *h.last
	s, ok := h.stored[r.key]
	if !ok || h.clock.Now().Sub(s.at) > idempotency.TTL {
		h.cov.hit(map[bool]string{true: "retry:expired", false: "retry:rerun"}[ok])
		delete(h.stored, r.key)
		h.fresh(r)
		return
	}
	before, rows := h.store.Counts(), h.events
	rec := h.send(http.MethodPost, r.path, r.key, r.body)
	if rec.Code != s.status || rec.Body.String() != s.body || rec.Header().Get(httpadapter.ReplayedHeader) != "true" {
		t.Fatalf("retry of %s (key %s) = %d %q replayed=%q, want the stored %d %q", r.path, r.key, rec.Code, rec.Body.String(),
			rec.Header().Get(httpadapter.ReplayedHeader), s.status, s.body)
	}
	if after := h.store.Counts(); after != before || len(h.store.Outbox().Events()) != rows {
		t.Fatalf("a replay changed the store: %+v -> %+v", before, after)
	}
	h.cov.hit("retry:replayed")
}

// reuse sends the previous key with another request on another wrapped route.
func (h *rmHarness) reuse(t *rapid.T) {
	if h.last == nil {
		return
	}
	key := h.last.key
	other := rmRequest{path: "/carts", key: key, body: `{"shopperId":"shopper-9"}`}
	if h.last.path == "/carts" {
		other.path = "/carts/" + h.cartID(t) + "/merges"
		other.body = `{"targetCartId":"x"}`
	}
	s, ok := h.stored[key]
	if !ok || h.clock.Now().Sub(s.at) > idempotency.TTL {
		h.cov.hit("reuse:free")
		delete(h.stored, key)
		h.fresh(other)
		return
	}
	before := h.store.Counts()
	rec := h.send(http.MethodPost, other.path, key, other.body)
	if rec.Code != http.StatusConflict || problemSlug(rec) != "idempotency-key-reused" || h.store.Counts() != before {
		t.Fatalf("key %s reused on %s = %d %s, want 409 idempotency-key-reused and no change", key, other.path, rec.Code, rec.Body.String())
	}
	h.cov.hit("reuse:conflict")
}

func (h *rmHarness) nokey(t *rapid.T) {
	before := h.store.Counts()
	path := rapid.SampledFrom([]string{"/carts", "/carts/" + h.cartID(t) + "/lines"}).Draw(t, "nokeyPath")
	rec := h.send(http.MethodPost, path, "", `{"catalogItemId":"item-a","quantity":1}`)
	if rec.Code != http.StatusBadRequest || problemSlug(rec) != "idempotency-key-required" || h.store.Counts() != before {
		t.Fatalf("POST %s without a key = %d %s, want 400 idempotency-key-required and no change", path, rec.Code, rec.Body.String())
	}
	h.cov.hit("nokey:required")
}
