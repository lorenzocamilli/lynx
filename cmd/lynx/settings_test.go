package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/lorenzocamilli/lynx/pkg/config"
)

func settingsCall(t *testing.T, handler http.Handler, method, body string) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(method, "/api/settings", strings.NewReader(body)))
	return recorder
}

func TestSettingsSavedAndEffective(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.yaml")
	effective := config.Default()
	handler := newSettingsHandler(path, effective, zap.NewNop())
	check := func(method, body string, port int, restart bool) {
		t.Helper()
		rec := settingsCall(t, handler, method, body)
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		var got settingsResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Port != port || got.Effective.Port != effective.Port || got.RestartRequired != restart {
			t.Fatalf("unexpected saved/effective state: %+v", got)
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("settings may be cached")
		}
	}
	check(http.MethodGet, "", effective.Port, false)
	changed := effective
	changed.Port = 9090
	changed.RedactHeaders = []string{"Cookie"}
	data, err := json.Marshal(changed)
	if err != nil {
		t.Fatal(err)
	}
	check(http.MethodPost, string(data), changed.Port, true)
	check(http.MethodGet, "", changed.Port, true)
	loaded, err := config.Load(path)
	if err != nil || loaded.Port != changed.Port {
		t.Fatalf("disk settings: %+v, %v", loaded, err)
	}
	// A fresh process considers the saved settings effective.
	restarted := newSettingsHandler(path, loaded, zap.NewNop())
	rec := settingsCall(t, restarted, http.MethodGet, "")
	var state settingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if state.RestartRequired {
		t.Fatal("restart still required after restart")
	}
	// Reverting to the effective config clears the pending restart.
	data, err = json.Marshal(effective)
	if err != nil {
		t.Fatal(err)
	}
	check(http.MethodPost, string(data), effective.Port, false)
}

func TestSettingsRejectsUnsupportedPayloads(t *testing.T) {
	t.Parallel()
	valid := `{"host":"localhost","port":8080,"logLevel":"info","maxBodyBytes":1024}`
	cases := []struct {
		body   string
		status int
	}{
		{"null", 400},
		{"[]", 400},
		{"{}", 400},
		{"", 400},
		{valid + " {}", 400},
		{valid + " junk", 400},
		{strings.Replace(valid, `"port":8080`, `"port":0`, 1), 400},
		{strings.Replace(valid, `"port":8080`, `"port":65536`, 1), 400},
		{strings.Replace(valid, `"port":8080`, `"port":1.5`, 1), 400},
		{strings.Replace(valid, `"maxBodyBytes":1024`, `"maxBodyBytes":0`, 1), 400},
		{strings.Replace(valid, `"maxBodyBytes":1024`, `"maxBodyBytes":-1`, 1), 400},
		{strings.Replace(valid, `"maxBodyBytes":1024`, `"maxBodyBytes":null`, 1), 400},
		{strings.Replace(valid, `"logLevel":"info"`, `"logLevel":"trace"`, 1), 400},
		{strings.Replace(valid, `"host":"localhost"`, `"host":""`, 1), 400},
		{strings.Replace(valid, `"port":8080`, `"unknown":true,"port":8080`, 1), 400},
		{strings.Replace(valid, `"port":8080`, `"redactHeaders":["Bad Header"],"port":8080`, 1), 400},
		{`{"host":"` + strings.Repeat("a", 65*1024) + `"}`, 413},
	}
	for i, tt := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := config.Save(path, config.Default()); err != nil {
				t.Fatal(err)
			}
			rec := settingsCall(t, newSettingsHandler(path, config.Default(), zap.NewNop()), http.MethodPost, tt.body)
			if rec.Code != tt.status {
				t.Fatalf("got %d want %d: %s", rec.Code, tt.status, rec.Body)
			}
			cfg, err := config.Load(path)
			if err != nil || cfg.Host != config.Default().Host {
				t.Fatalf("invalid POST altered disk: %+v %v", cfg, err)
			}
			if strings.TrimSpace(rec.Body.String()) == "" {
				t.Fatal("no actionable error")
			}
		})
	}
}

func TestSettingsStorageErrors(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	handler := newSettingsHandler(path, config.Default(), zap.NewNop())
	data, err := json.Marshal(config.Default())
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		rec := settingsCall(t, handler, method, string(data))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("got %d: %s", rec.Code, rec.Body)
		}
	}
}

func TestSettingsConcurrentReadsAndWrites(t *testing.T) {
	t.Parallel()
	handler := newSettingsHandler(filepath.Join(t.TempDir(), "config.yaml"), config.Default(), zap.NewNop())
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			method, body := http.MethodGet, ""
			if i%2 == 0 {
				method = http.MethodPost
				body = `{"host":"localhost","port":9090,"logLevel":"debug","maxBodyBytes":512}`
			}
			rec := settingsCall(t, handler, method, body)
			if rec.Code != http.StatusOK {
				t.Errorf("status %d: %s", rec.Code, rec.Body)
			}
		})
	}
	wg.Wait()
}

func TestSettingsDetectsEveryChangedField(t *testing.T) {
	t.Parallel()
	changes := []struct {
		name   string
		change func(*config.Config)
	}{
		{"host", func(c *config.Config) { c.Host = "localhost" }},
		{"port", func(c *config.Config) { c.Port++ }},
		{"body cap", func(c *config.Config) { c.MaxBodyBytes++ }},
		{"log level", func(c *config.Config) { c.LogLevel = "debug" }},
		{"redaction", func(c *config.Config) { c.RedactHeaders = []string{"Cookie"} }},
	}
	for _, tt := range changes {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			effective := config.Default()
			saved := effective
			tt.change(&saved)
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := config.Save(path, saved); err != nil {
				t.Fatal(err)
			}
			rec := settingsCall(t, newSettingsHandler(path, effective, zap.NewNop()), http.MethodGet, "")
			var got settingsResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if !got.RestartRequired {
				t.Fatalf("%s change did not require restart", tt.name)
			}
		})
	}
}

// A slow API client must not retain the persistence lock while receiving JSON.
type pausedSettingsWriter struct {
	*httptest.ResponseRecorder
	entered chan struct{}
	release chan struct{}
}

func (w *pausedSettingsWriter) Write(data []byte) (int, error) {
	close(w.entered)
	<-w.release
	return w.ResponseRecorder.Write(data)
}

func TestSettingsSlowResponseDoesNotBlockOtherClients(t *testing.T) {
	t.Parallel()
	handler := newSettingsHandler(filepath.Join(t.TempDir(), "config.yaml"), config.Default(), zap.NewNop())
	writer := &pausedSettingsWriter{ResponseRecorder: httptest.NewRecorder(), entered: make(chan struct{}), release: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(writer, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	}()
	defer func() { close(writer.release); <-done }()
	select {
	case <-writer.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first response never reached writer")
	}
	second := make(chan *httptest.ResponseRecorder, 1)
	go func() { second <- settingsCall(t, handler, http.MethodGet, "") }()
	select {
	case rec := <-second:
		if rec.Code != http.StatusOK {
			t.Fatalf("second request: %d", rec.Code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("slow response blocked independent settings request")
	}
}

func TestSettingsOwnsEffectiveHeaderSnapshot(t *testing.T) {
	t.Parallel()
	effective := config.Default()
	effective.RedactHeaders = []string{"Cookie"}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := config.Save(path, effective); err != nil {
		t.Fatal(err)
	}
	handler := newSettingsHandler(path, effective, zap.NewNop())
	effective.RedactHeaders[0] = "Authorization"
	rec := settingsCall(t, handler, http.MethodGet, "")
	var got settingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.RestartRequired || got.Effective.RedactHeaders[0] != "Cookie" {
		t.Fatalf("caller changed effective settings snapshot: %+v", got)
	}
}
