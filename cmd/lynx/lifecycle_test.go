package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oklog/ulid"
	"go.uber.org/zap"

	"github.com/lorenzocamilli/lynx/pkg/config"
	"github.com/lorenzocamilli/lynx/pkg/proxy"
	"github.com/lorenzocamilli/lynx/pkg/proxy/intercept"
	"github.com/lorenzocamilli/lynx/pkg/reqlog"
	"github.com/lorenzocamilli/lynx/pkg/sse"
)

type runtimeRepository struct {
	reqlog.Repository
	store func(context.Context) error
}

func (r runtimeRepository) StoreRequestLog(context.Context, reqlog.RequestLog) error { return nil }
func (r runtimeRepository) StoreResponseLog(ctx context.Context, _, _ ulid.ULID, _ reqlog.ResponseLog) error {
	return r.store(ctx)
}

func testRuntime(t *testing.T, repo reqlog.Repository) (serverRuntime, net.Listener) {
	t.Helper()
	ca, key, err := proxy.NewCA("Runtime test", "Test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	p, err := proxy.NewProxy(proxy.Config{CACert: ca, CAKey: key})
	if err != nil {
		t.Fatal(err)
	}
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return serverRuntime{
		server: &http.Server{
			ReadHeaderTimeout: time.Second,
			Handler:           http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }),
		},
		proxy:     p,
		intercept: intercept.NewService(intercept.Config{}),
		logs:      reqlog.NewService(reqlog.Config{ActiveProjectID: ulid.ULID{1}, Repository: repo}),
		closeDB:   func() error { return nil },
		timeout:   2 * time.Second,
	}, listener
}

func runtimeRequest(t *testing.T, listener net.Listener) *http.Response {
	t.Helper()
	client := &http.Client{Timeout: 2 * time.Second}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+listener.Addr().String()+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func waitRuntime(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(4 * time.Second):
		t.Fatal("runtime did not stop")
		return nil
	}
}

func TestRunBindFailureAndCanceledSetup(t *testing.T) {
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatal("not a TCP listener")
	}
	cfg := config.Default()
	cfg.Port = address.Port
	dataDir := filepath.Join(t.TempDir(), "not-created")
	err = runWithDataDir(t.Context(), cfg, zap.NewNop(), dataDir)
	var listenErr *net.OpError
	if !errors.As(err, &listenErr) {
		t.Fatalf("expected bind failure, got %v", err)
	}
	if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
		t.Fatal("failed bind created persistent state")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := runWithDataDir(ctx, cfg, zap.NewNop(), dataDir); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeReturnsUnexpectedServeError(t *testing.T) {
	app, listener := testRuntime(t, nil)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	var closed atomic.Bool
	app.closeDB = func() error { closed.Store(true); return nil }
	err := app.serve(t.Context(), listener)
	if !errors.Is(err, net.ErrClosed) || !closed.Load() {
		t.Fatalf("closed=%v error=%v", closed.Load(), err)
	}
}

func TestRuntimeDrainsWritesBeforeDatabaseClose(t *testing.T) {
	for _, expire := range []bool{false, true} {
		t.Run(map[bool]string{false: "drain", true: "deadline"}[expire], func(t *testing.T) {
			started := make(chan struct{})
			release := make(chan struct{})
			closed := make(chan struct{})
			var once sync.Once
			defer once.Do(func() { close(release) })
			var stored atomic.Bool
			app, listener := testRuntime(t, runtimeRepository{store: func(writeCtx context.Context) error {
				close(started)
				<-release
				if !expire && writeCtx.Err() != nil {
					t.Error("writer canceled instead of drained")
				}
				stored.Store(true)
				return nil
			}})
			if expire {
				app.timeout = 30 * time.Millisecond
			}
			app.closeDB = func() error {
				if !stored.Load() {
					t.Error("database closed before writer finished")
				}
				close(closed)
				return nil
			}
			app.server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				*r = *r.WithContext(proxy.WithRequestID(r.Context(), ulid.ULID{2}))
				app.logs.RequestModifier(func(*http.Request) {})(r)
				res := &http.Response{Request: r, Body: http.NoBody, Header: make(http.Header), Proto: "HTTP/1.1", Status: "200 OK", StatusCode: 200}
				if err := app.logs.ResponseModifier(func(*http.Response) error { return nil })(res); err != nil {
					t.Error(err)
				}
				w.WriteHeader(http.StatusNoContent)
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- app.serve(ctx, listener) }()
			res := runtimeRequest(t, listener)
			if err := res.Body.Close(); err != nil {
				t.Fatal(err)
			}
			<-started
			cancel()
			if expire {
				if err := waitRuntime(t, done); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("expected deadline, got %v", err)
				}
			}
			select {
			case <-closed:
				t.Fatal("database closed during in-flight persistence")
			default:
			}
			once.Do(func() { close(release) })
			if !expire {
				if err := waitRuntime(t, done); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case <-closed:
			case <-time.After(2 * time.Second):
				t.Fatal("deferred database cleanup did not complete")
			}
		})
	}
}

func TestRuntimeDeadlineDoesNotCloseDatabaseUnderActiveHandler(t *testing.T) {
	app, listener := testRuntime(t, nil)
	app.timeout = 30 * time.Millisecond
	entered := make(chan struct{})
	release := make(chan struct{})
	closed := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	app.closeDB = func() error { close(closed); return nil }
	app.server.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
		w.WriteHeader(http.StatusNoContent)
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.serve(ctx, listener) }()
	clientDone := make(chan struct{})
	go func() {
		defer close(clientDone)
		client := &http.Client{Timeout: 2 * time.Second}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+listener.Addr().String(), nil)
		if err != nil {
			t.Error(err)
			return
		}
		res, err := client.Do(req)
		if err == nil {
			_ = res.Body.Close()
		}
	}()
	<-entered
	cancel()
	if err := waitRuntime(t, done); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
	select {
	case <-closed:
		t.Fatal("database closed while a handler could still use it")
	default:
	}
	once.Do(func() { close(release) })
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("late cleanup did not complete")
	}
	<-clientDone
}

func TestRuntimeCancellationStopsSSE(t *testing.T) {
	app, listener := testRuntime(t, nil)
	app.server.Handler = sse.Handler(sse.NewBroadcaster())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.serve(ctx, listener) }()
	response := runtimeRequest(t, listener)
	defer response.Body.Close()
	cancel()
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		t.Fatal(err)
	}
	if err := waitRuntime(t, done); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeCancellationAbortsPendingInterception(t *testing.T) {
	app, listener := testRuntime(t, nil)
	app.intercept = intercept.NewService(intercept.Config{RequestsEnabled: true})
	app.proxy.UseRequestModifier(app.intercept.RequestModifier)
	app.server.Handler = app.proxy
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.serve(ctx, listener) }()
	// Send absolute-form proxy traffic, not an origin-form admin request.
	target := "http://127.0.0.1:1/"
	proxyURL, err := url.Parse("http://" + listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	completed := make(chan struct{})
	go func() {
		defer close(completed)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			t.Error(err)
			return
		}
		res, err := client.Do(req)
		if err == nil {
			_ = res.Body.Close()
		}
	}()
	deadline := time.After(2 * time.Second)
	for len(app.intercept.Items()) == 0 {
		select {
		case <-deadline:
			t.Fatal("request was not intercepted")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	if err := waitRuntime(t, done); err != nil {
		t.Fatal(err)
	}
	if len(app.intercept.Items()) != 0 {
		t.Fatal("pending queue survived shutdown")
	}
	<-completed
}

func TestStoppedProxyAdmission(t *testing.T) {
	app, listener := testRuntime(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := app.serve(ctx, listener); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	app.proxy.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://example.com", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatal(rec.Code)
	}
}

func TestRunReturnsTokenSetupFailureAndReleasesListener(t *testing.T) {
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		_ = listener.Close()
		t.Fatal("not a TCP address")
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Port = address.Port
	dir := t.TempDir()
	path := filepath.Join(dir, "token")
	if err := os.WriteFile(path, []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runWithDataDir(t.Context(), cfg, zap.NewNop(), dir); err == nil || !strings.Contains(err.Error(), "invalid token file") {
		t.Fatalf("got %v", err)
	}
	token, err := os.ReadFile(path)
	if err != nil || string(token) != "  \n" {
		t.Fatal("startup replaced invalid token")
	}
	rebound, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", address.String())
	if err != nil {
		t.Fatalf("setup failure retained listener: %v", err)
	}
	if err := rebound.Close(); err != nil {
		t.Fatal(err)
	}
}
