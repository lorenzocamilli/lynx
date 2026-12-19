package intercept

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type unavailableReplayBody struct{}

func (unavailableReplayBody) Read([]byte) (int, error) {
	return 0, errors.New("must not read the sent live body")
}

func (unavailableReplayBody) Close() error {
	return errors.New("must not close the sent live body")
}

func TestSentRequestReplayAvailability(t *testing.T) {
	for _, tc := range []struct {
		name          string
		body          io.ReadCloser
		contentLength int64
		chunked       bool
		getBody       bool
		unavailable   bool
	}{
		{name: "bodyless"},
		{name: "explicit empty", body: http.NoBody},
		{name: "complete replay", body: unavailableReplayBody{}, contentLength: 7, getBody: true},
		{name: "known missing body", contentLength: 7, unavailable: true},
		{name: "unknown missing body", contentLength: -1, unavailable: true},
		{name: "chunked missing body", chunked: true, unavailable: true},
		{name: "consumed live body", body: unavailableReplayBody{}, unavailable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "https://example.test/", nil)
			req.Body, req.ContentLength = tc.body, tc.contentLength
			if tc.chunked {
				req.TransferEncoding = []string{"chunked"}
			}
			if tc.getBody {
				req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("payload")), nil }
			}
			snapshot, err := captureSentRequest(req)
			if err != nil {
				t.Fatal(err)
			}
			if snapshot.bodyUnavailable != tc.unavailable {
				t.Fatalf("body unavailable = %v, want %v", snapshot.bodyUnavailable, tc.unavailable)
			}
			if tc.getBody && string(snapshot.body) != "payload" {
				t.Fatalf("complete replay lost: %q", snapshot.body)
			}
		})
	}
}
