# ADR 0012: Fleet observability standard v2

## Status

Accepted (2026-12-25). Extends ADR 0005.

## Context

ADR 0005 gave `cmd/api` structured logs, traces and one business counter. The
fleet standard v2 (reference: order-management ADR 0059) applies to every
deployable, and an audit found gaps: `cmd/a2a` had no HTTP chain, `/readyz` was
traced and measured, Postgres and the delivery-promise call produced no spans,
publishing had no producer span, MCP tool calls had none, and the chart never
rendered `ENVIRONMENT`.

## Decision

1. **One HTTP chain** in `internal/adapters/httpobs`, used by the REST, MCP and
   A2A routers: RequestID, otelchi span, request duration and active requests,
   request log, Recoverer. `/healthz` and `/readyz` are excluded from all of
   them. The access log moved there from `inbound/requestlog` unchanged (status
   levels, `unmatched` instead of a raw path).
2. **Outbound HTTP** to delivery-promise goes through
   `otelhttp.NewTransport`.
3. **Postgres**: every pool has the `otelpgx` tracer (statement text, never
   bound values) and reports pool statistics.
4. **Kafka**: the relay starts one `kafka.publish <topic>` producer span per
   message, a child of the context stored in the outbox row, and sends that
   span's context. A dead-letter publish has its own producer span and keeps the
   original headers. A consumer's failure log lines carry the failed attempt's
   span.
5. **MCP and A2A**: one span per tool call (`mcp.tool <name>`) and known skill,
   with errors recorded.
6. **Chart**: `environment` renders `ENVIRONMENT` for every component.

## Consequences

- A request can be followed through Postgres, delivery-promise, the outbox
  publish and the consumers in one trace.
- Consumer spans are now children of the producer span, not of the request span
  directly.
- A query outside any span (outbox polling, boot) produces no span.
- A sweep run by a scheduler has no parent span, so its events start their trace
  at the publish.
- Fitness tests refuse an unwrapped JSON log handler and an untraced pgxpool.
