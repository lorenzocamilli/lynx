//go:build unix

package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/lorenzocamilli/lynx/pkg/config"
)

func TestSignalHelper(t *testing.T) {
	if os.Getenv("LYNX_SIGNAL_TEST") != "1" {
		return
	}
	cfg := config.Default()
	port, err := strconv.Atoi(os.Getenv("LYNX_SIGNAL_PORT"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Port = port
	if err := run(context.Background(), cfg, zap.NewNop()); err != nil {
		t.Fatal(err)
	}
}

func TestRunHandlesTerminationSignals(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, sig := range []os.Signal{syscall.SIGTERM, os.Interrupt} {
		t.Run(sig.String(), func(t *testing.T) {
			listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			port := listener.Addr().String()
			_, number, err := net.SplitHostPort(port)
			if err != nil {
				t.Fatal(err)
			}
			if err := listener.Close(); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, executable, "-test.run=^TestSignalHelper$")
			cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "LYNX_SIGNAL_TEST=1", "LYNX_SIGNAL_PORT="+number)
			var output bytes.Buffer
			cmd.Stdout = &output
			cmd.Stderr = &output
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			exited := false
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			defer func() {
				if !exited {
					_ = cmd.Process.Kill()
					if err := <-done; err != nil {
						t.Logf("signal-test child cleanup: %v", err)
					}
				}
			}()
			client := &http.Client{Timeout: 200 * time.Millisecond}
			for {
				select {
				case err := <-done:
					exited = true
					t.Fatalf("child exited before readiness: %v %s", err, output.String())
				default:
				}
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+port+"/api/token", nil)
				if err != nil {
					t.Fatal(err)
				}
				response, err := client.Do(req)
				if err == nil {
					_, copyErr := io.Copy(io.Discard, response.Body)
					closeErr := response.Body.Close()
					if copyErr == nil && closeErr == nil && response.StatusCode == http.StatusOK {
						break
					}
				}
				select {
				case <-ctx.Done():
					t.Fatal("child did not become ready")
				case <-time.After(10 * time.Millisecond):
				}
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				exited = true
				if err != nil {
					t.Fatalf("signal %v did not exit cleanly: %v %s", sig, err, output.String())
				}
			case <-ctx.Done():
				t.Fatalf("signal %v did not stop the child", sig)
			}
		})
	}
}
