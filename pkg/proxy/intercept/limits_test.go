package intercept

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/oklog/ulid"

	"github.com/lorenzocamilli/lynx/pkg/limits"
	"github.com/lorenzocamilli/lynx/pkg/proxy"
)

type countedBody struct {
	io.Reader
	closed bool
	reads  int
}

func (b *countedBody) Read(p []byte) (int, error) { b.reads++; return b.Reader.Read(p) }
func (b *countedBody) Close() error               { b.closed = true; return nil }

func TestOversizedInspectionFailsClosed(t *testing.T) {
	for _, response := range []bool{false, true} {
		svc := NewService(Config{RequestsEnabled: true, ResponsesEnabled: true})
		req := httptest.NewRequest(http.MethodPost, "http://example.com", nil)
		req = req.WithContext(proxy.WithRequestID(req.Context(), ulid.ULID{1}))
		body := &countedBody{Reader: strings.NewReader(strings.Repeat("a", limits.BodyBytes+1))}
		var err error
		if response {
			res := &http.Response{Request: req, Body: body, Header: make(http.Header)}
			err = svc.ResponseModifier(func(*http.Response) error { t.Error("oversized response forwarded as a partial body"); return nil })(res)
		} else {
			req.Body = body
			svc.RequestModifier(func(*http.Request) { t.Error("oversized request forwarded as a partial body") })(req)
			err = req.Context().Err()
		}
		if err == nil || !body.closed || len(svc.Items()) != 0 {
			t.Fatalf("error=%v closed=%v queued=%d", err, body.closed, len(svc.Items()))
		}
	}
}

func TestCanceledInspectionDoesNotRead(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req := httptest.NewRequest(http.MethodPost, "http://example.com", nil)
	req = req.WithContext(proxy.WithRequestID(ctx, ulid.ULID{1}))
	body := &countedBody{Reader: strings.NewReader("unread")}
	req.Body = body
	svc := NewService(Config{RequestsEnabled: true})
	if _, err := svc.InterceptRequest(req.Context(), req); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if body.reads != 0 {
		t.Fatal("read canceled body")
	}
}

func TestPendingQueueBudgets(t *testing.T) {
	svc := NewService(Config{RequestsEnabled: true})
	for i := range limits.PendingItems {
		svc.requests[ulid.ULID{byte(i + 1)}] = &Request{snapshot: &requestSnapshot{}}
	}
	req := httptest.NewRequest(http.MethodGet, "http://example.com", nil)
	req = req.WithContext(proxy.WithRequestID(req.Context(), ulid.ULID{100}))
	if _, err := svc.InterceptRequest(req.Context(), req); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("got %v", err)
	}
	svc.requests = map[ulid.ULID]*Request{}
	// Share a backing slice: this tests accounting without allocating many copies.
	body := make([]byte, limits.BodyBytes)
	for i := range 6 {
		svc.requests[ulid.ULID{byte(i + 1)}] = &Request{snapshot: &requestSnapshot{body: body}}
	}
	if svc.canAdmit(limits.BodyBytes) {
		t.Fatal("admitted bodies over byte budget")
	}
	if !svc.canAdmit(1) {
		t.Fatal("rejected a body within the byte budget")
	}
	svc.responses[ulid.ULID{100}] = &Response{snapshot: &responseSnapshot{body: body, request: &requestSnapshot{body: body}}}
	if svc.canAdmit(1) {
		t.Fatal("response-associated request bodies were not counted")
	}
}
