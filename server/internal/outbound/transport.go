package outbound

import (
	"context"
	"net"
	"net/http"
	"time"
)

// Transport creates an isolated connection pool. Operator-configured peers
// retain proxy support. A guarded dialer must connect directly to the
// validated address, so an environment proxy cannot bypass DNS checks.
func Transport(timeout time.Duration, dial func(context.Context, string, string) (net.Conn, error)) *http.Transport {
	t := &http.Transport{
		MaxIdleConns: 32, MaxIdleConnsPerHost: 8, MaxConnsPerHost: 32,
		IdleConnTimeout: 30 * time.Second, TLSHandshakeTimeout: min(timeout, 5*time.Second),
		ResponseHeaderTimeout: timeout, MaxResponseHeaderBytes: 64 << 10,
		ExpectContinueTimeout: time.Second,
	}
	if dial == nil {
		t.Proxy = http.ProxyFromEnvironment
		d := &net.Dialer{Timeout: min(timeout, 5*time.Second), KeepAlive: 30 * time.Second}
		dial = d.DialContext
	}
	// net/http can outlive a canceled request while establishing a pooled
	// connection. Give DNS and the entire address list a deadline of their own.
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, min(timeout, 5*time.Second))
		defer cancel()
		return dial(ctx, network, addr)
	}
	return t
}

// A single pool for signed package downloads across registry refreshes.
// Host and URL policies are still evaluated before every request.
var downloadTransport = Transport(30*time.Second, publicDialContext)

func NoRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
