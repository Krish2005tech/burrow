package server

import (
	"bufio"
	"net"
	"net/http"
)

// responseWriter adjusts what ReverseProxy does with the visitor's connection.
type responseWriter struct {
	http.ResponseWriter
}

// Unwrap gives http.ResponseController access to flushing and the like.
func (w *responseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Hijack is called for protocol upgrades.
func (w *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, brw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	// If the connection offers CloseWrite, ReverseProxy only half-closes it when
	// the backend ends and then waits for the visitor to hang up. A visitor that
	// never does would hold its stream slot forever and block shutdown. Tunnel
	// streams are never half-closed, so once one side ends nothing is lost by
	// closing both.
	return struct{ net.Conn }{conn}, brw, nil
}
