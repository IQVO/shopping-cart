package kafka_test

import (
	"encoding/json"
	"errors"
	"testing"

	kafkaconsumer "github.com/IQVO/shopping-cart/internal/adapters/inbound/kafka"
)

var fuzzedTypes = []string{
	kafkaconsumer.TypeCatalogItemCreated, kafkaconsumer.TypeCatalogItemDiscontinued,
	kafkaconsumer.TypeItemPriceChanged, kafkaconsumer.TypeItemPriceWithdrawn,
	kafkaconsumer.TypeChargeScheduleChanged, kafkaconsumer.TypeTaxTableChanged,
	kafkaconsumer.TypeCheckoutCompleted,
	"com.retailnetwork.somebody.else.Unrelated",
}

// FuzzConsumersHandleEventData drives the real use cases (in-memory store, one OPEN cart) with a
// well-formed CloudEvent around ANY data payload: it never panics and, with never-failing fakes,
// the outcome is handled (nil) or classified poison (dead-lettered at once). A transient error here
// would make the run loop retry a message that can never succeed.
func FuzzConsumersHandleEventData(f *testing.F) {
	f.Add(uint8(0), []byte(`{"catalogItemId":"sku-1"}`))
	f.Add(uint8(2), []byte(`{"catalogItemId":"sku-1","currency":"USD","effectivePriceMinor":1000,"version":1}`))
	f.Add(uint8(3), []byte(`{"catalogItemId":"sku-1","version":2}`))
	f.Add(uint8(4), []byte(`{"version":1,"tiers":[{"tier":"NEXT_DAY","chargeMinor":500,"freeOverMinor":0}]}`))
	f.Add(uint8(5), []byte(`{"version":1,"bands":[{"postalPrefixFrom":"700","postalPrefixTo":"799","rateBasisPoints":1000}]}`))
	f.Add(uint8(6), []byte(`{"cartId":"cart-1","sessionId":"sess-1"}`))
	f.Add(uint8(2), []byte(`{"effectivePriceMinor":-1}`))
	f.Add(uint8(5), []byte(`null`))
	f.Fuzz(func(t *testing.T, typeIdx uint8, data []byte) {
		w := newWorld(t)
		typ := fuzzedTypes[int(typeIdx)%len(fuzzedTypes)]
		env := map[string]any{
			"specversion": "1.0", "id": "ev-1", "source": "/fuzz", "type": typ, "subject": cartID,
			"time": "2026-10-25T10:00:00Z", "datacontenttype": "application/json",
		}
		if json.Valid(data) {
			env["data"] = json.RawMessage(data)
		} else {
			env["data"] = string(data)
		}
		raw, err := json.Marshal(env)
		if err != nil {
			t.Skip()
		}
		if err := w.consumerFor("fuzz").HandleMessage(t.Context(), raw); err != nil && !errors.Is(err, kafkaconsumer.ErrPoison) {
			t.Fatalf("a retryable error %v for %s data %q", err, typ, data)
		}
	})
}

// FuzzConsumersHandleRawMessage: any bytes on the topic never panic a consumer and are skipped (nil).
func FuzzConsumersHandleRawMessage(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`not json`))
	f.Add([]byte{0x00, 0xff, '{'})
	f.Add(event("e1", kafkaconsumer.TypeCheckoutCompleted, map[string]any{"cartId": cartID, "sessionId": "s"}))
	f.Fuzz(func(t *testing.T, raw []byte) {
		w := newWorld(t)
		if err := w.consumerFor("fuzz").HandleMessage(t.Context(), raw); err != nil && !errors.Is(err, kafkaconsumer.ErrPoison) {
			t.Fatalf("returned %v for raw %q", err, raw)
		}
	})
}
