package main

import (
	"log/slog"
	"net/http"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/riandyrn/otelchi"
	otelchimetric "github.com/riandyrn/otelchi/metric"

	inbounda2a "github.com/IQVO/storefront-bff/internal/adapters/inbound/a2a"
	"github.com/IQVO/storefront-bff/internal/adapters/inbound/requestlog"
)

// newAgent composes the A2A surface over the shop use cases: the SAME ones the REST
// edge and the MCP server use, the Agent Card advertising agentURL, and the HTTP
// router around them.
func newAgent(deps inbounda2a.Deps, agentURL, version string, logger *slog.Logger, serviceName string) http.Handler {
	card := inbounda2a.Card(inbounda2a.Config{AgentURL: agentURL, Version: version})
	return newRouter(inbounda2a.Handler(inbounda2a.NewExecutor(deps)), card, logger, serviceName)
}

// newRouter wraps the A2A handler in a small chi router so the binary is deployable
// behind Kubernetes probes:
//
//   - GET /healthz and GET /readyz answer 200 {"status":"ok"}. The process holds no
//     connection of its own to warm: an upstream that is down is answered per call
//     (a 503 upstream-unavailable problem in the skill answer) and the breaker below
//     the gateway fails fast, so readiness never depends on it.
//   - The Agent Card is served at the well-known path /.well-known/agent-card.json.
//   - The JSON-RPC endpoint is mounted at BOTH "/" (the canonical root the Agent Router
//     rewrites to) and "/a2a" (the fleet's A2A endpoint convention).
//
// The middleware order is the fleet observability standard, identical to cmd/api and
// cmd/mcp: RequestID, otelchi (server span named after the route pattern), the
// request-duration histogram, RequestLogger (method, route pattern, status, duration:
// never a body), Recoverer. telemetry.Setup must have run before this call. No auth
// middleware is ever added here.
func newRouter(a2aHandler http.Handler, card *a2a.AgentCard, logger *slog.Logger, serviceName string) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	// Probe endpoints (/healthz) fire every few seconds per pod; excluding them
	// from otelchi spans and the otelchimetric RED histogram keeps dashboards and
	// traces free of health-check noise.
	r.Use(otelchi.Middleware(serviceName, otelchi.WithChiRoutes(r),
		otelchi.WithFilter(func(r *http.Request) bool { return r.URL.Path != "/healthz" })))
	requestDuration := otelchimetric.NewServerRequestDuration(otelchimetric.NewBaseConfig(serviceName))
	r.Use(func(next http.Handler) http.Handler {
		instrumented := requestDuration(next)
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/healthz" {
				next.ServeHTTP(w, req)
				return
			}
			instrumented.ServeHTTP(w, req)
		})
	})
	r.Use(requestlog.RequestLogger(logger))
	r.Use(middleware.Recoverer)
	ok := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}
	r.Get("/healthz", ok)
	r.Get("/readyz", ok)
	r.Handle(a2asrv.WellKnownAgentCardPath, a2asrv.NewStaticAgentCardHandler(card))
	r.Mount("/a2a", a2aHandler)
	r.Mount("/", a2aHandler)
	return r
}
