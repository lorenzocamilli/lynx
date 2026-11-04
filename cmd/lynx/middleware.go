package main

import (
	"crypto/subtle"
	"net/http"
	"slices"
	"strings"

	"github.com/gorilla/mux"
)

// authNoAuthPaths are the admin endpoints reachable without a Bearer token.
// They serve public values (the admin token itself and the public CA
// certificate — never the CA private key) and are reached by header-less
// browser requests (plain navigation, an <a> download), so requiring a token
// would make them unusable. The outer admin boundary validates Host/Origin;
// the default loopback bind remains essential.
var authNoAuthPaths = map[string]bool{
	"/api/token":  true,
	"/api/ca.crt": true,
}

// newAuthMiddleware requires a valid Bearer token on every /api/* route, with
// two exceptions: the header-less allowlist above, and the SSE stream
// (/api/events), which authenticates via a `token` query param because
// EventSource cannot set an Authorization header. Non-/api routes pass through
// untouched (the embedded UI is served from the same router).
func newAuthMiddleware(token string) mux.MiddlewareFunc {
	tokenBytes := []byte(token)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Defense in depth: even misconfigured callers must not authenticate
			// SSE's absent query token against an empty configured token.
			if strings.HasPrefix(r.URL.Path, "/api/") && len(tokenBytes) == 0 {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			if authNoAuthPaths[r.URL.Path] {
				next.ServeHTTP(w, r)
				return
			}

			if r.URL.Path == "/api/events" &&
				subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("token")), tokenBytes) == 1 {
				next.ServeHTTP(w, r)
				return
			}

			if strings.HasPrefix(r.URL.Path, "/api/") {
				auth := r.Header.Get("Authorization")
				if !strings.HasPrefix(auth, "Bearer ") ||
					subtle.ConstantTimeCompare([]byte(strings.TrimPrefix(auth, "Bearer ")), tokenBytes) != 1 {
					http.Error(w, "unauthorized", http.StatusUnauthorized)
					return
				}
			}

			next.ServeHTTP(w, r)
		})
	}
}

// newCSRFMiddleware checks Origin on every method, including bootstrap GETs
// and SSE. Origin-less CLI clients and normal same-origin navigation still work.
func newCSRFMiddleware(allowedOrigins []string) mux.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origins := r.Header.Values("Origin")
			if len(origins) > 1 || (len(origins) == 1 && !slices.Contains(allowedOrigins, origins[0])) {
				http.Error(w, "forbidden origin", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
