package sender_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/oklog/ulid"

	"github.com/lorenzocamilli/lynx/pkg/proxy"
	"github.com/lorenzocamilli/lynx/pkg/proxy/intercept"
	"github.com/lorenzocamilli/lynx/pkg/sender"
)

func TestPendingCloneKeepsProjectAndReportsStorageFailure(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "success"
		if fail {
			name = "storage failure"
		}
		t.Run(name, func(t *testing.T) {
			interceptor := intercept.NewService(intercept.Config{RequestsEnabled: true})
			ctx, cancel := context.WithCancel(t.Context())
			id := ulid.ULID{3}
			req := httptest.NewRequest(http.MethodPost, "https://example.test/", strings.NewReader("complete"))
			req = req.WithContext(proxy.WithRequestID(ctx, id))
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _ = interceptor.InterceptRequest(req.Context(), req)
			}()
			t.Cleanup(func() {
				cancel()
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					t.Error("pending request did not exit")
				}
			})
			deadline := time.Now().Add(2 * time.Second)
			for len(interceptor.Items()) == 0 {
				if time.Now().After(deadline) {
					t.Fatal("interception did not register")
				}
				time.Sleep(time.Millisecond)
			}
			a, b := ulid.ULID{1}, ulid.ULID{2}
			storageErr := errors.New("project was deleted")
			var svc *sender.Service
			var stored sender.Request
			calls := 0
			svc = sender.NewService(sender.Config{
				InterceptService: interceptor,
				Repository: stateRepository{store: func(req sender.Request) error {
					calls++
					// State transitions must remain possible during repository I/O.
					svc.SetActiveProjectID(b)
					stored = req
					if fail {
						return storageErr
					}
					return nil
				}},
			})
			svc.SetActiveProjectID(a)
			cloned, err := svc.CloneFromInterceptedRequest(t.Context(), id)
			if fail {
				if !errors.Is(err, storageErr) {
					t.Fatalf("lost storage failure: %v", err)
				}
			} else if err != nil || cloned.ProjectID != a {
				t.Fatalf("copy changed project: %+v, %v", cloned, err)
			}
			if calls != 1 || stored.ProjectID != a || stored.SourceRequestLogID != (ulid.ULID{}) {
				t.Fatalf("copy retargeted/retried or invented log link: %+v, %d calls", stored, calls)
			}
			stored.Header.Set("X-Copy", "edited")
			stored.Body[0] = 'X'
			pending, err := interceptor.RequestForReplay(id)
			if err != nil {
				t.Fatal(err)
			}
			defer pending.Body.Close()
			body := make([]byte, len("complete"))
			if _, err := pending.Body.Read(body); err != nil || string(body) != "complete" || pending.Header.Get("X-Copy") != "" {
				t.Fatalf("stored copy aliases pending item: %q, %v", body, err)
			}
		})
	}
}
