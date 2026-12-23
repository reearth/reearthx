package appx

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/reearth/reearthx/log"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c" //nolint:staticcheck // see newH2CHandler.
)

// StartServer is the unified HTTP entry point for reearth services.
//
// It exists because the naive pattern — constructing http2.Server with only
// IdleTimeout and starting Echo via StartH2CServer — leaves every other
// server-level timeout unset. Slow or half-open clients can hold a
// connection open indefinitely, inflight requests accumulate, HTTP/2
// MaxConcurrentStreams (default 250) saturates, and the MongoDB connection
// pool exhausts — turning a partial slow dependency into a full service
// hang.
//
// To prevent that, this helper:
//
//   - Sets ReadHeaderTimeout, IdleTimeout, and MaxHeaderBytes explicitly on
//     http.Server so slow clients cannot hold connections open forever and
//     idle keep-alive connections get reaped.
//   - Leaves ReadTimeout and WriteTimeout unset on purpose: they cut off
//     streaming responses (SSE, WebSocket, large uploads/downloads).
//   - Wires h2c correctly and handles SIGTERM-driven graceful shutdown so
//     in-flight requests can drain before the process exits.
//
// Per-request deadlines are intentionally NOT enforced here. On Cloud Run
// the platform's request timeout already cancels r.Context() when the
// client connection closes, which is where downstream calls must honor
// ctx.Done(). Adding a middleware-level deadline would only duplicate that
// behavior and force every streaming route to opt out via a skipper.
//
// Defaults are tuned for Cloud Run request/idle limits.

// ServerConfig configures the unified HTTP server exposed by StartServer.
// A zero value on a duration or size field means "apply the default".
type ServerConfig struct {
	// Host is the bind interface. Empty means all interfaces.
	Host string
	// Port is the bind port. Ignored when Listener is set.
	Port int
	// Listener, if non-nil, is used directly and overrides Host/Port.
	// Useful for tests or when binding to an inherited socket.
	Listener net.Listener
	// Handler receives requests. Typically an *echo.Echo. Required.
	Handler http.Handler

	// H2C enables cleartext HTTP/2 (needed for gRPC/h2c behind Cloud Run).
	H2C bool
	// MaxConcurrentStreams caps HTTP/2 concurrent streams per connection.
	// Zero keeps the http2 default (250).
	MaxConcurrentStreams uint32

	// ReadHeaderTimeout bounds the request-header read phase.
	ReadHeaderTimeout time.Duration
	// IdleTimeout bounds keep-alive idle time between requests.
	IdleTimeout time.Duration
	// MaxHeaderBytes bounds the request-header size.
	MaxHeaderBytes int

	// ShutdownTimeout bounds graceful shutdown once ctx is canceled.
	ShutdownTimeout time.Duration
}

const (
	defaultReadHeaderTimeout = 60 * time.Second
	defaultIdleTimeout       = 15 * time.Minute
	defaultMaxHeaderBytes    = 1 << 20
	defaultShutdownTimeout   = 30 * time.Second
)

// StartServer binds an HTTP server, serves until ctx is canceled, and then
// gracefully shuts down. It returns nil on a clean shutdown or the first
// non-ErrServerClosed error from the server.
func StartServer(ctx context.Context, cfg ServerConfig) error {
	if cfg.Handler == nil {
		return errors.New("appx: ServerConfig.Handler is required")
	}
	applyServerDefaults(&cfg)

	handler := cfg.Handler
	if cfg.H2C {
		handler = newH2CHandler(handler, cfg)
	}

	ln := cfg.Listener
	if ln == nil {
		var err error
		ln, err = net.Listen("tcp", net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)))
		if err != nil {
			return err
		}
	}

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		IdleTimeout:       cfg.IdleTimeout,
		MaxHeaderBytes:    cfg.MaxHeaderBytes,
		// BaseContext must NOT derive from ctx: ctx is the shutdown signal
		// context, and deriving request contexts from it would cancel every
		// in-flight request the instant SIGTERM fires, defeating graceful
		// drain. srv.Shutdown alone stops new connections and drains in-flight
		// requests. Per-request cancellation comes from the connection
		// closing (e.g. Cloud Run's request timeout), not from this context.
		BaseContext: func(net.Listener) context.Context { return context.Background() },
	}

	errCh := make(chan error, 1)
	go func() {
		log.Infof("appx: http server listening on %s (h2c=%v)", ln.Addr(), cfg.H2C)
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		log.Infof("appx: shutting down http server (timeout=%s)", cfg.ShutdownTimeout)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return err
	}
	return <-errCh
}

func applyServerDefaults(cfg *ServerConfig) {
	if cfg.ReadHeaderTimeout == 0 {
		cfg.ReadHeaderTimeout = defaultReadHeaderTimeout
	}
	if cfg.IdleTimeout == 0 {
		cfg.IdleTimeout = defaultIdleTimeout
	}
	if cfg.MaxHeaderBytes == 0 {
		cfg.MaxHeaderBytes = defaultMaxHeaderBytes
	}
	if cfg.ShutdownTimeout == 0 {
		cfg.ShutdownTimeout = defaultShutdownTimeout
	}
}

// newH2CHandler serves cleartext HTTP/2 both with prior knowledge and through Upgrade: h2c.
// x/net h2c reads the end of a prior-knowledge preface after hijacking with no deadline, so that path is served here with ReadHeaderTimeout as the deadline.
//
//nolint:staticcheck // x/net h2c is deprecated, but net/http has no Upgrade: h2c path and only bounds the preface read from later Go 1.26 patches.
func newH2CHandler(h http.Handler, cfg ServerConfig) http.Handler {
	h2s := &http2.Server{
		IdleTimeout:          cfg.IdleTimeout,
		MaxConcurrentStreams: cfg.MaxConcurrentStreams,
	}
	upgrade := h2c.NewHandler(h, h2s)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PRI" || len(r.Header) != 0 || r.URL.Path != "*" || r.Proto != "HTTP/2.0" {
			upgrade.ServeHTTP(w, r)
			return
		}

		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()

		// The request line consumed "PRI * HTTP/2.0\r\n\r\n"; the preface ends with these bytes.
		const prefaceEnd = "SM\r\n\r\n"
		if err := conn.SetReadDeadline(time.Now().Add(cfg.ReadHeaderTimeout)); err != nil {
			return
		}
		buf := make([]byte, len(prefaceEnd))
		if _, err := io.ReadFull(rw, buf); err != nil || string(buf) != prefaceEnd {
			return
		}
		if err := conn.SetReadDeadline(time.Time{}); err != nil {
			return
		}

		base, _ := r.Context().Value(http.ServerContextKey).(*http.Server)
		h2s.ServeConn(&bufferedConn{Conn: conn, r: rw.Reader}, &http2.ServeConnOpts{
			Context:          r.Context(),
			BaseConfig:       base,
			Handler:          h,
			SawClientPreface: true,
		})
	})
}

// bufferedConn reads what the hijacked connection had already buffered before reading the connection itself.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	if c.r == nil {
		return c.Conn.Read(p)
	}
	n := c.r.Buffered()
	if n == 0 {
		c.r = nil
		return c.Conn.Read(p)
	}
	if n < len(p) {
		p = p[:n]
	}
	return c.r.Read(p)
}
