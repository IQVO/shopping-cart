package mcp_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

var fuzzedTools = []string{"get_cart", "list_shopper_carts"}

// FuzzToolArguments calls each read tool with arbitrary typed argument values over the seeded
// server: never a panic and never a protocol error; the answer is a structured result or an
// isError result whose text starts with a known problem slug (never the internal-error class,
// because the store cannot fail here).
func FuzzToolArguments(f *testing.F) {
	f.Add(uint8(0), "cart-1", "shopper-1", "OPEN", 20)
	f.Add(uint8(1), "", "shopper-1", "", 0)
	f.Add(uint8(1), "x", "shopper-1", "BOGUS", 101)
	f.Add(uint8(1), "x", "s\x00", "", -1)
	f.Add(uint8(0), "a\x00b", "", "", 0)
	f.Fuzz(func(t *testing.T, toolIdx uint8, cartID, shopperID, state string, limit int) {
		h := newHarness(t)
		name := fuzzedTools[int(toolIdx)%len(fuzzedTools)]
		args := map[string]any{"cartId": cartID}
		if name == "list_shopper_carts" {
			args = map[string]any{"shopperId": shopperID, "state": state, "limit": limit}
		}
		res := call(t, h.session, name, args)
		if !res.IsError {
			if res.StructuredContent == nil {
				t.Fatalf("%s %v: success without structured content", name, args)
			}
			return
		}
		got := text(res)
		if strings.HasPrefix(got, "internal-error") || !strings.Contains(got, ": ") {
			t.Fatalf("%s %v: unexpected error class %q", name, args, got)
		}
	})
}

// FuzzToolRawArguments sends arbitrary bytes as the tool arguments: a protocol or tool error is
// fine, a panic, a hang or a success carrying an internal error is not.
func FuzzToolRawArguments(f *testing.F) {
	for _, s := range []string{`{}`, `{"cartId":"cart-1"}`, `null`, `[]`, `"x"`, `{"cartId":1}`, `{"shopperId":"s","limit":"x"}`, `{"cartId":"a"`} {
		f.Add(uint8(0), []byte(s))
		f.Add(uint8(1), []byte(s))
	}
	f.Fuzz(func(t *testing.T, toolIdx uint8, raw []byte) {
		h := newHarness(t)
		name := fuzzedTools[int(toolIdx)%len(fuzzedTools)]
		res, err := h.session.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: json.RawMessage(raw)})
		if err != nil || res == nil {
			return
		}
		if res.IsError && strings.HasPrefix(text(res), "internal-error") {
			t.Fatalf("%s %q: internal error for client input: %s", name, raw, text(res))
		}
	})
}
