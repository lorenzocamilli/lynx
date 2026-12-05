package reqlog

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/lorenzocamilli/lynx/pkg/limits"
)

func TestParseResponseBoundsDecodedBodies(t *testing.T) {
	for _, compressed := range []bool{false, true} {
		for _, size := range []int{limits.BodyBytes, limits.BodyBytes + 1} {
			payload := strings.Repeat("z", size)
			var source io.Reader = strings.NewReader(payload)
			headers := make(http.Header)
			if compressed {
				var buf bytes.Buffer
				writer := gzip.NewWriter(&buf)
				if _, err := io.WriteString(writer, payload); err != nil {
					t.Fatal(err)
				}
				if err := writer.Close(); err != nil {
					t.Fatal(err)
				}
				source = bytes.NewReader(buf.Bytes())
				headers.Set("Content-Encoding", "gzip")
			}
			original := &trackedBody{Reader: source}
			log, err := ParseHTTPResponse(&http.Response{StatusCode: 200, Body: original, Header: headers})
			if err != nil {
				t.Fatal(err)
			}
			if len(log.Body) != limits.BodyBytes || log.BodyTruncated != (size > limits.BodyBytes) || log.Size != limits.BodyBytes {
				t.Fatalf("compressed=%v size=%d: len=%d truncated=%v", compressed, size, len(log.Body), log.BodyTruncated)
			}
			if original.closed {
				t.Fatal("parser closed caller-owned stream")
			}
			if log.Header.Get("Content-Encoding") != "" {
				t.Fatal("decoded log retained content encoding")
			}
			if err := original.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}
