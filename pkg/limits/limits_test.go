package limits

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestReadBodyBoundaries(t *testing.T) {
	for _, size := range []int{0, BodyBytes - 1, BodyBytes, BodyBytes + 1} {
		data, err := ReadBody(strings.NewReader(strings.Repeat("a", size)))
		if size > BodyBytes {
			if !errors.Is(err, ErrBodyTooLarge) || data != nil {
				t.Fatalf("oversized body returned %d bytes, %v", len(data), err)
			}
		} else if err != nil || len(data) != size {
			t.Fatalf("size %d: returned %d bytes, %v", size, len(data), err)
		}
	}
}

type failedReader struct{ err error }

func (r failedReader) Read([]byte) (int, error) { return 0, r.err }

func TestReadBodyErrors(t *testing.T) {
	for _, want := range []error{context.Canceled, io.ErrUnexpectedEOF} {
		if _, err := ReadBody(failedReader{want}); !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
	}
}

func TestPage(t *testing.T) {
	for _, tc := range []struct{ limit, offset, want int }{
		{0, 0, DefaultPageSize},
		{1, 0, 1},
		{MaxPageSize, 10, MaxPageSize},
		{-1, 0, 0},
		{MaxPageSize + 1, 0, 0},
		{1, -1, 0},
	} {
		got, err := Page(tc.limit, tc.offset)
		if (tc.want == 0) != (err != nil) || got != tc.want {
			t.Fatalf("Page(%d,%d) = %d, %v", tc.limit, tc.offset, got, err)
		}
	}
}
