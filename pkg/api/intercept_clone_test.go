package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oklog/ulid"

	"github.com/lorenzocamilli/lynx/pkg/proj"
	"github.com/lorenzocamilli/lynx/pkg/proxy"
	"github.com/lorenzocamilli/lynx/pkg/proxy/intercept"
)

const cloneInterceptMutation = `mutation($id:ID!) { createSenderRequestFromInterceptedRequest(id:$id) { id url method proto body headers { key value } sourceRequestLogID } }`

func waitForPendingClone(t *testing.T, svc *intercept.Service) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for len(svc.Items()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("interception did not register")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestGraphQLCopyPendingRequestWithoutLog(t *testing.T) {
	db, resolver := compatibilityServices(t, filepath.Join(t.TempDir(), "pending.db"))
	projectID := ulid.ULID{1}
	if err := db.UpsertProject(t.Context(), proj.Project{ID: projectID}); err != nil {
		t.Fatal(err)
	}
	resolver.SenderService.SetActiveProjectID(projectID)
	resolver.RequestLogService.SetActiveProjectID(projectID)
	resolver.InterceptService.UpdateSettings(intercept.Settings{RequestsEnabled: true})
	ctx, cancel := context.WithCancel(t.Context())
	req := httptest.NewRequest(http.MethodPost, "https://example.test/a%2Fb?x=%26&x=two", strings.NewReader("complete body\x00tail"))
	req.Header.Add("X-Repeated", "one")
	req.Header.Add("X-Repeated", "two")
	id := ulid.ULID{2}
	req = req.WithContext(proxy.WithRequestID(ctx, id))
	done := make(chan struct{})
	go func() {
		defer close(done)
		resolver.RequestLogService.RequestModifier(resolver.InterceptService.RequestModifier(func(*http.Request) {
			t.Error("copy must not forward the pending request")
		}))(req)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("pending request did not exit")
		}
	})
	waitForPendingClone(t, resolver.InterceptService)
	if _, err := db.FindRequestLogByID(t.Context(), projectID, id); err == nil {
		t.Fatal("request was logged before interception completed")
	}

	handler := HTTPHandler(resolver, "/api/graphql/")
	var firstID ulid.ULID
	for range 2 {
		var result struct{ CreateSenderRequestFromInterceptedRequest graphqlSenderRequest }
		graphqlData(t, handler, cloneInterceptMutation, map[string]any{"id": id.String()}, &result)
		cloned := result.CreateSenderRequestFromInterceptedRequest
		if cloned.ID == (ulid.ULID{}) || cloned.ID == firstID || cloned.URL != req.URL.String() || cloned.Method != HTTPMethodPost || cloned.Proto != HTTPProtocolHTTP20 || cloned.SourceRequestLogID != nil {
			t.Fatalf("unexpected copy: %+v", cloned)
		}
		firstID = cloned.ID
		stored, err := db.FindSenderRequestByID(t.Context(), projectID, cloned.ID)
		if err != nil {
			t.Fatal(err)
		}
		if string(stored.Body) != "complete body\x00tail" || stored.Header.Get("X-Repeated") != "one" || len(stored.Header.Values("X-Repeated")) != 2 {
			t.Fatalf("copy changed bytes or headers: %+v", stored)
		}
		pending, err := resolver.InterceptService.RequestForReplay(id)
		if err != nil {
			t.Fatal("copy resolved the pending request:", err)
		}
		body, err := io.ReadAll(pending.Body)
		_ = pending.Body.Close()
		if err != nil || string(body) != string(stored.Body) {
			t.Fatalf("pending body was consumed: %q, %v", body, err)
		}
	}
}

func TestGraphQLCopyPendingResponseRequiresCompleteRequest(t *testing.T) {
	for _, available := range []bool{true, false} {
		name := "unavailable body"
		if available {
			name = "complete body"
		}
		t.Run(name, func(t *testing.T) {
			db, resolver := compatibilityServices(t, filepath.Join(t.TempDir(), "response.db"))
			projectID := ulid.ULID{1}
			if err := db.UpsertProject(t.Context(), proj.Project{ID: projectID}); err != nil {
				t.Fatal(err)
			}
			resolver.SenderService.SetActiveProjectID(projectID)
			resolver.InterceptService.UpdateSettings(intercept.Settings{ResponsesEnabled: true})
			ctx, cancel := context.WithCancel(t.Context())
			id := ulid.ULID{2}
			req := httptest.NewRequest(http.MethodPost, "https://example.test/", strings.NewReader("sent body"))
			req = req.WithContext(proxy.WithRequestID(ctx, id))
			if available {
				if _, err := resolver.InterceptService.InterceptRequest(req.Context(), req); err != nil {
					t.Fatal(err)
				}
			}
			_, _ = io.Copy(io.Discard, req.Body)
			_ = req.Body.Close()
			res := &http.Response{Request: req, Proto: "HTTP/1.1", Status: "200 OK", StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("response"))}
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _ = resolver.InterceptService.InterceptResponse(req.Context(), res) //nolint:bodyclose // Pending worker is canceled and joined before teardown; bodies are in-memory snapshots.
			}()
			t.Cleanup(func() {
				cancel()
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					t.Error("pending response did not exit")
				}
				_ = res.Body.Close()
			})
			waitForPendingClone(t, resolver.InterceptService)
			handler := HTTPHandler(resolver, "/api/graphql/")
			if available {
				var result struct{ CreateSenderRequestFromInterceptedRequest graphqlSenderRequest }
				graphqlData(t, handler, cloneInterceptMutation, map[string]any{"id": id.String()}, &result)
				stored, err := db.FindSenderRequestByID(t.Context(), projectID, result.CreateSenderRequestFromInterceptedRequest.ID)
				if err != nil || string(stored.Body) != "sent body" || stored.Response != nil {
					t.Fatalf("unexpected request copy: %+v, %v", stored, err)
				}
			} else {
				result := graphqlPOST(t, handler, map[string]any{"query": cloneInterceptMutation, "variables": map[string]any{"id": id.String()}})
				if len(result.Errors) == 0 || !strings.Contains(result.Errors[0].Message, "body is unavailable") {
					t.Fatalf("incomplete request copied: %+v", result)
				}
			}
			if len(resolver.InterceptService.Items()) != 1 {
				t.Fatal("copy resolved pending response")
			}
		})
	}
}

func TestGraphQLCopyPendingErrors(t *testing.T) {
	_, resolver := compatibilityServices(t, filepath.Join(t.TempDir(), "errors.db"))
	handler := HTTPHandler(resolver, "/api/graphql/")
	for _, active := range []bool{false, true} {
		want := "project"
		if active {
			resolver.SenderService.SetActiveProjectID(ulid.ULID{1})
			want = "request not found"
		}
		result := graphqlPOST(t, handler, map[string]any{"query": cloneInterceptMutation, "variables": map[string]any{"id": (ulid.ULID{2}).String()}})
		if len(result.Errors) == 0 || !strings.Contains(result.Errors[0].Message, want) {
			t.Fatalf("expected %q error: %+v", want, result)
		}
	}
}
