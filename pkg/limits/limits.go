// Package limits defines first-release inspection and query resource policies.
package limits

import (
	"errors"
	"fmt"
	"io"
)

const (
	// BodyBytes bounds editable/replayable bodies, including decompressed data.
	// Proxy capture has its own configurable prefix limit; forwarding is not capped.
	BodyBytes       = 10 * 1024 * 1024
	DefaultPageSize = 50
	MaxPageSize     = 100
	// QueryBytes bounds the encoded records retained by one repository list call.
	QueryBytes   = 32 * 1024 * 1024
	PendingItems = 32
	PendingBytes = 64 * 1024 * 1024
)

var ErrBodyTooLarge = errors.New("body exceeds the 10 MiB inspection/replay limit")

// ReadBody rejects oversized input instead of returning a plausible partial body.
// The caller retains ownership of the stream and must close it, including on error.
func ReadBody(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, BodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > BodyBytes {
		return nil, ErrBodyTooLarge
	}
	return data, nil
}

// Page treats an omitted/zero limit as the default, never as unlimited.
func Page(limit, offset int) (int, error) {
	if limit < 0 || limit > MaxPageSize || offset < 0 {
		return 0, fmt.Errorf("limit must be between 0 and %d and offset must be nonnegative", MaxPageSize)
	}
	if limit == 0 {
		limit = DefaultPageSize
	}
	return limit, nil
}
