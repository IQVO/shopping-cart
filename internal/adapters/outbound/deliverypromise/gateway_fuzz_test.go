package deliverypromise_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/IQVO/shopping-cart/internal/adapters/outbound/deliverypromise"
	"github.com/IQVO/shopping-cart/internal/application/ports"
	"github.com/IQVO/shopping-cart/internal/domain/cart"
)

// fuzzTransport answers every request in-process (no listener: a fuzz run makes millions of calls).
type fuzzTransport struct {
	status int
	body   string
}

func (f fuzzTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		_ = r.Body.Close()
	}
	return &http.Response{StatusCode: f.status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(f.body)), Request: r}, nil
}

// FuzzQuoteAnswer feeds ANY status and body as delivery-promise's answer to POST /delivery-quotes (the
// only untrusted bytes this context reads over HTTP). Never a panic. A 4xx is ErrQuoteRejected; a
// 5xx, any other non-2xx status and an undecodable 2xx body are ErrDeliveryPromiseUnavailable; a
// decodable 2xx is a quote whose groups are ascending and unique, whose line numbers name cart lines
// (1-based, at most once per group), whose instants are UTC and whose QuotedAt is set.
func FuzzQuoteAnswer(f *testing.F) {
	raw, err := os.ReadFile("testdata/quote-response.example.json")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(200, string(raw))
	f.Add(200, `{"offers":[{"offerId":"o1","groupNo":1,"tier":"STANDARD","state":"QUOTED","lines":[{"catalogItemId":"sku-1"}],"window":{"earliest":"2026-10-27T00:00:00Z","latest":"2026-10-28T00:00:00Z","timeZone":"America/Sao_Paulo"},"expiresAt":"2026-10-25T14:00:00-03:00","quotedAt":"2026-10-25T13:00:00+01:00"}]}`)
	f.Add(200, `{"unavailable":[{"tier":"SAME_DAY","constraint":"PAST_ORDER_DEADLINE","groupNo":2}]}`)
	f.Add(200, `{"offers":[{"groupNo":-1,"window":{"timeZone":"Not/AZone"}}]}`)
	f.Add(200, `{}}`)
	f.Add(422, `{"type":"/problems/validation","detail":"bad"}`)
	f.Add(503, ``)
	f.Add(302, `x`)
	f.Fuzz(func(t *testing.T, status int, body string) {
		if status < 100 || status > 999 {
			status = 200 + (status%800+800)%800
		}
		client := &http.Client{Transport: fuzzTransport{status: status, body: body}, Timeout: time.Second}
		g := deliverypromise.New("http://delivery-promise.test/", client, func() time.Time { return fixedNow })
		q, err := g.Quote(context.Background(), "key-1", "787", cartLines)
		switch {
		case status >= 400 && status < 500:
			if !errors.Is(err, ports.ErrQuoteRejected) {
				t.Fatalf("status %d: error = %v, want ErrQuoteRejected", status, err)
			}
		case status < 200 || status >= 300:
			if !errors.Is(err, ports.ErrDeliveryPromiseUnavailable) {
				t.Fatalf("status %d: error = %v, want ErrDeliveryPromiseUnavailable", status, err)
			}
		case err != nil:
			if !errors.Is(err, ports.ErrDeliveryPromiseUnavailable) {
				t.Fatalf("2xx: error = %v, want ErrDeliveryPromiseUnavailable for an undecodable body", err)
			}
		default:
			checkFuzzedQuote(t, q)
		}
	})
}

func checkFuzzedQuote(t *testing.T, q cart.DeliveryQuote) {
	t.Helper()
	if q.QuotedAt.IsZero() || q.QuotedAt.Location() != time.UTC {
		t.Fatalf("QuotedAt = %v, want a UTC instant", q.QuotedAt)
	}
	last := 0
	for i, g := range q.Groups {
		if i > 0 && g.GroupNo <= last {
			t.Fatalf("groups not ascending and unique: %+v", q.Groups)
		}
		last = g.GroupNo
		checkFuzzedGroup(t, g)
	}
}

func checkFuzzedGroup(t *testing.T, g cart.QuoteGroup) {
	t.Helper()
	seenLine := map[int]bool{}
	for _, n := range g.LineNos {
		if n < 1 || n > len(cartLines) || seenLine[n] {
			t.Fatalf("group %d: line numbers %v do not name cart lines once each", g.GroupNo, g.LineNos)
		}
		seenLine[n] = true
	}
	for _, o := range g.Offers {
		if o.GroupNo != g.GroupNo || o.ExpiresAt.Location() != time.UTC {
			t.Fatalf("offer %+v filed under group %d (or not in UTC)", o, g.GroupNo)
		}
		if _, err := time.Parse(cart.DateLayout, o.DeliverByEarliest); err != nil {
			t.Fatalf("offer %+v: deliverByEarliest is not a date", o)
		}
	}
}
