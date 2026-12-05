package intercept_test

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/oklog/ulid"
	"go.uber.org/zap"

	"github.com/lorenzocamilli/lynx/pkg/proxy"
	"github.com/lorenzocamilli/lynx/pkg/proxy/intercept"
)

var ulidEntropy = rand.Reader

// waitForPendingItem polls svc.Items() (the same public, mutex-guarded
// snapshot the GraphQL layer uses) until the request/response modifier
// goroutine under test has actually registered its item, instead of
// guessing a fixed sleep duration. Each subtest using this uses its own
// freshly-constructed *intercept.Service, so "at least one pending item"
// unambiguously means "our goroutine got there".
func waitForPendingItem(t *testing.T, svc *intercept.Service) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for {
		if len(svc.Items()) > 0 {
			return
		}

		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the intercepted item to be registered")
		}

		time.Sleep(time.Millisecond)
	}
}

func TestRequestModifier(t *testing.T) {
	t.Parallel()

	t.Run("modify request that's not found", func(t *testing.T) {
		t.Parallel()

		logger, _ := zap.NewDevelopment()
		svc := intercept.NewService(intercept.Config{
			Logger:           logger.Sugar(),
			RequestsEnabled:  true,
			ResponsesEnabled: false,
		})

		reqID := ulid.MustNew(ulid.Timestamp(time.Now()), ulidEntropy)

		err := svc.ModifyRequest(reqID, nil, nil)
		if !errors.Is(err, intercept.ErrRequestNotFound) {
			t.Fatalf("expected `intercept.ErrRequestNotFound`, got: %v", err)
		}
	})

	t.Run("modify request that's done", func(t *testing.T) {
		t.Parallel()

		logger, _ := zap.NewDevelopment()
		svc := intercept.NewService(intercept.Config{
			Logger:           logger.Sugar(),
			RequestsEnabled:  true,
			ResponsesEnabled: false,
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		req := httptest.NewRequest("GET", "https://example.com/foo", nil)
		reqID := ulid.MustNew(ulid.Timestamp(time.Now()), ulidEntropy)
		*req = *req.WithContext(ctx)
		*req = *req.WithContext(proxy.WithRequestID(req.Context(), reqID))

		// Prepare edits before transferring the live request to the modifier.
		modReq := req.Clone(req.Context())
		modReq.Header.Set("X-Foo", "bar")
		next := func(req *http.Request) {}
		done := make(chan struct{})
		go func() {
			defer close(done)
			svc.RequestModifier(next)(req)
		}()
		defer func() { cancel(); <-done }()

		// Poll instead of guessing a fixed sleep duration, so cancel() can't
		// fire before the request is even registered.
		waitForPendingItem(t, svc)
		cancel()

		// Cleanup can remove the item before this lookup (NotFound), or
		// cancellation can be detected during mutation (Done). Both reject
		// forwarding a cancelled request.
		err := svc.ModifyRequest(reqID, modReq, nil)
		if !errors.Is(err, intercept.ErrRequestDone) && !errors.Is(err, intercept.ErrRequestNotFound) {
			t.Fatalf("expected `intercept.ErrRequestDone` or `intercept.ErrRequestNotFound`, got: %v", err)
		}
	})

	t.Run("modify intercepted request", func(t *testing.T) {
		t.Parallel()

		req := httptest.NewRequest("GET", "https://example.com/foo", nil)
		req.Header.Set("X-Foo", "foo")

		reqID := ulid.MustNew(ulid.Timestamp(time.Now()), ulidEntropy)
		*req = *req.WithContext(proxy.WithRequestID(req.Context(), reqID))

		modReq := req.Clone(context.Background())
		modReq.Header.Set("X-Foo", "bar")

		logger, _ := zap.NewDevelopment()
		svc := intercept.NewService(intercept.Config{
			Logger:           logger.Sugar(),
			RequestsEnabled:  true,
			ResponsesEnabled: false,
		})

		var got *http.Request

		next := func(req *http.Request) {
			got = req.Clone(context.Background())
		}

		var wg sync.WaitGroup
		wg.Add(1)

		go func() {
			svc.RequestModifier(next)(req)
			wg.Done()
		}()

		waitForPendingItem(t, svc)

		err := svc.ModifyRequest(reqID, modReq, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		wg.Wait()

		if got == nil {
			t.Fatal("expected `got` not to be nil")
		}

		if exp := "bar"; exp != got.Header.Get("X-Foo") {
			t.Fatalf("incorrect modified request header value (expected: %v, got: %v)", exp, got.Header.Get("X-Foo"))
		}
	})
}

func TestResponseModifier(t *testing.T) {
	t.Parallel()

	t.Run("modify response that's not found", func(t *testing.T) {
		t.Parallel()

		logger, _ := zap.NewDevelopment()
		svc := intercept.NewService(intercept.Config{
			Logger:           logger.Sugar(),
			RequestsEnabled:  false,
			ResponsesEnabled: true,
		})

		reqID := ulid.MustNew(ulid.Timestamp(time.Now()), ulidEntropy)

		err := svc.ModifyResponse(reqID, nil)
		if !errors.Is(err, intercept.ErrRequestNotFound) {
			t.Fatalf("expected `intercept.ErrRequestNotFound`, got: %v", err)
		}
	})

	t.Run("modify response of request that's done", func(t *testing.T) {
		t.Parallel()

		logger, _ := zap.NewDevelopment()
		svc := intercept.NewService(intercept.Config{
			Logger:           logger.Sugar(),
			RequestsEnabled:  false,
			ResponsesEnabled: true,
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		req := httptest.NewRequest("GET", "https://example.com/foo", nil)
		reqID := ulid.MustNew(ulid.Timestamp(time.Now()), ulidEntropy)
		*req = *req.WithContext(ctx)
		*req = *req.WithContext(proxy.WithRequestID(req.Context(), reqID))

		res := &http.Response{
			Request: req,
			Header:  make(http.Header),
		}
		res.Header.Add("X-Foo", "foo")

		modRes := *res
		modRes.Header = make(http.Header)
		modRes.Header.Set("X-Foo", "bar")

		var modErr error
		var wg sync.WaitGroup
		wg.Add(1)

		next := func(res *http.Response) error { return nil }
		go func() {
			defer wg.Done()
			modErr = svc.ResponseModifier(next)(res)
		}()

		waitForPendingItem(t, svc)
		cancel()

		// As with requests, cancellation may be detected either during
		// lookup or during mutation; both outcomes reject forwarding.
		err := svc.ModifyResponse(reqID, &modRes)
		if !errors.Is(err, intercept.ErrRequestDone) && !errors.Is(err, intercept.ErrRequestNotFound) {
			t.Fatalf("expected `intercept.ErrRequestDone` or `intercept.ErrRequestNotFound`, got: %v", err)
		}

		wg.Wait()

		if !errors.Is(modErr, context.Canceled) {
			t.Fatalf("expected `context.Canceled`, got: %v", modErr)
		}
	})

	t.Run("modify intercepted response", func(t *testing.T) {
		t.Parallel()

		req := httptest.NewRequest("GET", "https://example.com/foo", nil)
		req.Header.Set("X-Foo", "foo")

		reqID := ulid.MustNew(ulid.Timestamp(time.Now()), ulidEntropy)
		*req = *req.WithContext(proxy.WithRequestID(req.Context(), reqID))

		res := &http.Response{
			Request: req,
			Header:  make(http.Header),
		}
		res.Header.Add("X-Foo", "foo")

		modRes := *res
		modRes.Header = make(http.Header)
		modRes.Header.Set("X-Foo", "bar")

		logger, _ := zap.NewDevelopment()
		svc := intercept.NewService(intercept.Config{
			Logger:           logger.Sugar(),
			RequestsEnabled:  false,
			ResponsesEnabled: true,
		})

		var gotHeader string

		var next proxy.ResponseModifyFunc = func(res *http.Response) error {
			gotHeader = res.Header.Get("X-Foo")
			return nil
		}

		var modErr error
		var wg sync.WaitGroup
		wg.Add(1)

		go func() {
			modErr = svc.ResponseModifier(next)(res)
			wg.Done()
		}()

		waitForPendingItem(t, svc)

		err := svc.ModifyResponse(reqID, &modRes)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		wg.Wait()

		if modErr != nil {
			t.Fatalf("unexpected error: %v", modErr)
		}

		if exp := "bar"; exp != gotHeader {
			t.Fatalf("incorrect modified request header value (expected: %v, got: %v)", exp, gotHeader)
		}
	})
}
