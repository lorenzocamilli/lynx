package sender

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/lorenzocamilli/lynx/pkg/limits"
)

func TestOversizedSenderInput(t *testing.T) {
	req := Request{Body: make([]byte, limits.BodyBytes+1)}
	if _, err := NewService(Config{}).CreateOrUpdateRequest(t.Context(), req); !errors.Is(err, limits.ErrBodyTooLarge) {
		t.Fatalf("save: got %v", err)
	}
	// The replay parser must also reject previously persisted oversized input.
	if _, err := parseHTTPRequest(t.Context(), req); !errors.Is(err, limits.ErrBodyTooLarge) {
		t.Fatalf("replay: got %v", err)
	}
}

type responseTransport func(*http.Request) (*http.Response, error)

func (f responseTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type closingBody struct {
	io.Reader
	closed bool
}

func (b *closingBody) Close() error { b.closed = true; return nil }

func TestSenderClosesTruncatedResponse(t *testing.T) {
	body := &closingBody{Reader: strings.NewReader(strings.Repeat("a", limits.BodyBytes+1))}
	client := &http.Client{Transport: responseTransport(func(req *http.Request) (*http.Response, error) {
		return &http.Response{Request: req, StatusCode: http.StatusOK, Header: make(http.Header), Body: body}, nil
	})}
	svc := NewService(Config{HTTPClient: client})
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	log, err := svc.sendHTTPRequest(req)
	if err != nil || len(log.Body) != limits.BodyBytes || !log.BodyTruncated || !body.closed {
		t.Fatalf("len=%d truncated=%v closed=%v err=%v", len(log.Body), log.BodyTruncated, body.closed, err)
	}
}
