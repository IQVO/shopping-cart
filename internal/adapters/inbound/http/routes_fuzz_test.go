package http_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	httpadapter "github.com/IQVO/shopping-cart/internal/adapters/inbound/http"
	"github.com/IQVO/shopping-cart/internal/adapters/outbound/memory"
	"github.com/IQVO/shopping-cart/internal/application/usecases"
)

// fuzzedRoutes are the cart routes with {cart} and {item} for the path segments.
var fuzzedRoutes = []struct{ method, path string }{
	{http.MethodPost, "/carts"},
	{http.MethodGet, "/carts"},
	{http.MethodGet, "/carts/{cart}"},
	{http.MethodPost, "/carts/{cart}/lines"},
	{http.MethodPut, "/carts/{cart}/lines/{item}"},
	{http.MethodDelete, "/carts/{cart}/lines/{item}"},
	{http.MethodPut, "/carts/{cart}/destination"},
	{http.MethodPost, "/carts/{cart}/delivery-quotes"},
	{http.MethodPut, "/carts/{cart}/delivery-selection"},
	{http.MethodPost, "/carts/{cart}/delivery-requote-acceptances"},
	{http.MethodPost, "/carts/{cart}/merges"},
}

// fuzzRouter is the real router over an in-memory store holding a priced item and one cart, served
// in-process (no listener: a fuzz run makes millions of requests).
func fuzzRouter(t *testing.T) http.Handler {
	t.Helper()
	ctx := context.Background()
	clock := memory.NewClock(t0)
	s := memory.NewStore(clock)
	deps := usecases.Deps{
		Carts: s.Carts(), Items: s.Items(), Schedules: s.Schedules(), TaxTables: s.TaxTables(), Quoter: &memory.Quoter{},
		Inbox: s.Inbox(), Outbox: s.Outbox(), UoW: s.UnitOfWork(), Clock: clock, IDs: &memory.SequentialIDs{}, Currency: "USD",
	}
	if err := s.Items().MarkCatalogued(ctx, "sku-1", t0); err != nil {
		t.Fatal(err)
	}
	if err := s.Items().ApplyPrice(ctx, "sku-1", "USD", 1000, 1, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := (usecases.CreateCart{Deps: deps}).Execute(ctx, ""); err != nil {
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
	return httpadapter.NewRouter(api, slog.New(slog.DiscardHandler), "")
}

// unmatched reports chi's own answer for a path (or method) no route matches.
func unmatched(rec *httptest.ResponseRecorder) bool {
	body := rec.Body.String()
	return strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") &&
		(rec.Code == http.StatusNotFound && body == "404 page not found\n" || rec.Code == http.StatusMethodNotAllowed && body == "")
}

// FuzzRoutes sends arbitrary path segments, query, Idempotency-Key and body to every cart route of the
// real router over the in-memory store holding one cart: never a panic, never a 5xx for client input,
// and every answer is JSON, except chi's plain 404/405 for a path no route matches (see PBT.md).
func FuzzRoutes(f *testing.F) {
	f.Add(uint8(3), "cart-1", "sku-1", "", "k-1", `{"catalogItemId":"sku-1","quantity":2}`)
	f.Add(uint8(1), "", "", "limit=5&shopperId=s-1&state=OPEN", "", ``)
	f.Add(uint8(1), "", "", "cursor=%00&limit=-1", "", ``)
	f.Add(uint8(2), "cart-1\x00", "", "", "", ``)
	f.Add(uint8(4), "cart-1", "sku-1", "", "", `{"quantity":0}`)
	f.Add(uint8(10), "cart-1", "", "", "k-2", `{"targetCartId":"cart-1"}`)
	f.Fuzz(func(t *testing.T, routeIdx uint8, cartID, item, query, key, body string) {
		router := fuzzRouter(t)
		rt := fuzzedRoutes[int(routeIdx)%len(fuzzedRoutes)]
		path := strings.NewReplacer("{cart}", url.PathEscape(cartID), "{item}", url.PathEscape(item)).Replace(rt.path)
		target := path
		if query != "" {
			target += "?" + query
		}
		req, err := http.NewRequest(rt.method, "http://example.test"+target, strings.NewReader(body))
		if err != nil {
			t.Skip()
		}
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code >= 500 {
			t.Fatalf("%s %s key %q body %q: status %d: %s", rt.method, target, key, body, rec.Code, rec.Body.String())
		}
		if unmatched(rec) {
			return // Observation O2 (PBT.md): a path no route matches (e.g. an empty line segment) gets chi's plain-text 404/405
		}
		if rec.Body.Len() > 0 && !json.Valid(rec.Body.Bytes()) {
			t.Fatalf("%s %s: status %d with a non-JSON body %q", rt.method, target, rec.Code, rec.Body.String())
		}
	})
}
