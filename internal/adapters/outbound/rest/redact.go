package rest

import (
	"context"
	"net/http"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

type queryKey struct{}

// tracedTransport wraps inner in an otelhttp client span that never sees the
// query string. otelhttp records url.full, and upstream queries carry the
// shopper's e-mail (login) and free search text. The query is set aside before
// the span starts and put back right below it.
func tracedTransport(inner http.RoundTripper) http.RoundTripper {
	traced := otelhttp.NewTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if q, ok := req.Context().Value(queryKey{}).(string); ok {
			req = req.Clone(req.Context())
			req.URL.RawQuery = q
		}
		return inner.RoundTrip(req)
	}))
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.RawQuery != "" {
			req = req.Clone(context.WithValue(req.Context(), queryKey{}, req.URL.RawQuery))
			req.URL.RawQuery = ""
		}
		return traced.RoundTrip(req)
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
