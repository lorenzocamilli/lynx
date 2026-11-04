package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
)

func TestAdminBoundaryAuthentication(t *testing.T) {
	boundary := newAdminBoundary("127.0.0.1", 8080)
	router := mux.NewRouter().SkipClean(true).StrictSlash(true)
	router.Use(newAuthMiddleware(testToken))
	router.PathPrefix("/").HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/token" {
			_, _ = io.WriteString(w, testToken)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	handler := boundary.handler(router, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("origin-form admin request reached forward proxy")
		w.WriteHeader(http.StatusBadGateway)
	}))
	endpoints := []struct {
		path, method string
		requiresAuth bool
	}{
		{"/api/token", http.MethodGet, false},
		{"/api/events", http.MethodGet, true},
		{"/api/graphql/", http.MethodPost, true},
	}
	for _, endpoint := range endpoints {
		for _, tc := range []struct {
			name, host, origin, auth, query string
			want                            int
		}{
			{name: "bootstrap or missing auth", host: "localhost:8080", want: http.StatusUnauthorized},
			{name: "valid bearer", host: "localhost:8080", auth: "Bearer " + testToken, want: http.StatusNoContent},
			{name: "invalid bearer", host: "localhost:8080", auth: "Bearer wrong", want: http.StatusUnauthorized},
			{name: "hostile host with valid token", host: "attacker.example:8080", auth: "Bearer " + testToken, want: http.StatusForbidden},
			{name: "hostile origin with valid token", host: "localhost:8080", origin: "https://attacker.example", auth: "Bearer " + testToken, want: http.StatusForbidden},
			{name: "opaque origin", host: "localhost:8080", origin: "null", auth: "Bearer " + testToken, want: http.StatusForbidden},
			{name: "same origin", host: "localhost:8080", origin: "http://localhost:8080", auth: "Bearer " + testToken, want: http.StatusNoContent},
			{name: "loopback dev origin", host: "localhost:8080", origin: "http://localhost:3000", auth: "Bearer " + testToken, want: http.StatusNoContent},
			{name: "hostile dev origin", host: "localhost:8080", origin: "http://attacker.example:3000", auth: "Bearer " + testToken, want: http.StatusForbidden},
			{name: "wrong scheme", host: "localhost:8080", origin: "https://localhost:8080", auth: "Bearer " + testToken, want: http.StatusForbidden},
			{name: "wrong origin port", host: "localhost:8080", origin: "http://localhost:8081", auth: "Bearer " + testToken, want: http.StatusForbidden},
			{name: "hostile host and origin", host: "attacker.example:8080", origin: "http://attacker.example:8080", want: http.StatusForbidden},
			{name: "valid query token", host: "localhost:8080", query: "?token=" + testToken, want: http.StatusUnauthorized},
			{name: "invalid query token", host: "localhost:8080", query: "?token=wrong", want: http.StatusUnauthorized},
			{name: "hostile host with query token", host: "attacker.example:8080", query: "?token=" + testToken, want: http.StatusForbidden},
			{name: "hostile origin with query token", host: "localhost:8080", origin: "https://attacker.example", query: "?token=" + testToken, want: http.StatusForbidden},
		} {
			t.Run(endpoint.path+"/"+tc.name, func(t *testing.T) {
				want := tc.want
				if !endpoint.requiresAuth && want != http.StatusForbidden {
					want = http.StatusOK
				}
				if endpoint.path == "/api/events" && tc.name == "valid query token" {
					want = http.StatusNoContent
				}
				req := httptest.NewRequest(endpoint.method, endpoint.path+tc.query, nil)
				req.Host = tc.host
				if tc.origin != "" {
					req.Header.Set("Origin", tc.origin)
				}
				if tc.auth != "" {
					req.Header.Set("Authorization", tc.auth)
				}
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				if rec.Code != want {
					t.Fatalf("status %d, want %d: %s", rec.Code, want, rec.Body.String())
				}
				if want != http.StatusOK && rec.Body.String() == testToken {
					t.Fatal("disclosed token")
				}
			})
		}
	}
}

func TestAdminBoundaryDispatch(t *testing.T) {
	for _, tc := range []struct {
		name, bind, target, host, origin string
		method                           string
		want                             int
	}{
		{name: "IPv4", bind: "127.0.0.1", target: "/", host: "127.0.0.1:8080", want: 201},
		{name: "IPv6", bind: "::1", target: "/", host: "[::1]:8080", origin: "http://[::1]:8080", want: 201},
		{name: "case insensitive hostname", bind: "localhost", target: "/", host: "LOCALHOST:8080", want: 201},
		{name: "configured hostname", bind: "lynx.internal", target: "/", host: "lynx.internal:8080", origin: "http://lynx.internal:8080", want: 201},
		{name: "configured IPv4", bind: "192.0.2.1", target: "/", host: "192.0.2.1:8080", want: 201},
		{name: "configured IPv6", bind: "2001:db8::1", target: "/", host: "[2001:db8::1]:8080", want: 201},
		{name: "alias origin form", bind: "127.0.0.1", target: "/", host: "lynx.proxy", origin: "http://lynx.proxy", want: 201},
		{name: "alias through proxy", bind: "127.0.0.1", target: "http://lynx.proxy/api/token", host: "lynx.proxy", want: 201},
		{name: "absolute localhost", bind: "127.0.0.1", target: "http://localhost:8080/api/token", host: "localhost:8080", want: 201},
		{name: "host suffix attack", target: "/api/token", host: "localhost.attacker.example:8080", want: 403},
		{name: "wrong port", target: "/api/token", host: "localhost:8081", want: 403},
		{name: "missing host", target: "/api/token", host: "", want: 403},
		{name: "unconfigured hostname", target: "/api/token", host: "lynx.internal:8080", want: 403},
		{name: "wildcard bind not trusted authority", bind: "0.0.0.0", target: "/api/token", host: "0.0.0.0:8080", want: 403},
		{name: "IPv6 wildcard not trusted authority", bind: "::", target: "/api/token", host: "[::]:8080", want: 403},
		{name: "wildcard bind still allows loopback", bind: "0.0.0.0", target: "/api/token", host: "localhost:8080", want: 201},
		{name: "remote bind rejects dev origin", bind: "192.0.2.1", target: "/api/token", host: "192.0.2.1:8080", origin: "http://localhost:3000", want: 403},
		{name: "hostile absolute target is proxied not admin", target: "http://attacker.example/api/token", host: "attacker.example", origin: "http://attacker.example", want: 202},
		{name: "CONNECT always proxy", method: http.MethodConnect, target: "localhost:8080", host: "localhost:8080", want: 202},
		{name: "absolute target spoofed host", target: "http://attacker.example/api/token", host: "localhost:8080", want: 403},
		{name: "absolute admin target hostile host", target: "http://localhost:8080/api/token", host: "attacker.example", want: 403},
		{name: "absolute admin HTTPS rejected", target: "https://localhost:8080/api/token", host: "localhost:8080", want: 403},
		{name: "userinfo in admin target", target: "http://user@localhost:8080/api/token", host: "localhost:8080", want: 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newAdminBoundary(tc.bind, 8080)
			handler := b.handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(201) }), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(202) }))
			method := tc.method
			if method == "" {
				method = http.MethodGet
			}
			req := httptest.NewRequest(method, tc.target, nil)
			req.Host = tc.host
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

func TestAdminBoundaryRejectsDuplicateOrigin(t *testing.T) {
	b := newAdminBoundary("127.0.0.1", 8080)
	reached := false
	handler := b.handler(okHandler(&reached), okHandler(&reached))
	req := httptest.NewRequest(http.MethodGet, "/api/token", nil)
	req.Host = "localhost:8080"
	req.Header.Add("Origin", "http://localhost:8080")
	req.Header.Add("Origin", "https://attacker.example")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || reached {
		t.Fatal("duplicate Origin accepted")
	}
}

func TestEmptyConfiguredTokenFailsClosed(t *testing.T) {
	for _, path := range []string{"/api/events", "/api/events?token=", "/api/graphql/", "/api/token"} {
		reached := false
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		newAuthMiddleware("")(okHandler(&reached)).ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized || reached {
			t.Fatalf("empty token authenticated %s", path)
		}
	}
}

func TestAdminBoundaryOverHTTP(t *testing.T) {
	b := newAdminBoundary("127.0.0.1", 8080)
	router := mux.NewRouter().StrictSlash(true)
	router.Use(newAuthMiddleware(testToken))
	router.Path("/api/token").Methods(http.MethodGet).HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, testToken)
	})
	router.Path("/api/graphql/").HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	server := httptest.NewServer(b.handler(router, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })))
	defer server.Close()
	client := server.Client()
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	for _, tc := range []struct {
		path, host, origin string
		want               int
	}{
		{"/api/token", "localhost:8080", "", http.StatusOK},
		{"/api/token", "rebinding.attacker.example:8080", "", http.StatusForbidden},
		{"/api/token", "localhost:8080", "https://attacker.example", http.StatusForbidden},
		// The outer boundary must reject before StrictSlash can redirect.
		{"/api/graphql", "rebinding.attacker.example:8080", "", http.StatusForbidden},
		{"/api/graphql", "localhost:8080", "https://attacker.example", http.StatusForbidden},
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = tc.host
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, readErr := io.ReadAll(resp.Body)
		closeErr := resp.Body.Close()
		if readErr != nil || closeErr != nil {
			t.Fatalf("response read/close failed: %v, %v", readErr, closeErr)
		}
		if resp.StatusCode != tc.want {
			t.Fatalf("%s Host=%s Origin=%s: status %d, want %d", tc.path, tc.host, tc.origin, resp.StatusCode, tc.want)
		}
		if tc.want == http.StatusOK && string(body) != testToken {
			t.Fatal("bootstrap failed")
		}
		if tc.want != http.StatusOK && strings.Contains(string(body), testToken) {
			t.Fatal("token disclosed")
		}
	}
}

func TestAdminBoundaryDefaultPort(t *testing.T) {
	b := newAdminBoundary("127.0.0.1", 80)
	for _, host := range []string{"localhost", "localhost:80", "127.0.0.1", "127.0.0.1:80", "[::1]", "[::1]:80"} {
		reached := false
		req := httptest.NewRequest(http.MethodGet, "/api/token", nil)
		req.Host = host
		req.Header.Set("Origin", "http://"+host)
		rec := httptest.NewRecorder()
		b.handler(okHandler(&reached), okHandler(&reached)).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !reached {
			t.Fatalf("default HTTP port rejected: %s", host)
		}
	}
}
