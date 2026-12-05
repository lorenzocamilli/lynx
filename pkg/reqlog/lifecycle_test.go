package reqlog

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oklog/ulid"
)

type lifecycleRepository struct {
	Repository
	store func(context.Context) error
}

func (r lifecycleRepository) StoreResponseLog(ctx context.Context, _, _ ulid.ULID, _ ResponseLog) error {
	return r.store(ctx)
}

func TestShutdownDrainsResponseWrites(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	var stored atomic.Bool
	svc := NewService(Config{Repository: lifecycleRepository{store: func(context.Context) error { close(started); <-release; stored.Store(true); return nil }}})
	if err := svc.storeResponse(ulid.ULID{1}, ulid.ULID{2}, ResponseLog{}); err != nil {
		t.Fatal(err)
	}
	<-started
	// A canceled drain must close admission but cannot pretend this deliberately
	// uncooperative repository has exited. A later call can safely finish waiting.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := svc.Shutdown(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if stored.Load() {
		t.Fatal("write completed before release")
	}
	if err := svc.storeResponse(ulid.ULID{1}, ulid.ULID{3}, ResponseLog{}); !errors.Is(err, ErrServiceClosed) {
		t.Fatalf("late write: %v", err)
	}
	once.Do(func() { close(release) })
	if err := svc.Shutdown(t.Context()); err != nil || !stored.Load() {
		t.Fatalf("drain: stored=%v error=%v", stored.Load(), err)
	}
	if err := svc.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestShutdownCancelsAndReportsWriteFailure(t *testing.T) {
	started := make(chan struct{})
	svc := NewService(Config{Repository: lifecycleRepository{store: func(ctx context.Context) error { close(started); <-ctx.Done(); return ctx.Err() }}})
	if err := svc.storeResponse(ulid.ULID{1}, ulid.ULID{2}, ResponseLog{}); err != nil {
		t.Fatal(err)
	}
	<-started
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := svc.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
	if err := svc.Shutdown(t.Context()); !errors.Is(err, context.Canceled) {
		t.Fatalf("write failure was hidden: %v", err)
	}
}

func TestConcurrentWriteAdmissionAndShutdown(t *testing.T) {
	var completed atomic.Int64
	svc := NewService(Config{Repository: lifecycleRepository{store: func(context.Context) error { completed.Add(1); return nil }}})
	var accepted atomic.Int64
	var callers sync.WaitGroup
	for range 100 {
		callers.Go(func() {
			err := svc.storeResponse(ulid.ULID{1}, ulid.ULID{2}, ResponseLog{})
			if err == nil {
				accepted.Add(1)
			} else if !errors.Is(err, ErrServiceClosed) {
				t.Error(err)
			}
		})
	}
	if err := svc.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	callers.Wait()
	if completed.Load() != accepted.Load() {
		t.Fatalf("accepted %d, completed %d", accepted.Load(), completed.Load())
	}
}
