package main

import (
	"net"
	"net/http"
	"strconv"
	"strings"
)

const loopbackIPv4 = "127.0.0.1"

// adminBoundary separates browser-facing admin requests from forward-proxy
// traffic. Hostnames are explicit, never trusted because they resolve locally.
// This is a browser boundary, not remote-client authentication: non-browser
// clients can forge Host and Origin, so non-loopback binds remain unsafe.
type adminBoundary struct {
	authorities map[string]bool
	origins     []string
}

func newAdminBoundary(host string, port int) adminBoundary {
	boundary := adminBoundary{authorities: make(map[string]bool)}
	add := func(host string, port int) {
		authority := net.JoinHostPort(strings.ToLower(host), strconv.Itoa(port))
		boundary.authorities[authority] = true
		boundary.origins = append(boundary.origins, "http://"+authority)
		if port == 80 {
			authority = strings.TrimSuffix(authority, ":80")
			boundary.authorities[authority] = true
			boundary.origins = append(boundary.origins, "http://"+authority)
		}
	}
	for _, name := range []string{"localhost", loopbackIPv4, "::1"} {
		add(name, port)
	}
	if ip := net.ParseIP(host); host != "" && (ip == nil || !ip.IsUnspecified()) {
		add(host, port)
	}
	// Preserve the proxy's explicit admin alias, including navigation through
	// an HTTP proxy to http://lynx.proxy without a destination port.
	add("lynx.proxy", 80)
	add("lynx.proxy", port)
	// Next.js development rewrites target this listener. Trust only loopback
	// dev origins, and only for a loopback bind (not wildcard/remote binds).
	if host == "" || strings.EqualFold(host, "localhost") || (net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback()) {
		for _, name := range []string{"localhost", loopbackIPv4, "::1"} {
			boundary.origins = append(boundary.origins, "http://"+net.JoinHostPort(name, "3000"))
		}
	}
	return boundary
}

func (b adminBoundary) handler(admin, proxy http.Handler) http.Handler {
	admin = newCSRFMiddleware(b.origins)(admin)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			proxy.ServeHTTP(w, r)
			return
		}
		hostAllowed := b.authorities[strings.ToLower(r.Host)]
		if r.URL.IsAbs() {
			urlAllowed := b.authorities[strings.ToLower(r.URL.Host)]
			if !hostAllowed && !urlAllowed {
				proxy.ServeHTTP(w, r)
				return
			}
			// Never dispatch inconsistent authorities or non-HTTP targets to
			// admin, even if one authority happens to be on the allowlist.
			if !urlAllowed || !hostAllowed || !strings.EqualFold(r.Host, r.URL.Host) || r.URL.Scheme != "http" || r.URL.User != nil {
				http.Error(w, "forbidden admin target", http.StatusForbidden)
				return
			}
		}
		if !hostAllowed {
			http.Error(w, "forbidden admin host", http.StatusForbidden)
			return
		}
		admin.ServeHTTP(w, r)
	})
}
