// Package client implements the burrow client: it dials the server and pipes
// each stream the server opens to a local TCP address.
package client

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/krish2005tech/burrow/internal/protocol"
	"github.com/krish2005tech/burrow/internal/wire"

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
	Token     string
	Subdomain string // Empty lets the server choose.
	// HostHeader, if set, replaces the Host header the local app sees.
	HostHeader string
	// LocalAddr is the host:port that receives the traffic.
	LocalAddr string
	Wire      wire.Options
	// HTTPClient dials the server. The default honours proxy variables.
	HTTPClient *http.Client
	// MinBackoff and MaxBackoff bound the reconnect delay. They default to
	// 500ms and 30s.
	MinBackoff, MaxBackoff time.Duration

	OnConnected    func(publicURL string)
	OnDisconnected func(err error, retryIn time.Duration)
	OnRequest      func(protocol.RequestEvent)
	OnLocalError   func(error)
}

type Client struct {
	opts     Options
	endpoint string
	instance string
	// subdomain starts as the requested name and becomes the granted one, so
	// that a random name also survives reconnects. Only Run touches it.
	subdomain string
}

func New(opts Options) (*Client, error) {
	endpoint, err := endpointURL(opts.ServerURL)
	if err != nil {
		return nil, err
	}
	if opts.OnConnected == nil {
		opts.OnConnected = func(string) {}
	}
	if opts.OnDisconnected == nil {
		opts.OnDisconnected = func(error, time.Duration) {}
	}
	if opts.OnRequest == nil {
		opts.OnRequest = func(protocol.RequestEvent) {}
	}
	if opts.MinBackoff <= 0 {
		opts.MinBackoff = 500 * time.Millisecond
	}
	if opts.MaxBackoff <= 0 {
		opts.MaxBackoff = 30 * time.Second
	}
	if opts.OnLocalError == nil {
		opts.OnLocalError = func(error) {}
	}
	return &Client{opts: opts, endpoint: endpoint, instance: rand.Text(), subdomain: opts.Subdomain}, nil
}

// CheckServerURL reports whether New would accept the URL.
func CheckServerURL(server string) error {
	_, err := endpointURL(server)
	return err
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
	if u.Scheme == "ws" && !isLoopback(u.Hostname()) {
		return "", errors.New("refusing to send the token over plain HTTP; use an https:// server URL")
	}
	return u.JoinPath(protocol.ConnectPath).String(), nil
}

func isLoopback(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Run keeps the tunnel open, reconnecting as needed, until ctx is cancelled or
// the server refuses for a reason that retrying cannot fix. All goroutines it
// started have finished when it returns.
func (c *Client) Run(ctx context.Context) error {
	retry := backoff{min: c.opts.MinBackoff, max: c.opts.MaxBackoff}
	connected := false
	for {
		session, events, err := c.connect(ctx)
		if err == nil {
			connected = true
			start := time.Now()
			c.serve(ctx, session, events)
			err = errors.New("connection to the server was lost")
			// Short-lived sessions count as failures, or a server that accepts
			// and then drops connections would be hammered.
			if time.Since(start) > 10*time.Second {
				retry.reset()
			}
		}
		if ctx.Err() != nil {
			return nil
		}
		if isFatal(err, connected) {
			return err
		}
		delay := retry.next()
		c.opts.OnDisconnected(err, delay)
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return nil
		}
	}
}

// isFatal reports whether retrying after err is pointless.
func isFatal(err error, connectedBefore bool) bool {
	var refusal *protocol.Error
	if !errors.As(err, &refusal) {
		return false // Network trouble passes.
	}
	switch refusal.Code {
	case protocol.CodeInternal:
		return false
	case protocol.CodeSubdomainInUse, protocol.CodeTooManyTunnels, protocol.CodeOwnerActive:
		// On first connect the user should hear about it. Later, the name was
		// ours a moment ago and may well become free again.
		return !connectedBefore
	default:
		return true
	}
}

// connect dials and performs the handshake. The returned decoder yields the
// RequestEvents that follow on the control stream.
func (c *Client) connect(ctx context.Context) (_ *yamux.Session, events *json.Decoder, err error) {
	ctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()

	ws, resp, err := websocket.Dial(ctx, c.endpoint, &websocket.DialOptions{HTTPClient: c.opts.HTTPClient})
	if err != nil {
		if resp != nil {
			return nil, nil, fmt.Errorf("server answered %s, is this a burrow server?", resp.Status)
		}
		return nil, nil, fmt.Errorf("dialing server: %w", err)
	}
	session, err := wire.Client(ws, c.opts.Wire)
	if err != nil {
		_ = ws.CloseNow()
		return nil, nil, err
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
		return nil, nil, fmt.Errorf("opening control stream: %w", err)
	}
	hello := protocol.Hello{
		Version:    protocol.Version,
		Token:      c.opts.Token,
		Subdomain:  c.subdomain,
		Instance:   c.instance,
		HostHeader: c.opts.HostHeader,
	}
	if err := json.NewEncoder(control).Encode(hello); err != nil {
		return nil, nil, fmt.Errorf("sending handshake: %w", err)
	}
	var welcome protocol.Welcome
	events = json.NewDecoder(control)
	if err := events.Decode(&welcome); err != nil {
		return nil, nil, fmt.Errorf("reading handshake: %w", err)
	}
	if welcome.Error != nil {
		return nil, nil, welcome.Error
	}
	c.subdomain = welcome.Subdomain
	c.opts.OnConnected(welcome.URL)
	return session, events, nil
}

// serve pipes incoming streams until the session ends.
func (c *Client) serve(ctx context.Context, session *yamux.Session, events *json.Decoder) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = session.Close() })
	defer stop()

	var pipes sync.WaitGroup
	defer pipes.Wait()
	pipes.Go(func() {
		for {
			var ev protocol.RequestEvent
			if events.Decode(&ev) != nil {
				return
			}
			c.opts.OnRequest(ev)
		}
	})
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
