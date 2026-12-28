// Package server implements burrowd: it accepts tunnel clients over WebSocket
// and proxies public HTTP requests to them.
package server

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"burrow/internal/protocol"
	"burrow/internal/wire"
)

// tunnelHost is the subdomain clients connect to.
const tunnelHost = "tunnel"

// Config holds everything a Server needs. Zero values get safe defaults.
type Config struct {
	// Domain is the parent of all tunnel names, e.g. "example.com".
	Domain string
	// Dev also accepts clients on the bare domain, because tunnel.localhost
	// does not resolve on every platform.
	Dev bool
	// TLSConfig enables HTTPS. Nil means plain HTTP.
	TLSConfig *tls.Config
	// Authenticate resolves a token to a stable, non-secret ID. Required.
	Authenticate func(token string) (id string, ok bool, err error)

	MaxTunnelsPerToken  int // Default 5.
	MaxStreamsPerTunnel int // Default 200.
	MaxHeaderBytes      int // Default 64 KiB.
	// HeaderTimeout bounds reading request headers. There is no timeout for
	// whole requests, because that would cut long-lived streams.
	HeaderTimeout time.Duration

	// ShutdownGrace is how long in-flight requests get to finish.
	ShutdownGrace time.Duration
	Wire          wire.Options
	Logger        *slog.Logger
}

// Server routes public requests to tunnels. Create it with New and run it once
// with Serve.
type Server struct {
	cfg      Config
	log      *slog.Logger
	registry *registry

	// ctx ends all tunnel sessions when cancelled.
	ctx    context.Context
	cancel context.CancelFunc

	handshakes chan struct{} // Semaphore for unauthenticated connections.

	urlScheme, urlPort string // Set by Serve before any request is handled.

	mu       sync.Mutex
	stopped  bool
	handlers sync.WaitGroup
}

func New(cfg Config) *Server {
	cfg.Domain = strings.ToLower(strings.Trim(cfg.Domain, "."))
	setDefault(&cfg.MaxTunnelsPerToken, 5)
	setDefault(&cfg.MaxStreamsPerTunnel, 200)
	setDefault(&cfg.MaxHeaderBytes, 64<<10)
	setDefault(&cfg.HeaderTimeout, 10*time.Second)
	setDefault(&cfg.ShutdownGrace, 10*time.Second)
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	s := &Server{
		cfg: cfg, log: cfg.Logger, registry: newRegistry(cfg.MaxTunnelsPerToken),
		handshakes: make(chan struct{}, maxPendingHandshakes),
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	return s
}

func setDefault[T int | time.Duration](v *T, def T) {
	if *v <= 0 {
		*v = def
	}
}

// Serve handles connections on ln until ctx is cancelled, then shuts down
// gracefully. It returns once every handler has finished.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	scheme, defaultPort := "http", "80"
	if s.cfg.TLSConfig != nil {
		scheme, defaultPort = "https", "443"
	}
	s.urlScheme = scheme
	if _, port, err := net.SplitHostPort(ln.Addr().String()); err == nil && port != defaultPort {
		s.urlPort = ":" + port
	}
	srv := &http.Server{
		Handler:           s,
		TLSConfig:         s.cfg.TLSConfig,
		ReadHeaderTimeout: s.cfg.HeaderTimeout,
		MaxHeaderBytes:    s.cfg.MaxHeaderBytes,
		// Applies only between requests on a kept-alive connection.
		IdleTimeout: 2 * time.Minute,
		ErrorLog:    slog.NewLogLogger(s.log.Handler(), slog.LevelDebug),
	}
	serveErr := make(chan error, 1)
	go func() {
		if s.cfg.TLSConfig != nil {
			serveErr <- srv.ServeTLS(ln, "", "")
		} else {
			serveErr <- srv.Serve(ln)
		}
	}()

	var err error
	select {
	case err = <-serveErr:
		_ = srv.Close() // The listener failed; open connections would linger.
	case <-ctx.Done():
		// Tunnels stay up during the grace period, or the requests being
		// drained would lose their backend.
		grace, cancel := context.WithTimeout(context.Background(), s.cfg.ShutdownGrace)
		defer cancel()
		if srv.Shutdown(grace) != nil {
			_ = srv.Close()
		}
		if err = <-serveErr; errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
	}

	s.mu.Lock()
	s.stopped = true
	s.mu.Unlock()
	s.cancel()
	s.handlers.Wait()
	return err
}

// begin registers a running handler. The lock keeps handlers.Add from racing
// with handlers.Wait, which WaitGroup forbids.
func (s *Server) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return false
	}
	s.handlers.Add(1)
	return true
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.begin() {
		http.Error(w, "server is shutting down", http.StatusServiceUnavailable)
		return
	}
	defer s.handlers.Done()

	host := normalizeHost(r.Host)
	name, isSubdomain := strings.CutSuffix(host, "."+s.cfg.Domain)
	// Routing is by hand because http.ServeMux would redirect paths it
	// considers unclean, and those belong to the app behind the tunnel.
	if (isSubdomain && name == tunnelHost) || (s.cfg.Dev && host == s.cfg.Domain) {
		if r.URL.Path == protocol.ConnectPath {
			s.handleConnect(w, r)
			return
		}
	}
	if isSubdomain {
		if t, ok := s.registry.lookup(name); ok {
			t.serve(w, r)
			return
		}
	}
	writeError(w, r, http.StatusNotFound, errorPage{
		Title:  "Tunnel not found",
		Detail: "No tunnel is connected at " + host + ". If this is yours, check that the burrow client is running.",
	})
}

func normalizeHost(hostport string) string {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

func (s *Server) publicURL(name string) string {
	return s.urlScheme + "://" + name + "." + s.cfg.Domain + s.urlPort
}
