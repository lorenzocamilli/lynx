package proxy

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
	"sync"
	"time"

	"github.com/oklog/ulid"

	"github.com/lorenzocamilli/lynx/pkg/log"
)

// ulidEntropy is the entropy source for request ULIDs. crypto/rand.Reader is
// safe for concurrent use; a shared *math/rand.Rand is not, and the proxy
// generates ULIDs from many goroutines at once.
var ulidEntropy = rand.Reader

type contextKey int

const (
	reqIDKey contextKey = iota
	reqStartKey
	reqDurationKey
)

// Proxy implements http.Handler and offers MITM behaviour for modifying
// HTTP requests and responses.
type Proxy struct {
	mu          sync.Mutex
	stopping    bool
	ctx         context.Context //nolint:containedctx // Service-owned lifetime cancels every in-flight proxy operation.
	cancel      context.CancelFunc
	handlers    sync.WaitGroup
	done        chan struct{}
	connections map[net.Conn]struct{}
	transport   *http.Transport

	certConfig *CertConfig
	handler    http.Handler
	logger     log.Logger

	// TODO: Add mutex for modifier funcs.
	reqModifiers []RequestModifyMiddleware
	resModifiers []ResponseModifyMiddleware
}

type Config struct {
	CACert *x509.Certificate
	CAKey  crypto.PrivateKey
	Logger log.Logger
}

// NewProxy returns a new Proxy.
func NewProxy(cfg Config) (*Proxy, error) {
	certConfig, err := NewCertConfig(cfg.CACert, cfg.CAKey)
	if err != nil {
		return nil, err
	}

	lifetime, cancel := context.WithCancel(context.Background())
	p := &Proxy{
		ctx:          lifetime,
		cancel:       cancel,
		done:         make(chan struct{}),
		connections:  make(map[net.Conn]struct{}),
		certConfig:   certConfig,
		reqModifiers: make([]RequestModifyMiddleware, 0),
		resModifiers: make([]ResponseModifyMiddleware, 0),
		logger:       cfg.Logger,
	}

	if p.logger == nil {
		p.logger = log.NewNopLogger()
	}

	transport := &http.Transport{
		// Values taken from `http.DefaultTransport`.
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,

		// Non-default transport values.
		DisableCompression: true,
	}

	p.transport = transport
	p.handler = &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(r *httputil.ProxyRequest) {
			// Lynx inspects/proxies raw traffic; query bytes are not used for
			// authorization. Preserve malformed/ambiguous queries instead of
			// Rewrite's default normalization, before user edits are applied.
			r.Out.URL.RawQuery = r.In.URL.RawQuery
			p.modifyRequest(r.Out)
		},
		ModifyResponse: p.modifyResponse,
		ErrorHandler:   p.errorHandler,
	}

	return p, nil
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	if p.stopping {
		p.mu.Unlock()
		http.Error(w, "proxy is shutting down", http.StatusServiceUnavailable)
		return
	}
	p.handlers.Add(1)
	p.mu.Unlock()
	defer p.handlers.Done()
	ctx, cancel := context.WithCancel(r.Context())
	stop := context.AfterFunc(p.ctx, cancel)
	defer stop()
	defer cancel()
	*r = *r.WithContext(ctx)
	w = trackingWriter{ResponseWriter: w, proxy: p}

	if r.Method == http.MethodConnect {
		p.handleConnect(w, r)
		return
	}

	reqID := ulid.MustNew(ulid.Timestamp(time.Now()), ulidEntropy)
	ctx = context.WithValue(r.Context(), reqIDKey, reqID)
	*r = *r.WithContext(ctx)

	p.handler.ServeHTTP(w, r)
}

func (p *Proxy) UseRequestModifier(fn ...RequestModifyMiddleware) {
	p.reqModifiers = append(p.reqModifiers, fn...)
}

func (p *Proxy) UseResponseModifier(fn ...ResponseModifyMiddleware) {
	p.resModifiers = append(p.resModifiers, fn...)
}

func (p *Proxy) modifyRequest(r *http.Request) {
	// Fix r.URL for HTTPS requests after CONNECT.
	if r.URL.Scheme == "" {
		r.URL.Host = r.Host
		r.URL.Scheme = "https"
	}

	// Setting `X-Forwarded-For` to `nil` ensures that http.ReverseProxy doesn't
	// set this header.
	r.Header["X-Forwarded-For"] = nil

	// Strip unsupported encodings.
	if acceptEncs := r.Header.Get("Accept-Encoding"); acceptEncs != "" {
		directives := strings.Split(acceptEncs, ",")
		updated := make([]string, 0, len(directives))

		for _, directive := range directives {
			stripped := strings.TrimSpace(directive)
			if strings.HasPrefix(stripped, "*") || strings.HasPrefix(stripped, "gzip") {
				updated = append(updated, stripped)
			}
		}

		if len(updated) == 0 {
			r.Header.Del("Accept-Encoding")
		} else {
			r.Header.Set("Accept-Encoding", strings.Join(updated, ", "))
		}
	}

	fn := nopReqModifier

	for i := len(p.reqModifiers) - 1; i >= 0; i-- {
		fn = p.reqModifiers[i](fn)
	}

	fn(r)

	// Stamped after the request modifier chain (which may block for a long
	// time on intercept) so the measured duration reflects only the actual
	// upstream round trip, not time spent paused in the UI.
	*r = *r.WithContext(WithRequestStart(r.Context(), time.Now()))
}

func (p *Proxy) modifyResponse(res *http.Response) error {
	// Measured before the response modifier chain (which may itself block on
	// intercept) so the stored duration reflects only the upstream round trip.
	if start, ok := RequestStartFromContext(res.Request.Context()); ok {
		duration := time.Since(start)
		*res.Request = *res.Request.WithContext(WithRequestDuration(res.Request.Context(), duration))
	}

	fn := nopResModifier

	// TODO: Make decompressing gzip formatted response bodies a configurable project setting.
	if err := gunzipResponseBody(res); err != nil {
		return fmt.Errorf("proxy: failed to gunzip response body: %w", err)
	}

	for i := len(p.resModifiers) - 1; i >= 0; i-- {
		fn = p.resModifiers[i](fn)
	}

	return fn(res)
}

func WithRequestID(ctx context.Context, id ulid.ULID) context.Context {
	return context.WithValue(ctx, reqIDKey, id)
}

func RequestIDFromContext(ctx context.Context) (ulid.ULID, bool) {
	id, ok := ctx.Value(reqIDKey).(ulid.ULID)
	return id, ok
}

func WithRequestStart(ctx context.Context, t time.Time) context.Context {
	return context.WithValue(ctx, reqStartKey, t)
}

func RequestStartFromContext(ctx context.Context) (time.Time, bool) {
	t, ok := ctx.Value(reqStartKey).(time.Time)
	return t, ok
}

func WithRequestDuration(ctx context.Context, d time.Duration) context.Context {
	return context.WithValue(ctx, reqDurationKey, d)
}

// RequestDurationFromContext returns the upstream round-trip duration, i.e.
// the time between the end of the request modifier chain (after any
// intercept block) and the start of the response modifier chain (before any
// intercept block on the response). Only set for requests that went through
// Proxy.modifyResponse.
func RequestDurationFromContext(ctx context.Context) (time.Duration, bool) {
	d, ok := ctx.Value(reqDurationKey).(time.Duration)
	return d, ok
}

// handleConnect hijacks the incoming HTTP request and sets up an HTTP tunnel.
// During the TLS handshake with the client, we use the proxy's CA config to
// create a certificate on-the-fly.
func (p *Proxy) handleConnect(w http.ResponseWriter, req *http.Request) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		p.logger.Errorw("ResponseWriter is not a http.Hijacker.",
			"type", fmt.Sprintf("%T", w))
		writeError(w, http.StatusServiceUnavailable)

		return
	}

	w.WriteHeader(http.StatusOK)

	clientConn, _, err := hj.Hijack()
	if err != nil {
		p.logger.Errorw("Hijacking client connection failed.",
			"error", err)
		writeError(w, http.StatusServiceUnavailable)

		return
	}
	defer clientConn.Close()

	// Secure connection to client.
	tlsConn, err := p.clientTLSConn(req.Context(), clientConn)
	if err != nil {
		p.logger.Errorw("Securing client connection failed.",
			"error", err,
			"remoteAddr", clientConn.RemoteAddr().String())

		return
	}

	clientConnNotify := &ConnNotify{Conn: tlsConn, closed: make(chan struct{})}
	l := &OnceAcceptListener{c: clientConnNotify}

	// One-shot listener wrapping a single already-established, hijacked MITM
	// connection. http.Server read/write timeouts would break streamed and
	// long-lived proxied responses, so they are intentionally omitted here.
	tunnelServer := &http.Server{ //nolint:gosec // Connection-owned stream; shutdown closes the tracked hijack and cancels this base context.
		Handler:     p,
		BaseContext: func(net.Listener) context.Context { return req.Context() },
	}
	err = tunnelServer.Serve(l)
	if err != nil && !errors.Is(err, ErrAlreadyAccepted) {
		p.logger.Errorw("Serving HTTP request failed.",
			"error", err)
	}

	<-clientConnNotify.closed
}

func (p *Proxy) clientTLSConn(ctx context.Context, conn net.Conn) (*tls.Conn, error) {
	tlsConfig := p.certConfig.TLSConfig()

	tlsConn := tls.Server(conn, tlsConfig)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		tlsConn.Close()
		return nil, fmt.Errorf("handshake error: %w", err)
	}

	return tlsConn, nil
}

func (p *Proxy) errorHandler(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case !errors.Is(err, context.Canceled):
		p.logger.Errorw("Failed to proxy request.",
			"error", err)
	case errors.Is(err, context.Canceled):
		p.logger.Debugw("Proxy request was cancelled.")
	}

	w.WriteHeader(http.StatusBadGateway)
}

func writeError(w http.ResponseWriter, code int) {
	http.Error(w, http.StatusText(code), code)
}
