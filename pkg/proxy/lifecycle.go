package proxy

import (
	"bufio"
	"context"
	"net"
	"net/http"
)

// Shutdown permanently stops admission, cancels proxy operations, closes hijacked
// CONNECT/upgrade connections and waits for handlers. A timeout does not imply
// those handlers have exited; another call can finish waiting safely.
func (p *Proxy) Shutdown(ctx context.Context) error {
	p.mu.Lock()
	if !p.stopping {
		p.stopping = true
		p.cancel()
		connections := make([]net.Conn, 0, len(p.connections))
		for conn := range p.connections {
			connections = append(connections, conn)
		}
		go func() {
			for _, conn := range connections {
				_ = conn.Close()
			}
			p.transport.CloseIdleConnections()
			p.handlers.Wait()
			close(p.done)
		}()
	}
	p.mu.Unlock()

	select {
	case <-p.done:
		return nil
	default:
	}
	select {
	case <-p.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// trackingWriter intercepts all hijacks, including those performed internally
// by ReverseProxy for HTTP 101. ResponseController follows Unwrap for flushing.
type trackingWriter struct {
	http.ResponseWriter
	proxy *Proxy
}

func (w trackingWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w trackingWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, buffered, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	tracked := &trackedConn{Conn: conn, proxy: w.proxy}
	w.proxy.mu.Lock()
	if w.proxy.stopping {
		w.proxy.mu.Unlock()
		_ = conn.Close()
		return nil, nil, net.ErrClosed
	}
	w.proxy.connections[tracked] = struct{}{}
	w.proxy.mu.Unlock()
	return tracked, buffered, nil
}

type trackedConn struct {
	net.Conn
	proxy *Proxy
}

func (c *trackedConn) Close() error {
	err := c.Conn.Close()
	c.proxy.mu.Lock()
	delete(c.proxy.connections, c)
	c.proxy.mu.Unlock()
	return err
}
