package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"sync"

	"go.uber.org/zap"

	"github.com/lorenzocamilli/lynx/pkg/config"
)

// Top-level config fields describe saved settings, preserving the original API
// shape. Effective settings are immutable until restart, not live-reconfigured.
type settingsResponse struct {
	config.Config
	Effective       config.Config `json:"effective"`
	RestartRequired bool          `json:"restartRequired"`
}

func newSettingsHandler(path string, effective config.Config, logger *zap.Logger) http.Handler {
	effective.RedactHeaders = slices.Clone(effective.RedactHeaders)
	// Serialize local reads/writes so a GET cannot observe an in-progress save.
	var mu sync.Mutex
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var saved config.Config
		switch r.Method {
		case http.MethodGet:
			mu.Lock()
			var err error
			saved, err = config.Load(path)
			mu.Unlock()
			if err != nil {
				logger.Error("Failed to load saved config.", zap.Error(err))
				http.Error(w, "failed to load saved settings; check the configuration file", http.StatusInternalServerError)
				return
			}
		case http.MethodPost:
			// Config JSON is small; this is independent of the proxy's capture cap.
			r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
			dec := json.NewDecoder(r.Body)
			dec.DisallowUnknownFields()
			var input *config.Config
			if err := dec.Decode(&input); err != nil {
				settingsDecodeError(w, err)
				return
			}
			if input == nil {
				http.Error(w, "settings must be a JSON object", http.StatusBadRequest)
				return
			}
			if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
				if err == nil {
					err = errors.New("expected a single JSON object")
				}
				settingsDecodeError(w, err)
				return
			}
			if err := input.Validate(); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			err := config.Save(path, *input)
			mu.Unlock()
			if err != nil {
				logger.Error("Failed to save config.", zap.Error(err))
				http.Error(w, "failed to save settings; check configuration path permissions", http.StatusInternalServerError)
				return
			}
			saved = *input
		default:
			w.Header().Set("Allow", "GET, POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		restart := saved.Host != effective.Host || saved.Port != effective.Port ||
			saved.MaxBodyBytes != effective.MaxBodyBytes || saved.LogLevel != effective.LogLevel ||
			!slices.Equal(saved.RedactHeaders, effective.RedactHeaders)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(settingsResponse{Config: saved, Effective: effective, RestartRequired: restart})
	})
}

func settingsDecodeError(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(w, "settings body exceeds 64 KiB", http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(w, "invalid settings JSON: "+err.Error(), http.StatusBadRequest)
}
