package server

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
	"time"

	"github.com/krish2005tech/burrow/internal/protocol"

	"github.com/hashicorp/yamux"
)

// tunnel is one connected client together with the proxy that reaches it.
type tunnel struct {
	name     string
	tokenID  string
	expires  time.Time // Zero for the owner.
	guest    bool
	instance string
	session  *yamux.Session
	proxy    *httputil.ReverseProxy
	slots    chan struct{} // Semaphore bounding concurrent streams.
	events   chan protocol.RequestEvent
}

type tunnelConfig struct {
	name, tokenID, instance string
	expires                 time.Time
	guest                   bool
	hostHeader              string
	maxStreams              int
	forwarded               func(*httputil.ProxyRequest)
}

func newTunnel(cfg tunnelConfig, session *yamux.Session, log *slog.Logger) *tunnel {
	name := cfg.name
	t := &tunnel{
		name:     name,
		tokenID:  cfg.tokenID,
		expires:  cfg.expires,
		guest:    cfg.guest,
		instance: cfg.instance,
		session:  session,
		slots:    make(chan struct{}, cfg.maxStreams),
		events:   make(chan protocol.RequestEvent, 256),
	}
	t.proxy = &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			rewrite(r)
			cfg.forwarded(r)
			if cfg.hostHeader != "" {
				r.Out.Host = cfg.hostHeader
			}
		},
		Transport: &http.Transport{
			DialContext: func(context.Context, string, string) (net.Conn, error) {
				return session.OpenStream()
			},
			// A yamux stream costs no round trip to open, so pooling would gain
			// little, and it would risk sending a request down a stream whose
			// local connection the app has just closed. One stream per request
			// also makes the stream limit a simple request count.
			DisableKeepAlives: true,
			// Without this the transport would add its own Accept-Encoding and
			// silently decompress what the app sent.
			DisableCompression: true,
			// Lets the app reject an upload before the visitor sends it.
			ExpectContinueTimeout:  time.Second,
			MaxResponseHeaderBytes: 1 << 20,
			// There is deliberately no ResponseHeaderTimeout: long polling is
			// legitimate, and dead tunnels are caught by the heartbeat.
		},
		// Buffering would hold back SSE and any other slowly produced response.
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil {
				// The visitor left, so this is seen only in the log.
				w.WriteHeader(statusClientClosedRequest)
				return
			}
			log.Debug("proxy error", "tunnel", name, "err", err)
			writeError(w, r, http.StatusBadGateway, errorPage{
				Title:  "The local app is not responding",
				Detail: "The tunnel " + name + " is connected, but nothing answered on the other end. Check that the local app is running and listening on the port given to burrow.",
			})
		},
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelDebug),
	}
	return t
}

// statusClientClosedRequest is nginx's convention. HTTP defines no status for a
// visitor that leaves before the answer.
const statusClientClosedRequest = 499

func (t *tunnel) serve(rw http.ResponseWriter, r *http.Request) {
	w := &responseWriter{ResponseWriter: rw}
	start := time.Now()
	defer func() { t.report(r, w.status, time.Since(start)) }()

	select {
	case t.slots <- struct{}{}:
		defer func() { <-t.slots }()
	default:
		w.Header().Set("Retry-After", "1")
		writeError(w, r, http.StatusServiceUnavailable, errorPage{
			Title:  "Too many concurrent requests",
			Detail: "The tunnel " + t.name + " is at its limit. Try again in a moment.",
		})
		return
	}
	if r.ProtoMajor == 1 && r.ContentLength != 0 {
		// By default net/http consumes the request body before sending response
		// headers, which breaks apps that answer while still reading. If this is
		// unsupported we merely keep that default.
		_ = http.NewResponseController(w).EnableFullDuplex()
	}
	t.proxy.ServeHTTP(w, r)
}

// report queues a log event. If the client reads its log too slowly events are
// dropped, since logging must never hold up traffic.
func (t *tunnel) report(r *http.Request, status int, d time.Duration) {
	// The query is left out because it often carries secrets.
	path := r.URL.EscapedPath()
	if len(path) > 1024 {
		path = path[:1024] + "..."
	}
	select {
	case t.events <- protocol.RequestEvent{Method: r.Method, Path: path, Status: status, Duration: d}:
	default:
	}
}

func rewrite(r *httputil.ProxyRequest) {
	// The host is a placeholder: DialContext ignores it. Out.Host still carries
	// the visitor's Host header.
	r.Out.URL.Scheme = "http"
	r.Out.URL.Host = "tunnel"
	// ReverseProxy drops query parameters it cannot parse. A tunnel should be
	// transparent and leave that judgement to the app.
	r.Out.URL.RawQuery = r.In.URL.RawQuery

	// Whatever a visitor claims about its own origin is untrusted.
	for name := range r.Out.Header {
		if strings.HasPrefix(name, "X-Forwarded-") {
			delete(r.Out.Header, name)
		}
	}
	r.Out.Header.Del("Forwarded")
	r.Out.Header.Del("X-Real-Ip")
}

// setForwarded tells the app who the visitor is and which URL they used.
func (s *Server) setForwarded(r *httputil.ProxyRequest) {
	r.SetXForwarded()
	if s.cfg.SingleHost != "" {
		// The connection itself comes from the reverse proxy in front.
		r.Out.Header.Set("X-Forwarded-For", s.visitorAddr(r.In))
		r.Out.Header.Set("X-Forwarded-Proto", "https")
	}
}
