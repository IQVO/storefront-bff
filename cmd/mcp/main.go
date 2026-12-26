// Command mcp is the composition root of the storefront BFF's MCP server
// (docs/adr/0008-mcp-surface.md): it wires env config to the SAME outbound REST
// client and the SAME composition use cases the REST edge (cmd/api) uses
// (closed upstream allowlist, 2 s / 5 s / 15 s budgets, the per-host circuit
// breaker, MintKey), and those to the inbound MCP adapter, then serves MCP over
// Streamable HTTP (and nothing else: no stdio, no SSE endpoint of its own). It
// is a second, independent deployable alongside cmd/api.
//
// It has no database, no Kafka, no cookie and no state: every cart and order id
// is a tool argument. It never imports the REST adapter. There is NO auth of
// any kind (fleet-wide revert 2026-09-11): access control is the in-cluster
// boundary.
//
// Environment (the six upstream URLs and the budgets are read by
// internal/config exactly as cmd/api reads them):
//
//	MCP_ADDR                    listen address (default :8090)
//	STOREFRONT_WEB_URL          REQUIRED. Absolute URL of the web storefront, the base of the continue_url
//	PRODUCT_DISCOVERY_URL, DELIVERY_PROMISE_URL, SHOPPING_CART_URL, CHECKOUT_URL,
//	CUSTOMER_ORDERING_URL, PRICING_URL   REQUIRED upstream base URLs
//	BUDGET_QUERY_MS, BUDGET_COMMAND_MS, BUDGET_CONFIRM_MS   budgets in ms (default 2000 / 5000 / 15000)
//	LOG_LEVEL                   debug | info | warn | error (default info)
//	OTEL_SERVICE_NAME           service.name of spans and metrics (default storefront-bff-mcp)
//	OTEL_EXPORTER_OTLP_ENDPOINT Collector OTLP/gRPC endpoint (default telemetry.DefaultEndpoint); export never blocks
//	SERVICE_VERSION             service.version (default dev)
//	ENVIRONMENT                 deployment.environment.name (default local)
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/IQVO/storefront-bff/internal/application/errdesc"

	inboundmcp "github.com/IQVO/storefront-bff/internal/adapters/inbound/mcp"
	"github.com/IQVO/storefront-bff/internal/adapters/outbound/rest"
	"github.com/IQVO/storefront-bff/internal/adapters/outbound/telemetry"
	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/config"
)

// shutdownTimeout bounds the HTTP server's graceful drain.
const shutdownTimeout = 10 * time.Second

func main() {
	log := newLogger(os.Getenv("LOG_LEVEL"))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Getenv, log, nil)
	stop()
	if err != nil {
		log.Error("storefront-bff mcp stopped", "error", errdesc.Log(err))
		os.Exit(1)
	}
}

// newLogger builds the JSON logger; LOG_LEVEL debug|info|warn|warning|error
// (case-insensitive). The handler is wrapped so a record written with a
// span-carrying context also carries trace_id and span_id.
func newLogger(level string) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn", "warning":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(telemetry.WithTraceContext(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl})))
}

// run boots the MCP server and blocks until ctx ends. ready, when set, receives
// the listen address once the server accepts connections.
func run(ctx context.Context, getenv func(string) string, log *slog.Logger, ready chan<- string) error {
	slog.SetDefault(log)
	cfg, err := config.LoadMCP(getenv)
	if err != nil {
		return err
	}
	// Telemetry comes up before the router is built (otelchimetric binds the
	// global MeterProvider at construction) and is flushed LAST.
	tel := loadTelemetryEnv(getenv)
	flushTelemetry, err := startTelemetry(log, tel)
	if err != nil {
		return err
	}
	defer flushTelemetry()
	up, err := rest.New(cfg.Upstreams)
	if err != nil {
		return err
	}
	gw := usecases.NewGateway(up, cfg.Budgets)
	deps := inboundmcp.Deps{Shop: gw, WebURL: cfg.WebURL}
	srv := &http.Server{
		Handler:           newRouter(inboundmcp.Handler(inboundmcp.NewServer(deps)), log, tel.serviceName),
		ReadHeaderTimeout: 5 * time.Second,
	}
	// ListenConfig.Listen carries the run context so the listener respects
	// cancellation instead of leaking a socket on shutdown (noctx).
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", cfg.Addr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	log.Info("storefront-bff mcp listening (Streamable HTTP)", "addr", ln.Addr().String(),
		"version", getenv("SERVICE_VERSION"), "environment", getenv("ENVIRONMENT"))
	if ready != nil {
		ready <- ln.Addr().String()
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil {
		return err
	}
	if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
