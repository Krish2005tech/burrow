// Package e2e runs server, client and local app in one process and drives them
// the way a visitor would.
package e2e

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"

	"github.com/krish2005tech/burrow/internal/client"
	"github.com/krish2005tech/burrow/internal/server"
	"github.com/krish2005tech/burrow/internal/token"
)

const waitLimit = 10 * time.Second

// checkLeaks fails the test if goroutines outlive it. Call it first, so its
// cleanup runs after all others.
func checkLeaks(t *testing.T) {
	t.Helper()
	before := runtime.NumGoroutine()
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for runtime.NumGoroutine() > before {
			if time.Now().After(deadline) {
				buf := make([]byte, 1<<20)
				t.Errorf("goroutines leaked: %d before, %d after\n%s",
					before, runtime.NumGoroutine(), buf[:runtime.Stack(buf, true)])
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
}

type testServer struct {
	addr   string
	tokens *token.Store
	dir    string       // Where tokens keeps its files.
	token  string       // Accepted by the server.
	stop   func() error // Shuts down and returns Serve's error. Idempotent.
}

func startServer(t *testing.T, edit ...func(*server.Config)) *testServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	tokens := token.NewStore(dir)
	tok, _, err := tokens.Create("test")
	if err != nil {
		t.Fatal(err)
	}
	cfg := server.Config{Domain: "localhost", Dev: true, ShutdownGrace: time.Second, Tokens: tokens}
	for _, e := range edit {
		e(&cfg)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var serveErr error
	go func() {
		defer close(done)
		serveErr = server.New(cfg).Serve(ctx, ln)
	}()
	s := &testServer{addr: ln.Addr().String(), tokens: tokens, dir: dir, token: tok}
	s.stop = func() error {
		cancel()
		select {
		case <-done:
			return serveErr
		case <-time.After(waitLimit):
			t.Fatal("server did not shut down")
			return nil
		}
	}
	t.Cleanup(func() {
		if err := s.stop(); err != nil {
			t.Errorf("server: %v", err)
		}
	})
	return s
}

type testClient struct {
	connected chan string   // Receives the public URL on every connect.
	done      chan struct{} // Closed when Run returns.
	err       error         // Run's result, valid after done.
	stop      func()
}

func startClient(t *testing.T, s *testServer, localAddr string, edit ...func(*client.Options)) *testClient {
	t.Helper()
	tc := &testClient{connected: make(chan string, 16), done: make(chan struct{})}
	opts := client.Options{
		Token:       s.token,
		LocalAddr:   localAddr,
		OnConnected: func(url string) { tc.connected <- url },
	}
	// The dev server accepts clients on the bare domain only.
	_, port, _ := net.SplitHostPort(s.addr)
	opts.ServerURL = "http://localhost:" + port
	for _, e := range edit {
		e(&opts)
	}
	c, err := client.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		defer close(tc.done)
		tc.err = c.Run(ctx)
	}()
	tc.stop = func() {
		cancel()
		select {
		case <-tc.done:
		case <-time.After(waitLimit):
			t.Error("client did not stop")
		}
	}
	t.Cleanup(tc.stop)
	return tc
}

func (c *testClient) waitURL(t *testing.T) string {
	t.Helper()
	select {
	case u := <-c.connected:
		return u
	case <-c.done:
		t.Fatalf("client ended before connecting: %v", c.err)
	case <-time.After(waitLimit):
		t.Fatal("client did not connect")
	}
	return ""
}

func named(name string) func(*client.Options) {
	return func(o *client.Options) { o.Subdomain = name }
}

// startApp runs h as the local app and returns its host:port.
func startApp(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	app := httptest.NewServer(h)
	t.Cleanup(app.Close)
	return app.Listener.Addr().String()
}

// visitor returns an HTTP client that sends every host to the server, standing
// in for wildcard DNS.
func visitor(t *testing.T, s *testServer) *http.Client {
	t.Helper()
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, s.addr)
		},
		MaxIdleConnsPerHost: 100,
	}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr}
}

func get(t *testing.T, c *http.Client, url string) (int, string) {
	t.Helper()
	resp, err := c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}
