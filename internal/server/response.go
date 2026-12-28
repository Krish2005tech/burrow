package server

import (
	"bufio"
	"net"
	"net/http"
)

// responseWriter records the status for the client's log and adjusts what
// ReverseProxy does with upgraded connections.
type responseWriter struct {
	http.ResponseWriter
	status int
}

func (w *responseWriter) WriteHeader(status int) {
	// 1xx responses are interim; the real status is still to come.
	if w.status == 0 && status >= 200 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *responseWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(p)
}

// Unwrap gives http.ResponseController access to flushing and the like.
func (w *responseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Hijack is called for protocol upgrades.
func (w *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, brw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	w.status = http.StatusSwitchingProtocols
	// If the connection offers CloseWrite, ReverseProxy only half-closes it when
	// the backend ends and then waits for the visitor to hang up. A visitor that
	// never does would hold its stream slot forever and block shutdown. Tunnel
	// streams are never half-closed, so once one side ends nothing is lost by
	// closing both.
	return struct{ net.Conn }{conn}, brw, nil
}
