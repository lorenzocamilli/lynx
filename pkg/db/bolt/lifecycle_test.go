package bolt_test

import (
	"path/filepath"
	"testing"
	"time"

	"go.etcd.io/bbolt"

	"github.com/lorenzocamilli/lynx/pkg/db/bolt"
)

func TestOpenDatabaseClosesOnInitializationFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "read-only.db")
	raw, err := bbolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	// Initialization requires a write transaction. Failure must release the
	// read-only handle/lock acquired by OpenDatabase, not strand it forever.
	if db, err := bolt.OpenDatabase(path, &bbolt.Options{ReadOnly: true, Timeout: time.Second}); err == nil {
		_ = db.Close()
		t.Fatal("expected read-only initialization failure")
	}
	reopened, err := bbolt.Open(path, 0o600, &bbolt.Options{Timeout: time.Second})
	if err != nil {
		t.Fatalf("initialization failure retained the database lock: %v", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
}
