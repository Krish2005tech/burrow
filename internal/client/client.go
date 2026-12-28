// Package client implements the burrow client: it dials the server and pipes
// each stream the server opens to a local TCP address.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"burrow/internal/protocol"
	"burrow/internal/wire"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
)

const (
	handshakeTimeout = 15 * time.Second
	localDialTimeout = 10 * time.Second
)

// Options configures a Client. The callbacks are optional, and may be called
// from several goroutines at once.
type Options struct {
	// ServerURL is the server's base URL, e.g. https://tunnel.example.com.
	ServerURL string
	Subdomain string
	// LocalAddr is the host:port that receives the traffic.
	LocalAddr string
	Wire      wire.Options

	OnConnected  func(publicURL string)
	OnLocalError func(error)
}

type Client struct {
	opts     Options
	endpoint string
}

func New(opts Options) (*Client, error) {
	endpoint, err := endpointURL(opts.ServerURL)
	if err != nil {
		return nil, err
	}
	if opts.OnConnected == nil {
		opts.OnConnected = func(string) {}
	}
	if opts.OnLocalError == nil {
		opts.OnLocalError = func(error) {}
	}
	return &Client{opts: opts, endpoint: endpoint}, nil
}

// endpointURL turns what a user would type into the WebSocket endpoint.
func endpointURL(server string) (string, error) {
	if server == "" {
		return "", errors.New("no server configured")
	}
	if !strings.Contains(server, "://") {
		server = "https://" + server
	}
	u, err := url.Parse(server)
	if err != nil {
		return "", fmt.Errorf("invalid server URL: %w", err)
	}
	switch u.Scheme {
	case "https", "wss":
		u.Scheme = "wss"
	case "http", "ws":
		u.Scheme = "ws"
	default:
		return "", fmt.Errorf("invalid server URL: unsupported scheme %q", u.Scheme)
	}
	if u.Hostname() == "" {
		return "", errors.New("invalid server URL: missing host")
	}
	return u.JoinPath(protocol.ConnectPath).String(), nil
}

// Run holds the tunnel open until ctx is cancelled or the connection ends. All
// goroutines it started have finished when it returns.
func (c *Client) Run(ctx context.Context) error {
	session, err := c.connect(ctx)
	if err != nil {
		return err
	}
	c.serve(ctx, session)
	if ctx.Err() != nil {
		return nil
	}
	return errors.New("connection to the server was lost")
}

func (c *Client) connect(ctx context.Context) (_ *yamux.Session, err error) {
	ctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()

	ws, resp, err := websocket.Dial(ctx, c.endpoint, nil)
	if err != nil {
		if resp != nil {
			return nil, fmt.Errorf("server answered %s, is this a burrow server?", resp.Status)
		}
		return nil, fmt.Errorf("dialing server: %w", err)
	}
	session, err := wire.Client(ws, c.opts.Wire)
	if err != nil {
		_ = ws.CloseNow()
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = session.Close()
		}
	}()
	// The exchange below blocks on the session, so closing it is what makes
	// the timeout and cancellation effective.
	stop := context.AfterFunc(ctx, func() { _ = session.Close() })
	defer stop()

	control, err := session.OpenStream()
	if err != nil {
		return nil, fmt.Errorf("opening control stream: %w", err)
	}
	hello := protocol.Hello{Version: protocol.Version, Subdomain: c.opts.Subdomain}
	if err := json.NewEncoder(control).Encode(hello); err != nil {
		return nil, fmt.Errorf("sending handshake: %w", err)
	}
	var welcome protocol.Welcome
	if err := json.NewDecoder(control).Decode(&welcome); err != nil {
		return nil, fmt.Errorf("reading handshake: %w", err)
	}
	if welcome.Error != nil {
		return nil, welcome.Error
	}
	c.opts.OnConnected(welcome.URL)
	return session, nil
}

// serve pipes incoming streams until the session ends.
func (c *Client) serve(ctx context.Context, session *yamux.Session) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = session.Close() })
	defer stop()

	var pipes sync.WaitGroup
	defer pipes.Wait()
	for {
		stream, err := session.AcceptStream()
		if err != nil {
			_ = session.Close()
			cancel() // Aborts local dials so pipes.Wait returns promptly.
			return
		}
		pipes.Go(func() { c.pipe(ctx, stream) })
	}
}

// pipe connects one stream to the local app. It copies bytes and never
// interprets them, so anything that starts as HTTP/1.1 passes through.
func (c *Client) pipe(ctx context.Context, stream *yamux.Stream) {
	defer stream.Close()
	dialer := net.Dialer{Timeout: localDialTimeout}
	local, err := dialer.DialContext(ctx, "tcp", c.opts.LocalAddr)
	if err != nil {
		// Closing the stream unanswered makes the server send its 502 page.
		c.opts.OnLocalError(err)
		return
	}
	defer local.Close()

	requestDone := make(chan struct{})
	go func() {
		defer close(requestDone)
		src := &endTracker{r: stream}
		_, _ = io.Copy(local, src)
		// The server never half-closes, so the end of its stream means nobody
		// is waiting for the response any more. A failed write to the app is
		// different: an app may answer early and stop reading, and that answer
		// must still get through.
		if src.ended {
			_ = local.Close()
		}
	}()

	_, _ = io.Copy(stream, local)
	_ = stream.Close()
	// Close only ends our writes. The deadline releases the reader above.
	_ = stream.SetReadDeadline(time.Now())
	_ = local.Close()
	<-requestDone
}

// endTracker records whether a copy stopped because its source ended.
type endTracker struct {
	r     io.Reader
	ended bool
}

func (t *endTracker) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if err != nil {
		t.ended = true
	}
	return n, err
}
