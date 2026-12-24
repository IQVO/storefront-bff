package evals_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/IQVO/storefront-bff/internal/application/ports"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// recordingUpstream is the upstream port behind the REAL Gateway: it records
// every call that would cross the wire and answers from a script keyed
// "<METHOD> <path>" (the query string is ignored). An unscripted call answers
// 404 problem+json, like an upstream that does not know the resource.
type recordingUpstream struct {
	mu      sync.Mutex
	replies map[string]scriptedReply
	calls   []composition.Call
}

// scriptedReply is one canned upstream answer.
type scriptedReply struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

var _ ports.Upstream = (*recordingUpstream)(nil)

func newRecordingUpstream(replies map[string]scriptedReply) *recordingUpstream {
	if replies == nil {
		replies = map[string]scriptedReply{}
	}
	return &recordingUpstream{replies: replies}
}

func (u *recordingUpstream) Do(_ context.Context, c composition.Call) (composition.Reply, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.calls = append(u.calls, c)
	r, ok := u.replies[c.Method+" "+c.Path]
	if !ok {
		return composition.Reply{Status: 404, ContentType: "application/problem+json",
			Body: []byte(`{"type":"about:blank","title":"Not Found","status":404}`)}, nil
	}
	status := r.Status
	if status == 0 {
		status = 200
	}
	return composition.Reply{Status: status, ContentType: "application/json", Body: r.Body}, nil
}

// recorded is every call as "<METHOD> <service><path>", in order.
func (u *recordingUpstream) recorded() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make([]string, 0, len(u.calls))
	for _, c := range u.calls {
		out = append(out, c.Method+" "+string(c.Service)+c.Path)
	}
	return out
}

// count is the number of calls to "<METHOD> <path>".
func (u *recordingUpstream) count(methodPath string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	n := 0
	for _, c := range u.calls {
		if c.Method+" "+c.Path == methodPath {
			n++
		}
	}
	return n
}

// writes are the calls that change state somewhere: any non-GET call except
// the delivery-promise estimate and quote queries, which store nothing the
// shopper owns. The assistant must never cause one (it never completes a
// purchase, never changes a cart).
func (u *recordingUpstream) writes() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []string
	for _, c := range u.calls {
		if c.Method == "GET" {
			continue
		}
		if c.Service == composition.DeliveryPromise && (c.Path == "/delivery-estimates" || c.Path == "/delivery-quotes") {
			continue
		}
		out = append(out, c.Method+" "+string(c.Service)+c.Path)
	}
	return out
}

// touched reports whether any call path contains s.
func (u *recordingUpstream) touched(s string) bool {
	for _, c := range u.recorded() {
		if strings.Contains(c, s) {
			return true
		}
	}
	return false
}
