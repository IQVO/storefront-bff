package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// The binary puts ASSISTANT_RATE_PER_MINUTE in front of both assistant
// routes (docs/adr/0011): with a rate of 1 the second feedback of one client
// is a 429 with Retry-After, and another client is still served.
func TestRunLimitsTheAssistantRoutesPerClient(t *testing.T) {
	getenv := func(k string) string {
		switch {
		case k == "PORT":
			return "0"
		case k == "ASSISTANT_RATE_PER_MINUTE":
			return "1"
		case strings.HasSuffix(k, "_URL"):
			return "http://127.0.0.1:1"
		}
		return ""
	}
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan string, 1), make(chan error, 1)
	go func() { done <- run(ctx, getenv, quietLog(), ready) }()
	addr := <-ready
	send := func(client string) (int, string) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/api/storefront/assistant/feedback",
			strings.NewReader(`{"turnId":"turn-0123456789abcdef01234567","rating":"up"}`))
		req.Header.Set("X-Forwarded-For", client)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, resp.Header.Get("Retry-After")
	}
	if code, _ := send("203.0.113.1"); code != 202 {
		t.Fatalf("first: %d", code)
	}
	if code, retry := send("203.0.113.1"); code != 429 || retry != "60" {
		t.Fatalf("second: %d Retry-After %q", code, retry)
	}
	if code, _ := send("203.0.113.2"); code != 202 {
		t.Fatalf("another client: %d", code)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not stop")
	}
}
