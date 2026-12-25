package mcp_test

import (
	"context"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	inboundmcp "github.com/IQVO/shopping-cart/internal/adapters/inbound/mcp"
	"github.com/IQVO/shopping-cart/internal/adapters/outbound/memory"
)

// Each tool call is one span, and a tool error is recorded on it.
func TestToolCallEmitsOneSpanAndRecordsErrors(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(previous) })

	clock := memory.NewClock(t0)
	_, readOnly, _ := newDeps(memory.NewStore(clock), clock)
	ctx := context.Background()
	serverSide, clientSide := sdk.NewInMemoryTransports()
	serverSession, err := inboundmcp.NewServer(readDeps(readOnly)).Connect(ctx, serverSide, nil)
	must(t, err)
	t.Cleanup(func() { _ = serverSession.Close() })
	session, err := sdk.NewClient(&sdk.Implementation{Name: "t", Version: "1"}, nil).Connect(ctx, clientSide, nil)
	must(t, err)
	t.Cleanup(func() { _ = session.Close() })

	_, err = session.CallTool(ctx, &sdk.CallToolParams{Name: "list_shopper_carts", Arguments: map[string]any{"shopperId": "nobody"}})
	must(t, err)
	_, err = session.CallTool(ctx, &sdk.CallToolParams{Name: "get_cart", Arguments: map[string]any{"cartId": "missing"}})
	must(t, err)

	spans := rec.Ended()
	if len(spans) != 2 {
		t.Fatalf("spans = %d, want 2", len(spans))
	}
	if spans[0].Name() != "mcp.tool list_shopper_carts" || spans[0].Status().Code == codes.Error {
		t.Errorf("first span = %s %v", spans[0].Name(), spans[0].Status())
	}
	if spans[1].Name() != "mcp.tool get_cart" || spans[1].Status().Code != codes.Error || len(spans[1].Events()) == 0 {
		t.Errorf("second span = %s %v events=%d", spans[1].Name(), spans[1].Status(), len(spans[1].Events()))
	}
}
