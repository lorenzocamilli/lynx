package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oklog/ulid"

	"github.com/lorenzocamilli/lynx/pkg/proj"
	"github.com/lorenzocamilli/lynx/pkg/reqlog"
	"github.com/lorenzocamilli/lynx/pkg/sender"
)

func TestGraphQLTruncationMetadata(t *testing.T) {
	record, err := parseRequestLog(reqlog.RequestLog{ID: ulid.ULID{1}, Method: "POST", Body: []byte("prefix"), BodyTruncated: true, Response: &reqlog.ResponseLog{Proto: "HTTP/1.1", Status: "200 OK", BodyTruncated: true}})
	if err != nil {
		t.Fatal(err)
	}
	if !record.BodyTruncated || record.Response == nil || !record.Response.BodyTruncated {
		t.Fatal("lost truncation metadata")
	}
	legacy, err := parseRequestLog(reqlog.RequestLog{ID: ulid.ULID{1}, Method: "GET"})
	if err != nil || legacy.BodyTruncated {
		t.Fatalf("legacy zero value: %+v, %v", legacy, err)
	}
}

func TestGraphQLComplexityLimit(t *testing.T) {
	var query strings.Builder
	query.WriteString("{")
	for i := range 301 {
		fmt.Fprintf(&query, "a%d:__typename ", i)
	}
	query.WriteString("}")
	result := graphqlPOST(t, HTTPHandler(&Resolver{}, "/api/graphql/"), map[string]any{"query": query.String()})
	if len(result.Errors) == 0 || !strings.Contains(result.Errors[0].Message, "complexity") {
		t.Fatalf("complex query accepted: %+v", result)
	}
}

func TestGraphQLInputByteLimit(t *testing.T) {
	body := `{"query":"{__typename}","variables":{"unused":"` + strings.Repeat("x", 24*1024*1024) + `"}}`
	req := httptest.NewRequest(http.MethodPost, "/api/graphql/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	HTTPHandler(&Resolver{}, "/api/graphql/").ServeHTTP(rec, req)
	var result graphqlTestResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if rec.Code >= 500 || len(result.Errors) == 0 || !strings.Contains(result.Errors[0].Message, "too large") {
		t.Fatalf("oversized input status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestSenderMutationHonorsCanceledContext(t *testing.T) {
	db, resolver := compatibilityServices(t, filepath.Join(t.TempDir(), "cancel.db"))
	projectID := ulid.ULID{1}
	if err := db.UpsertProject(t.Context(), proj.Project{ID: projectID}); err != nil {
		t.Fatal(err)
	}
	resolver.SenderService.SetActiveProjectID(projectID)
	started := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("test server cannot flush")
			return
		}
		flusher.Flush()
		close(started)
		<-r.Context().Done()
	}))
	defer upstream.Close()
	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	requestID := ulid.ULID{2}
	if err := db.StoreSenderRequest(t.Context(), sender.Request{ID: requestID, ProjectID: projectID, URL: target, Method: "GET", Proto: "HTTP/1.1"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := resolver.Mutation().SendRequest(ctx, requestID); done <- err }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("request did not start")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), context.Canceled.Error()) {
			t.Fatalf("got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation did not stop response buffering")
	}
}

func TestGraphQLRejectsAliasedListBudgets(t *testing.T) {
	for _, query := range []string{
		"{a:httpRequestLogs{id} b:httpRequestLogs{id} c:httpRequestLogs{id}}",
		"{a:senderRequests{id} b:senderRequests{id} c:senderRequests{id}}",
		"{a:interceptedRequests{id} b:interceptedRequests{id} c:interceptedRequests{id}}",
	} {
		result := graphqlPOST(t, HTTPHandler(&Resolver{}, "/api/graphql/"), map[string]any{"query": query})
		if len(result.Errors) == 0 || !strings.Contains(result.Errors[0].Message, "complexity") {
			t.Fatalf("aliased query accepted: %+v", result)
		}
	}
}
