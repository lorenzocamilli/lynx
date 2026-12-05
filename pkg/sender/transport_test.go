package sender

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHTTPTransportRejectsUntrustedTLS(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("request reached a server with an untrusted certificate")
		w.WriteHeader(http.StatusNoContent)
	}))
	server.EnableHTTP2 = true
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()

	for _, proto := range []string{HTTPProto10, HTTPProto11, HTTPProto20} {
		t.Run(proto, func(t *testing.T) {
			ctx := context.WithValue(t.Context(), protoCtxKey{}, proto)
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := (&HTTPTransport{}).RoundTrip(req)
			if resp != nil {
				_ = resp.Body.Close()
			}
			var verificationErr *tls.CertificateVerificationError
			if !errors.As(err, &verificationErr) {
				t.Fatalf("expected certificate verification failure, got %v", err)
			}
		})
	}
}

func TestSenderTransportsVerifyTrustedTLS(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	server.EnableHTTP2 = true
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()

	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	for _, tc := range []struct {
		name      string
		transport *http.Transport
		wantMajor int
	}{
		{"HTTP1", h1OnlyTransport, 1},
		{"HTTP2", h2Transport, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Clone rather than mutating shared transports or the system trust store.
			transport := tc.transport.Clone()
			defer transport.CloseIdleConnections()
			if transport.TLSClientConfig == nil {
				transport.TLSClientConfig = &tls.Config{}
			}
			if transport.TLSClientConfig.InsecureSkipVerify {
				t.Fatal("sender transport disables TLS verification")
			}
			transport.TLSClientConfig.RootCAs = roots
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := transport.RoundTrip(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusNoContent || resp.ProtoMajor != tc.wantMajor {
				t.Fatalf("got status %d, protocol %s", resp.StatusCode, resp.Proto)
			}
		})
	}
}
