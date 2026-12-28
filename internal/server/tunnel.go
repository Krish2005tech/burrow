package server

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
	"time"

	"github.com/hashicorp/yamux"
)

// tunnel is one connected client together with the proxy that reaches it.
type tunnel struct {
	name    string
	session *yamux.Session
	proxy   *httputil.ReverseProxy
}

func newTunnel(name string, session *yamux.Session, log *slog.Logger) *tunnel {
	t := &tunnel{name: name, session: session}
	t.proxy = &httputil.ReverseProxy{
		Rewrite: rewrite,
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
			ExpectContinueTimeout: time.Second,
		},
		// Buffering would hold back SSE and any other slowly produced response.
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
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

func (t *tunnel) serve(w http.ResponseWriter, r *http.Request) {
	if r.ProtoMajor == 1 && r.ContentLength != 0 {
		// By default net/http consumes the request body before sending response
		// headers, which breaks apps that answer while still reading. If this is
		// unsupported we merely keep that default.
		_ = http.NewResponseController(w).EnableFullDuplex()
	}
	t.proxy.ServeHTTP(&responseWriter{w}, r)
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
	r.SetXForwarded()
}
