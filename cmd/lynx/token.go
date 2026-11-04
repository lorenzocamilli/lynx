package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/mitchellh/go-homedir"
)

func loadOrCreateToken(path string) (token string, err error) {
	expanded, err := homedir.Expand(path)
	if err != nil {
		return "", fmt.Errorf("failed to expand token path: %w", err)
	}
	data, err := os.ReadFile(expanded)
	if err == nil {
		token = strings.TrimSpace(string(data))
		decoded, decodeErr := hex.DecodeString(token)
		if decodeErr != nil || len(decoded) != 32 {
			return "", errors.New("invalid token file: expected 64 hexadecimal characters; repair or remove it before restarting")
		}
		return token, nil
	}
	if !os.IsNotExist(err) {
		return "", fmt.Errorf("failed to read token file: %w", err)
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("failed to generate token: %w", err)
	}
	token = hex.EncodeToString(buf)
	if err := os.MkdirAll(filepath.Dir(expanded), 0o700); err != nil {
		return "", fmt.Errorf("failed to create token directory: %w", err)
	}
	// Do not overwrite a dangling symlink or another process's token. A failed
	// or interrupted creation stays on disk and must fail validation next time.
	file, err := os.OpenFile(expanded, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("failed to create token file: %w", err)
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("failed to close token file: %w", closeErr))
		}
		if err != nil {
			token = ""
		}
	}()
	if n, err := file.WriteString(token); err != nil {
		return "", fmt.Errorf("failed to write token file: %w", err)
	} else if n != len(token) {
		return "", fmt.Errorf("failed to write token file: %w", io.ErrShortWrite)
	}
	if err := file.Sync(); err != nil {
		return "", fmt.Errorf("failed to sync token file: %w", err)
	}
	return token, nil
}
