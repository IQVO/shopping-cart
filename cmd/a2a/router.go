package main

import (
	"log/slog"
	"net/http"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/go-chi/chi/v5"

	"github.com/IQVO/shopping-cart/internal/adapters/httpobs"
	inbounda2a "github.com/IQVO/shopping-cart/internal/adapters/inbound/a2a"
	"github.com/IQVO/shopping-cart/internal/application/usecases"
)

// newAgent composes the A2A surface over the cart read side: the SAME GetCart
// and ListCarts use cases the REST GETs use, the Agent Card advertising
// agentURL, and the HTTP router around them. The adapter never writes, so no
// outbox, unit of work, quoter or id generator is wired, and it calls no other
// context.
func newAgent(deps usecases.Deps, agentURL, version string, logger *slog.Logger, serviceName string) http.Handler {
	agent := inbounda2a.Deps{GetCart: usecases.GetCart{Deps: deps}, ListCarts: usecases.ListCarts{Deps: deps}}
	card := inbounda2a.Card(inbounda2a.Config{AgentURL: agentURL, Version: version})
	return newRouter(inbounda2a.Handler(inbounda2a.NewExecutor(agent)), card, logger, serviceName)
}

// newRouter wraps the A2A handler in the process's HTTP surface:
//
//   - GET /healthz answers 200 {"status":"ok"}, so the Kubernetes probes
//     (charts/.../a2a-deployment.yaml) have a cheap target. A2A is
//     unauthenticated by decision, so probes need no credentials, and the
//     route leaks no skill, resource or state.
//   - The Agent Card is served at the well-known path
//     /.well-known/agent-card.json (the discovery contract, ADR 0006).
//   - The JSON-RPC endpoint is mounted at BOTH "/" (the canonical root) and
//     "/a2a" (the fleet's <CTX>_A2A_ENDPOINT convention).
//
// The middleware chain is httpobs.UseObservability, the same as the REST and
// MCP routers. telemetry.Setup must have run before this call.
func newRouter(a2aHandler http.Handler, card *a2a.AgentCard, logger *slog.Logger, serviceName string) http.Handler {
	r := chi.NewRouter()
	httpobs.UseObservability(r, r, serviceName, logger)
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	r.Handle(a2asrv.WellKnownAgentCardPath, a2asrv.NewStaticAgentCardHandler(card))
	r.Handle("/a2a", a2aHandler)
	r.Mount("/", a2aHandler)
	return r
}
