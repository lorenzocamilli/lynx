package bolt_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/oklog/ulid"

	"github.com/lorenzocamilli/lynx/pkg/db/bolt"
	"github.com/lorenzocamilli/lynx/pkg/limits"
	"github.com/lorenzocamilli/lynx/pkg/proj"
	"github.com/lorenzocamilli/lynx/pkg/reqlog"
	"github.com/lorenzocamilli/lynx/pkg/sender"
)

func TestRepositoryListLimits(t *testing.T) {
	db, err := bolt.OpenDatabase(filepath.Join(t.TempDir(), "limits.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	projectID := ulid.ULID{1}
	if err := db.UpsertProject(t.Context(), proj.Project{ID: projectID}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		store func(ulid.ULID, []byte) error
		list  func(context.Context, int, int) ([]ulid.ULID, error)
	}{
		{"logs", func(id ulid.ULID, body []byte) error {
			return db.StoreRequestLog(t.Context(), reqlog.RequestLog{ID: id, ProjectID: projectID, Body: body, BodyTruncated: true})
		}, func(ctx context.Context, limit, offset int) ([]ulid.ULID, error) {
			rows, err := db.FindRequestLogs(ctx, reqlog.FindRequestsFilter{ProjectID: projectID, Limit: limit, Offset: offset}, nil)
			ids := make([]ulid.ULID, len(rows))
			for i, row := range rows {
				ids[i] = row.ID
				if !row.BodyTruncated {
					t.Fatal("truncation flag did not survive persistence")
				}
			}
			return ids, err
		}},
		{"sender", func(id ulid.ULID, body []byte) error {
			return db.StoreSenderRequest(t.Context(), sender.Request{ID: id, ProjectID: projectID, Body: body})
		}, func(ctx context.Context, limit, offset int) ([]ulid.ULID, error) {
			rows, err := db.FindSenderRequests(ctx, sender.FindRequestsFilter{ProjectID: projectID, Limit: limit, Offset: offset}, nil)
			ids := make([]ulid.ULID, len(rows))
			for i, row := range rows {
				ids[i] = row.ID
			}
			return ids, err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for i := range limits.DefaultPageSize + 10 {
				if err := tc.store(ulid.ULID{byte(i + 1)}, nil); err != nil {
					t.Fatal(err)
				}
			}
			rows, err := tc.list(t.Context(), 0, 0)
			if err != nil || len(rows) != limits.DefaultPageSize {
				t.Fatalf("default page: %d rows, %v", len(rows), err)
			}
			for _, page := range [][2]int{{-1, 0}, {limits.MaxPageSize + 1, 0}, {1, -1}} {
				if _, err := tc.list(t.Context(), page[0], page[1]); err == nil {
					t.Fatal("invalid pagination accepted")
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := tc.list(ctx, 1, 0); !errors.Is(err, context.Canceled) {
				t.Fatalf("cancellation: %v", err)
			}
			// Two individually valid records exceed one page's aggregate byte budget.
			body := make([]byte, limits.QueryBytes/2+1)
			for _, id := range []ulid.ULID{{100}, {101}} {
				if err := tc.store(id, body); err != nil {
					t.Fatal(err)
				}
			}
			first, err := tc.list(t.Context(), 100, 0)
			if err != nil || len(first) != 1 || first[0] != (ulid.ULID{101}) {
				t.Fatalf("byte-bounded first page: %v, %v", first, err)
			}
			second, err := tc.list(t.Context(), 100, len(first))
			if err != nil || len(second) == 0 || second[0] != (ulid.ULID{100}) {
				t.Fatalf("byte-bounded second page skipped data: %v, %v", second, err)
			}
		})
	}
}

func TestCanceledResponseWriteDoesNotCommit(t *testing.T) {
	db, err := bolt.OpenDatabase(filepath.Join(t.TempDir(), "cancel.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	projectID, requestID := ulid.ULID{1}, ulid.ULID{2}
	if err := db.UpsertProject(t.Context(), proj.Project{ID: projectID}); err != nil {
		t.Fatal(err)
	}
	if err := db.StoreRequestLog(t.Context(), reqlog.RequestLog{ID: requestID, ProjectID: projectID}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := db.StoreResponseLog(ctx, projectID, requestID, reqlog.ResponseLog{StatusCode: 200}); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	stored, err := db.FindRequestLogByID(t.Context(), projectID, requestID)
	if err != nil || stored.Response != nil {
		t.Fatalf("canceled write changed the record: %+v %v", stored, err)
	}
}
