package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/lorenzocamilli/lynx/pkg/proxy"
	"github.com/lorenzocamilli/lynx/pkg/proxy/intercept"
	"github.com/lorenzocamilli/lynx/pkg/reqlog"
)

// serverRuntime owns serving and ordered teardown after setup succeeds.
// A timeout returns to the caller, but leaves database closure to the cleanup
// goroutine after all producers/writers exit; it never closes a live repository.
type serverRuntime struct {
	server    *http.Server
	proxy     *proxy.Proxy
	intercept *intercept.Service
	logs      *reqlog.Service
	closeDB   func() error
	timeout   time.Duration
}

func (app serverRuntime) serve(ctx context.Context, listener net.Listener) error {
	defer listener.Close()
	requestCtx, cancelRequests := context.WithCancel(ctx)
	defer cancelRequests()
	app.server.BaseContext = func(net.Listener) context.Context { return requestCtx }

	// Shutdown's normal connection tracking excludes hijacks and its timeout
	// does not prove handlers exited. This gate also covers admin DB operations.
	var mu sync.Mutex
	var stopping bool
	var handlers sync.WaitGroup
	handler := app.server.Handler
	app.server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		if stopping {
			mu.Unlock()
			http.Error(w, "server is shutting down", http.StatusServiceUnavailable)
			return
		}
		handlers.Add(1)
		mu.Unlock()
		defer handlers.Done()
		handler.ServeHTTP(w, r)
	})

	served := make(chan error, 1)
	go func() { served <- app.server.Serve(listener) }()
	var serveErr error
	select {
	case err := <-served:
		if ctx.Err() == nil {
			serveErr = fmt.Errorf("HTTP server stopped unexpectedly: %w", err)
		}
	case <-ctx.Done():
	}

	mu.Lock()
	stopping = true
	mu.Unlock()
	cancelRequests()
	app.intercept.Shutdown()

	timeout := app.timeout
	if timeout <= 0 {
		timeout = shutdownTimeout
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	networkDone := make(chan error, 1)
	go func() { networkDone <- app.server.Shutdown(shutdownCtx) }()
	cleanupDone := make(chan error, 1)
	go func() { //nolint:gosec // G118: teardown must outlive canceled requests; repository closure waits for every producer/writer.
		proxyErr := app.proxy.Shutdown(context.Background())
		handlers.Wait()
		writeErr := app.logs.Shutdown(context.Background())
		cleanupDone <- errors.Join(proxyErr, writeErr, app.closeDB())
	}()

	var networkErr, cleanupErr error
	for networkDone != nil || cleanupDone != nil {
		select {
		case networkErr = <-networkDone:
			networkDone = nil
		case cleanupErr = <-cleanupDone:
			cleanupDone = nil
		case <-shutdownCtx.Done():
			// Close ordinary connections too, including stalled body reads.
			// Repository cancellation is a request, not proof of completion.
			closeErr := app.server.Close()
			writeErr := app.logs.Shutdown(shutdownCtx)
			return errors.Join(serveErr, networkErr, cleanupErr, closeErr, writeErr,
				fmt.Errorf("shutdown deadline exceeded: %w", shutdownCtx.Err()))
		}
	}
	return errors.Join(serveErr, networkErr, cleanupErr)
}
