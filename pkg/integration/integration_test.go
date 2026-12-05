// Package integration_test drives a real HTTP request through the same
// service wiring cmd/lynx/lynx.go builds at startup (proxy -> reqlog ->
// intercept -> upstream, then a Sender replay), using the public API of each
// pkg/* package rather than mocks. It cannot import cmd/lynx directly: that
// package's run() hardcodes ~/.lynx/* paths and calls logger.Fatal (os.Exit)
// on setup errors, so this test reconstructs the same wiring against a
// temp-dir database and an httptest origin instead.
package integration_test

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oklog/ulid"

	"github.com/lorenzocamilli/lynx/pkg/db/bolt"
	"github.com/lorenzocamilli/lynx/pkg/proj"
	"github.com/lorenzocamilli/lynx/pkg/proxy"
	"github.com/lorenzocamilli/lynx/pkg/proxy/intercept"
	"github.com/lorenzocamilli/lynx/pkg/reqlog"
	"github.com/lorenzocamilli/lynx/pkg/scope"
	"github.com/lorenzocamilli/lynx/pkg/sender"
)

// waitFor polls fn until it returns true or the deadline passes, failing the
// test on timeout. Used instead of a fixed sleep to wait on the async bits
// of the chain under test: the intercept goroutine registering a pending
// request, and reqlog's response-storage goroutine.
func waitFor(t *testing.T, timeout time.Duration, fn func() bool) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for {
		if fn() {
			return
		}

		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for condition")
		}

		time.Sleep(time.Millisecond)
	}
}

const originBody = "hello from origin"

// TestEndToEndRequestFlow proxies a real HTTP request through the full
// modifier chain (reqlog -> intercept -> upstream, mirroring the
// registration order in cmd/lynx/lynx.go), approves both request and response
// out of the intercept queue the same way GraphQL mutations would, confirms the request and
// (asynchronously stored) response were logged, then clones the logged
// request into Sender and replays it, confirming Sender gets an independent
// response from the same origin.
func TestEndToEndRequestFlow(t *testing.T) {
	ctx := context.Background()

	var gotPath, gotBody string

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		gotBody = string(body)

		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusTeapot)
		_, _ = io.WriteString(w, originBody)
	}))
	defer origin.Close()

	dbPath := filepath.Join(t.TempDir(), "lynx.db")

	db, err := bolt.OpenDatabase(dbPath, nil)
	if err != nil {
		t.Fatalf("failed to open database: %v", err)
	}
	defer db.Close()

	scopeSvc := &scope.Scope{}
	reqLogSvc := reqlog.NewService(reqlog.Config{Scope: scopeSvc, Repository: db})
	interceptSvc := intercept.NewService(intercept.Config{})
	senderSvc := sender.NewService(sender.Config{Scope: scopeSvc, Repository: db, ReqLogService: reqLogSvc})

	projSvc, err := proj.NewService(proj.Config{
		Repository:       db,
		InterceptService: interceptSvc,
		ReqLogService:    reqLogSvc,
		SenderService:    senderSvc,
		Scope:            scopeSvc,
	})
	if err != nil {
		t.Fatalf("failed to create proj service: %v", err)
	}

	project, err := projSvc.CreateProject(ctx, "integration test project")
	if err != nil {
		t.Fatalf("CreateProject failed: %v", err)
	}

	if _, err := projSvc.OpenProject(ctx, project.ID); err != nil {
		t.Fatalf("OpenProject failed: %v", err)
	}

	// Enable request/response interception through the same path the admin UI uses,
	// so this exercises proj -> intercept wiring too, not just proxy -> reqlog.
	if err := projSvc.UpdateInterceptSettings(ctx, intercept.Settings{RequestsEnabled: true, ResponsesEnabled: true}); err != nil {
		t.Fatalf("UpdateInterceptSettings failed: %v", err)
	}

	caCert, caKey, err := proxy.NewCA("Integration Test CA", "Lynx", 365*24*time.Hour)
	if err != nil {
		t.Fatalf("failed to create CA: %v", err)
	}

	p, err := proxy.NewProxy(proxy.Config{CACert: caCert, CAKey: caKey})
	if err != nil {
		t.Fatalf("failed to create proxy: %v", err)
	}

	// Registration order mirrors cmd/lynx/lynx.go exactly: reqlog outermost,
	// intercept innermost. The logger stores after the intercept returns.
	p.UseRequestModifier(reqLogSvc.RequestModifier)
	p.UseResponseModifier(reqLogSvc.ResponseModifier)
	p.UseRequestModifier(interceptSvc.RequestModifier)
	p.UseResponseModifier(interceptSvc.ResponseModifier)

	const requestBody = "request payload"
	req := httptest.NewRequest(http.MethodPost, origin.URL+"/foo?bar=baz", strings.NewReader(requestBody))
	req.Header.Set("X-Test-Header", "integration")

	rec := httptest.NewRecorder()

	served := make(chan struct{})
	go func() {
		p.ServeHTTP(rec, req)
		close(served)
	}()

	// The request is now blocked in intercept.RequestModifier. Approve it
	// unmodified, exactly like the "Forward" mutation in the admin UI does.
	waitFor(t, 2*time.Second, func() bool { return len(interceptSvc.Items()) > 0 })

	items := interceptSvc.Items()
	if len(items) != 1 || items[0].Request == nil {
		t.Fatalf("expected exactly one pending intercepted request, got %+v", items)
	}

	pendingReq := items[0].Request

	reqID, ok := proxy.RequestIDFromContext(pendingReq.Context())
	if !ok {
		t.Fatal("pending request has no request ID in its context")
	}

	if err := interceptSvc.ModifyRequest(reqID, pendingReq, nil); err != nil {
		t.Fatalf("ModifyRequest failed: %v", err)
	}

	waitFor(t, 2*time.Second, func() bool {
		items := interceptSvc.Items()
		return len(items) == 1 && items[0].Response != nil
	})
	responseView, err := interceptSvc.ItemByID(reqID)
	if err != nil {
		t.Fatal(err)
	}
	capturedRequest, err := io.ReadAll(responseView.Response.Request.Body)
	if err != nil || string(capturedRequest) != requestBody {
		t.Fatalf("response inspection lost sent request body: %q, %v", capturedRequest, err)
	}
	// Read a fresh view for forwarding: inspecting a UI view cannot consume
	// the immutable queued body or another caller's view.
	responseView, err = interceptSvc.ItemByID(reqID)
	if err != nil {
		t.Fatal(err)
	}
	if err := interceptSvc.ModifyResponse(reqID, responseView.Response); err != nil {
		t.Fatal(err)
	}

	select {
	case <-served:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the proxied request to complete")
	}

	if rec.Code != http.StatusTeapot {
		t.Fatalf("proxied response status = %d, want %d", rec.Code, http.StatusTeapot)
	}

	if got := rec.Body.String(); got != originBody {
		t.Fatalf("proxied response body = %q, want %q", got, originBody)
	}

	if gotPath != "/foo" {
		t.Fatalf("origin received path %q, want %q", gotPath, "/foo")
	}

	// The request log is written synchronously after request interception
	// unblocks, but the response log is stored by a background goroutine.
	var reqLogs []reqlog.RequestLog

	waitFor(t, 2*time.Second, func() bool {
		reqLogs, err = reqLogSvc.FindRequests(ctx, 10, 0)
		if err != nil {
			t.Fatalf("FindRequests failed: %v", err)
		}

		return len(reqLogs) == 1 && reqLogs[0].Response != nil
	})

	reqLog := reqLogs[0]

	if reqLog.Method != http.MethodPost {
		t.Errorf("logged Method = %q, want %q", reqLog.Method, http.MethodPost)
	}
	if gotBody != requestBody || string(reqLog.Body) != requestBody {
		t.Fatalf("request body changed in transit or storage: origin=%q, log=%q", gotBody, reqLog.Body)
	}

	if reqLog.URL.Path != "/foo" || reqLog.URL.RawQuery != "bar=baz" {
		t.Errorf("logged URL = %q, want path /foo with query bar=baz", reqLog.URL.String())
	}

	if got := reqLog.Header.Get("X-Test-Header"); got != "integration" {
		t.Errorf("logged request header X-Test-Header = %q, want %q", got, "integration")
	}

	if reqLog.Response.StatusCode != http.StatusTeapot {
		t.Errorf("logged response StatusCode = %d, want %d", reqLog.Response.StatusCode, http.StatusTeapot)
	}

	if string(reqLog.Response.Body) != originBody {
		t.Errorf("logged response Body = %q, want %q", reqLog.Response.Body, originBody)
	}

	// Clone the logged request into Sender and replay it against the same
	// origin, confirming the reqlog -> sender hand-off works end-to-end.
	senderReq, err := senderSvc.CloneFromRequestLog(ctx, reqLog.ID)
	if err != nil {
		t.Fatalf("CloneFromRequestLog failed: %v", err)
	}

	if senderReq.SourceRequestLogID.Compare(reqLog.ID) != 0 {
		t.Errorf("sender request SourceRequestLogID = %v, want %v", senderReq.SourceRequestLogID, reqLog.ID)
	}

	sent, err := senderSvc.SendRequest(ctx, senderReq.ID)
	if err != nil {
		t.Fatalf("SendRequest failed: %v", err)
	}

	if sent.Response == nil {
		t.Fatal("expected Sender's replayed request to have a response")
	}

	if sent.Response.StatusCode != http.StatusTeapot {
		t.Errorf("Sender response StatusCode = %d, want %d", sent.Response.StatusCode, http.StatusTeapot)
	}

	if string(sent.Response.Body) != originBody {
		t.Errorf("Sender response Body = %q, want %q", sent.Response.Body, originBody)
	}
}

// A storage cap must never become a wire-traffic cap, including after gzip
// decoding and when the original HTTP Content-Length exceeds the log limit.
func TestLoggingLimitPreservesProxiedTraffic(t *testing.T) {
	for _, compressed := range []bool{false, true} {
		t.Run(fmt.Sprintf("gzip=%t", compressed), func(t *testing.T) {
			const payload = "body longer than the logging limit"
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil || string(body) != payload {
					t.Errorf("origin received %q, %v", body, err)
				}
				if compressed {
					w.Header().Set("Content-Encoding", "gzip")
					writer := gzip.NewWriter(w)
					_, _ = io.WriteString(writer, payload)
					_ = writer.Close()
				} else {
					_, _ = io.WriteString(w, payload)
				}
			}))
			defer origin.Close()
			db, err := bolt.OpenDatabase(filepath.Join(t.TempDir(), "lynx.db"), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			ctx := context.Background()
			projectID := ulid.ULID{1}
			if err := db.UpsertProject(ctx, proj.Project{ID: projectID}); err != nil {
				t.Fatal(err)
			}
			logs := reqlog.NewService(reqlog.Config{Repository: db, ActiveProjectID: projectID, MaxBodyBytes: 4})
			cert, key, err := proxy.NewCA("Test CA", "Test", time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			p, err := proxy.NewProxy(proxy.Config{CACert: cert, CAKey: key})
			if err != nil {
				t.Fatal(err)
			}
			p.UseRequestModifier(logs.RequestModifier)
			p.UseResponseModifier(logs.ResponseModifier)
			req := httptest.NewRequest(http.MethodPost, origin.URL, strings.NewReader(payload))
			rec := httptest.NewRecorder()
			p.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || rec.Body.String() != payload {
				t.Fatalf("client received status %d, body %q", rec.Code, rec.Body.String())
			}
			waitFor(t, 2*time.Second, func() bool {
				stored, err := db.FindRequestLogs(ctx, reqlog.FindRequestsFilter{ProjectID: projectID}, nil)
				if err != nil {
					t.Fatal(err)
				}
				if len(stored) != 1 || stored[0].Response == nil {
					return false
				}
				if string(stored[0].Body) != payload[:4] || string(stored[0].Response.Body) != payload[:4] || !stored[0].BodyTruncated || !stored[0].Response.BodyTruncated {
					t.Fatal("stored request and response bodies must respect the cap")
				}
				return true
			})
		})
	}
}
