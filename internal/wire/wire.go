// Package wire turns a WebSocket connection into a multiplexed yamux session.
// Client and server share it so both ends always agree on the tuning.
package wire

import (
	"context"
	"io"
	"net"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
)

const (
	DefaultHeartbeatInterval = 10 * time.Second
	DefaultHeartbeatTimeout  = 30 * time.Second

	// streamWindow caps unacknowledged bytes per stream. It limits a single
	// stream to window/RTT (about 5 MB/s at 100 ms), and is also the most a
	// slow reader can make the other side buffer.
	streamWindow = 512 << 10

	// acceptBacklog is how many opened streams may await the peer. It must
	// exceed any sensible per-tunnel stream limit: yamux resets the excess.
	acceptBacklog = 1024
)

// Options tunes dead-connection detection. Zero values mean the defaults.
type Options struct {
	HeartbeatInterval time.Duration
	// HeartbeatTimeout is how long a ping, or any frame write, may take before
	// the connection is declared dead. It must outlast draining a full send
	// queue on a slow uplink, or healthy but busy tunnels would be cut.
	HeartbeatTimeout time.Duration
}

// Server starts the yamux server side on an accepted WebSocket.
func Server(ws *websocket.Conn, o Options) (*yamux.Session, error) {
	return yamux.Server(newConn(ws), o.yamux())
}

// Client starts the yamux client side on a dialed WebSocket.
func Client(ws *websocket.Conn, o Options) (*yamux.Session, error) {
	return yamux.Client(newConn(ws), o.yamux())
}

func (o Options) yamux() *yamux.Config {
	if o.HeartbeatInterval <= 0 {
		o.HeartbeatInterval = DefaultHeartbeatInterval
	}
	if o.HeartbeatTimeout <= 0 {
		o.HeartbeatTimeout = DefaultHeartbeatTimeout
	}
	c := yamux.DefaultConfig()
	c.AcceptBacklog = acceptBacklog
	c.KeepAliveInterval = o.HeartbeatInterval
	c.ConnectionWriteTimeout = o.HeartbeatTimeout
	c.MaxStreamWindowSize = streamWindow
	// yamux logs every abrupt disconnect. Both binaries already report session
	// loss themselves, so its log would only be noise.
	c.LogOutput = io.Discard
	return c
}

type conn struct {
	net.Conn
	ws *websocket.Conn
}

func newConn(ws *websocket.Conn) *conn {
	// The context is deliberately not a request's: the session outlives the
	// dial, and its lifetime is controlled by closing it.
	return &conn{Conn: websocket.NetConn(context.Background(), ws, websocket.MessageBinary), ws: ws}
}

// Close skips the WebSocket closing handshake, which would stall for seconds
// when the peer is already gone. That is exactly when sessions tend to close.
func (c *conn) Close() error {
	err := c.ws.CloseNow()
	_ = c.Conn.Close() // Releases NetConn's timers and contexts.
	return err
}
