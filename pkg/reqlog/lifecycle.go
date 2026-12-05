package reqlog

import (
	"context"
	"errors"
	"fmt"

	"github.com/oklog/ulid"

	"github.com/lorenzocamilli/lynx/pkg/sse"
)

var ErrServiceClosed = errors.New("reqlog: response writer is shutting down")

// storeResponse registers work before starting it. Shutdown closes admission
// under the same mutex, so Wait never races with a later WaitGroup.Add.
func (svc *Service) storeResponse(projectID, requestID ulid.ULID, log ResponseLog) error {
	svc.writeMu.Lock()
	if svc.writesClosed {
		svc.writeMu.Unlock()
		return ErrServiceClosed
	}
	svc.writes.Add(1)
	svc.writeMu.Unlock()
	go func() {
		defer svc.writes.Done()
		if err := svc.repo.StoreResponseLog(svc.writeCtx, projectID, requestID, log); err != nil {
			svc.writeMu.Lock()
			// Report the first failure at shutdown without retaining an unbounded
			// error list during a failing session. Each failure is still logged.
			if svc.writeErr == nil {
				svc.writeErr = fmt.Errorf("reqlog: failed to persist response: %w", err)
			}
			svc.writeMu.Unlock()
			svc.logger.Errorw("Failed to store response log.", "error", err)
			return
		}
		svc.logger.Debugw("Stored response log.", "reqLogID", requestID.String())
		svc.emit(sse.EventResponseLog)
	}()
	return nil
}

// Shutdown stops response-write admission and drains accepted writes. On timeout
// it requests cancellation; it does not claim that a blocked repository has
// exited. Call again to wait before closing that repository.
func (svc *Service) Shutdown(ctx context.Context) error {
	svc.writeMu.Lock()
	if !svc.writesClosed {
		svc.writesClosed = true
		go func() {
			svc.writes.Wait()
			close(svc.writesDone)
		}()
	}
	svc.writeMu.Unlock()

	select {
	case <-svc.writesDone:
	default:
		select {
		case <-svc.writesDone:
		case <-ctx.Done():
			svc.cancelWrites()
			return ctx.Err()
		}
	}
	svc.cancelWrites()
	svc.writeMu.Lock()
	defer svc.writeMu.Unlock()
	return svc.writeErr
}
