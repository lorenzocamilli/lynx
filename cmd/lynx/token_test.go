package main

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadOrCreateToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "token")
	token, err := loadOrCreateToken(path)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := hex.DecodeString(token)
	if err != nil || len(decoded) != 32 {
		t.Fatalf("invalid generated token: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("token permissions %o", info.Mode().Perm())
	}
	reloaded, err := loadOrCreateToken(path)
	if err != nil || token != reloaded {
		t.Fatal("failed to reload same token")
	}
}

func TestLoadTokenValidation(t *testing.T) {
	valid := strings.Repeat("a1", 32)
	for _, tc := range []struct {
		name, contents string
		valid          bool
	}{
		{"empty", "", false},
		{"whitespace", " \t\r\n", false},
		{"short", "abc123", false},
		{"long", valid + "00", false},
		{"not hex", strings.Repeat("zz", 32), false},
		{"embedded newline", valid[:32] + "\n" + valid[32:], false},
		{"valid", valid, true},
		{"newline terminated", valid + "\n", true},
		{"uppercase hex", strings.ToUpper(valid), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "token")
			if err := os.WriteFile(path, []byte(tc.contents), 0o600); err != nil {
				t.Fatal(err)
			}
			token, err := loadOrCreateToken(path)
			if tc.valid {
				if err != nil || token != strings.TrimSpace(tc.contents) {
					t.Fatalf("failed valid token: %v", err)
				}
			} else if err == nil || token != "" {
				t.Fatal("invalid token accepted")
			}
			after, err := os.ReadFile(path)
			if err != nil || string(after) != tc.contents {
				t.Fatal("token file silently replaced")
			}
		})
	}
}

func TestTokenReadAndCreateFailures(t *testing.T) {
	dir := t.TempDir()
	if token, err := loadOrCreateToken(dir); err == nil || token != "" {
		t.Fatal("accepted directory as token")
	}
	path := filepath.Join(dir, "parent")
	if err := os.WriteFile(path, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if token, err := loadOrCreateToken(filepath.Join(path, "token")); err == nil || token != "" {
		t.Fatal("creation failure hidden")
	}
}

func TestTokenCreationDoesNotFollowDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	path, target := filepath.Join(dir, "token"), filepath.Join(dir, "absent")
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if token, err := loadOrCreateToken(path); err == nil || token != "" {
		t.Fatal("followed dangling symlink")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("created symlink target: %v", err)
	}
}
