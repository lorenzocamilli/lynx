package proxy

import (
	"encoding/pem"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestCAPersistenceRejectsIncompleteOrInvalidPair(t *testing.T) {
	for _, existing := range []string{"key", "cert", "both"} {
		t.Run(existing, func(t *testing.T) {
			dir := t.TempDir()
			key, cert := filepath.Join(dir, "key.pem"), filepath.Join(dir, "cert.pem")
			original := []byte("invalid but must not be overwritten")
			paths := []string{}
			if existing != "cert" {
				paths = append(paths, key)
			}
			if existing != "key" {
				paths = append(paths, cert)
			}
			for _, path := range paths {
				if err := os.WriteFile(path, original, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if _, _, err := LoadOrCreateCA(key, cert); err == nil {
				t.Fatal("expected failure")
			}
			for _, path := range paths {
				got, err := os.ReadFile(path)
				if err != nil || string(got) != string(original) {
					t.Fatalf("existing file changed: %q, %v", got, err)
				}
			}
			for _, path := range []string{key, cert} {
				if (path == key && existing == "cert") || (path == cert && existing == "key") {
					if _, err := os.Lstat(path); !os.IsNotExist(err) {
						t.Fatalf("created missing partner: %v", err)
					}
				}
			}
		})
	}
}

func TestCAPersistenceDoesNotReplaceSurvivingValidFile(t *testing.T) {
	for _, removeKey := range []bool{true, false} {
		t.Run(map[bool]string{true: "missing key", false: "missing certificate"}[removeKey], func(t *testing.T) {
			dir := t.TempDir()
			key, cert := filepath.Join(dir, "key.pem"), filepath.Join(dir, "cert.pem")
			if _, _, err := LoadOrCreateCA(key, cert); err != nil {
				t.Fatal(err)
			}
			missing, surviving := cert, key
			if removeKey {
				missing, surviving = key, cert
			}
			before, err := os.ReadFile(surviving)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(missing); err != nil {
				t.Fatal(err)
			}
			if _, _, err := LoadOrCreateCA(key, cert); err == nil {
				t.Fatal("expected incomplete-pair error")
			}
			after, err := os.ReadFile(surviving)
			if err != nil || string(before) != string(after) {
				t.Fatal("surviving CA material changed")
			}
		})
	}
}

type failingCAFile struct {
	writeErr, syncErr, closeErr error
	short                       bool
	closed, synced              bool
}

func (f *failingCAFile) Write(p []byte) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	if f.short {
		return len(p) - 1, nil
	}
	return len(p), nil
}
func (f *failingCAFile) Sync() error  { f.synced = true; return f.syncErr }
func (f *failingCAFile) Close() error { f.closed = true; return f.closeErr }

func TestCAFileClosesOnEveryPath(t *testing.T) {
	failure := errors.New("injected persistence failure")
	for _, stage := range []string{"success", "write", "short write", "sync", "close", "write and close"} {
		t.Run(stage, func(t *testing.T) {
			file := &failingCAFile{}
			switch stage {
			case "write":
				file.writeErr = failure
			case "short write":
				file.short = true
			case "sync":
				file.syncErr = failure
			case "close":
				file.closeErr = failure
			case "write and close":
				file.writeErr = failure
				file.closeErr = io.ErrClosedPipe
			}
			err := writeAndCloseCAFile(file, []byte("CA data"))
			if !file.closed {
				t.Fatal("file was not closed")
			}
			if stage == "success" && err != nil {
				t.Fatal(err)
			}
			if stage != "success" && err == nil {
				t.Fatal("failure hidden")
			}
			if stage == "short write" && !errors.Is(err, io.ErrShortWrite) {
				t.Fatalf("wrong error: %v", err)
			}
			if file.writeErr != nil && file.synced {
				t.Fatal("synced after failed write")
			}
			if stage == "write and close" && (!errors.Is(err, failure) || !errors.Is(err, io.ErrClosedPipe)) {
				t.Fatalf("lost error: %v", err)
			}
		})
	}
}

func TestExclusiveCAFilePreservesExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeExclusiveCAFile(path, []byte("replacement"), 0o600); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected exclusive-create failure: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "original" {
		t.Fatalf("existing file changed: %q %v", got, err)
	}
}

func TestCAPersistenceInterruptedCreationFailsClosed(t *testing.T) {
	// Using one path for both files forces the certificate publication to fail
	// after the private key has been persisted. A crash between the two writes
	// leaves the same key-only state.
	path := filepath.Join(t.TempDir(), "ca.pem")
	if _, _, err := LoadOrCreateCA(path, path); err == nil {
		t.Fatal("expected certificate publication failure")
	}
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(original)
	if block == nil || block.Type != "PRIVATE KEY" {
		t.Fatal("expected persisted key before certificate publication")
	}
	cert := filepath.Join(filepath.Dir(path), "cert.pem")
	if _, _, err := LoadOrCreateCA(path, cert); err == nil {
		t.Fatal("expected failure on retry with incomplete pair")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(original) {
		t.Fatal("retry replaced persisted key")
	}
	if _, err := os.Stat(cert); !os.IsNotExist(err) {
		t.Fatalf("retry published a different certificate: %v", err)
	}
}

func TestCAPersistenceRejectsDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	key, cert := filepath.Join(dir, "key.pem"), filepath.Join(dir, "cert.pem")
	target := filepath.Join(dir, "absent.pem")
	if err := os.Symlink(target, key); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, _, err := LoadOrCreateCA(key, cert); err == nil {
		t.Fatal("expected symlink rejection")
	}
	if err := writeExclusiveCAFile(key, []byte("replacement"), 0o600); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected exclusive-create failure: %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("created symlink target: %v", err)
	}
	if _, err := os.Stat(cert); !os.IsNotExist(err) {
		t.Fatalf("created missing partner: %v", err)
	}
}

func TestCAPersistenceConcurrentCreators(t *testing.T) {
	dir := t.TempDir()
	key, cert := filepath.Join(dir, "key.pem"), filepath.Join(dir, "cert.pem")
	start := make(chan struct{})
	results := make(chan error, 4)
	for range 4 {
		go func() {
			<-start
			_, _, err := LoadOrCreateCA(key, cert)
			results <- err
		}()
	}
	close(start)
	successes := 0
	for range 4 {
		if <-results == nil {
			successes++
		}
	}
	if successes == 0 {
		t.Fatal("no creator succeeded")
	}
	if _, _, err := LoadOrCreateCA(key, cert); err != nil {
		t.Fatalf("concurrent creation left invalid pair: %v", err)
	}
}
