package e2e

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/krish2005tech/burrow/internal/client"
	"github.com/krish2005tech/burrow/internal/protocol"
	"github.com/krish2005tech/burrow/internal/server"
	"github.com/krish2005tech/burrow/internal/wire"
)

func hello(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "hello") }

// wantRefusal expects the client to give up with the given code.
func wantRefusal(t *testing.T, c *testClient, code protocol.ErrorCode) {
	t.Helper()
	select {
	case <-c.done:
	case u := <-c.connected:
		t.Fatalf("connected as %s, want %s", u, code)
	case <-time.After(waitLimit):
		t.Fatalf("client neither connected nor gave up, want %s", code)
	}
	var refusal *protocol.Error
	if !errors.As(c.err, &refusal) || refusal.Code != code {
		t.Errorf("got error %v, want %s", c.err, code)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func TestBadToken(t *testing.T) {
	checkLeaks(t)
	var logs syncBuffer
	s := startServer(t, func(c *server.Config) {
		c.Logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	const bad = "burrow_not-a-real-token"
	wantRefusal(t, startClient(t, s, "localhost:1", func(o *client.Options) { o.Token = bad }), protocol.CodeUnauthorized)
	startClient(t, s, "localhost:1").waitURL(t)
	if out := logs.String(); strings.Contains(out, bad) || strings.Contains(out, s.token) {
		t.Errorf("token appears in the server log:\n%s", out)
	}
}

func TestSubdomainRules(t *testing.T) {
	checkLeaks(t)
	app := startApp(t, hello)
	s := startServer(t)
	first := startClient(t, s, app, named("Taken"))
	url := first.waitURL(t)

	wantRefusal(t, startClient(t, s, app, named("taken")), protocol.CodeSubdomainInUse)
	wantRefusal(t, startClient(t, s, app, named("admin")), protocol.CodeReservedSubdomain)
	wantRefusal(t, startClient(t, s, app, named("not_valid")), protocol.CodeInvalidSubdomain)

	if status, body := get(t, visitor(t, s), url); status != 200 || body != "hello" {
		t.Errorf("original tunnel after refusals: %d %q", status, body)
	}
	// The name is free again once its owner leaves.
	first.stop()
	eventually(t, "name to be released", func() bool {
		status, _ := get(t, visitor(t, s), url)
		return status == http.StatusNotFound
	})
	startClient(t, s, app, named("taken")).waitURL(t)
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(waitLimit); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func TestReconnect(t *testing.T) {
	fast := wire.Options{HeartbeatInterval: 100 * time.Millisecond, HeartbeatTimeout: 400 * time.Millisecond}
	for _, tc := range []struct {
		name       string
		fail       func(*flakyLink)
		clientWire wire.Options
	}{
		{"dropped", (*flakyLink).cut, wire.Options{}},
		// The server's heartbeat stays at its slow default here, so the client
		// succeeds only by taking the name over from its own dead connection.
		{"server unaware", (*flakyLink).cutClientSide, wire.Options{}},
		// Nothing reports this failure; only the client's heartbeat reveals it.
		{"silently dead", (*flakyLink).freeze, fast},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkLeaks(t)
			app := startApp(t, hello)
			s := startServer(t)
			link := startFlakyLink(t, s.addr)
			c := startClient(t, s, app, func(o *client.Options) {
				o.ServerURL = "http://localhost:" + link.port()
				o.Wire = tc.clientWire
				o.MinBackoff = 10 * time.Millisecond
			})
			url := c.waitURL(t) // Random name, which must survive too.
			v := visitor(t, s)
			for range 2 {
				tc.fail(link)
				if again := c.waitURL(t); again != url {
					t.Fatalf("URL changed from %s to %s", url, again)
				}
				if status, body := get(t, v, url); status != 200 || body != "hello" {
					t.Fatalf("after reconnect: %d %q", status, body)
				}
			}
		})
	}
}

func TestServerDetectsDeadClient(t *testing.T) {
	checkLeaks(t)
	app := startApp(t, hello)
	s := startServer(t, func(c *server.Config) {
		c.Wire = wire.Options{HeartbeatInterval: 100 * time.Millisecond, HeartbeatTimeout: 400 * time.Millisecond}
	})
	link := startFlakyLink(t, s.addr)
	url := startClient(t, s, app, func(o *client.Options) {
		o.ServerURL = "http://localhost:" + link.port()
	}).waitURL(t)
	link.freeze()
	eventually(t, "dead tunnel to be removed", func() bool {
		status, _ := get(t, visitor(t, s), url)
		return status == http.StatusNotFound
	})
}

func TestTunnelLimitPerToken(t *testing.T) {
	checkLeaks(t)
	s := startServer(t, func(c *server.Config) { c.MaxTunnelsPerToken = 2 })
	a := startClient(t, s, "localhost:1")
	a.waitURL(t)
	startClient(t, s, "localhost:1").waitURL(t)
	wantRefusal(t, startClient(t, s, "localhost:1"), protocol.CodeTooManyTunnels)

	// The limit counts per token, not globally.
	other, _, err := s.tokens.Create("other")
	if err != nil {
		t.Fatal(err)
	}
	startClient(t, s, "localhost:1", func(o *client.Options) { o.Token = other }).waitURL(t)
}

func TestStreamLimitPerTunnel(t *testing.T) {
	checkLeaks(t)
	started, release := make(chan struct{}, 2), make(chan struct{})
	app := startApp(t, func(http.ResponseWriter, *http.Request) {
		started <- struct{}{}
		<-release
	})
	s := startServer(t, func(c *server.Config) { c.MaxStreamsPerTunnel = 2 })
	url := startClient(t, s, app).waitURL(t)
	v := visitor(t, s)

	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if resp, err := v.Get(url); err != nil {
				t.Error(err)
			} else {
				resp.Body.Close()
			}
		})
		<-started
	}
	if status, _ := get(t, v, url); status != http.StatusServiceUnavailable {
		t.Errorf("third request: got %d, want 503", status)
	}
	close(release)
	wg.Wait()
	if status, _ := get(t, v, url); status != 200 {
		t.Errorf("after slots were freed: got %d", status)
	}
}

func TestHeaderLimits(t *testing.T) {
	checkLeaks(t)
	app := startApp(t, hello)
	s := startServer(t, func(c *server.Config) {
		c.MaxHeaderBytes = 8 << 10
		c.HeaderTimeout = 200 * time.Millisecond
	})
	url := startClient(t, s, app).waitURL(t)

	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("X-Big", strings.Repeat("a", 32<<10))
	resp, err := visitor(t, s).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
		t.Errorf("large header: got %d, want 431", resp.StatusCode)
	}

	conn, err := net.Dial("tcp", s.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprint(conn, "GET / HTTP/1.1\r\nHost: ")
	_ = conn.SetReadDeadline(time.Now().Add(waitLimit))
	_, err = io.ReadAll(conn)
	if ne := net.Error(nil); errors.As(err, &ne) && ne.Timeout() {
		t.Error("slow header was not cut off")
	}
}

func TestRequestEventsAndHostHeader(t *testing.T) {
	checkLeaks(t)
	hosts := make(chan string, 1)
	app := startApp(t, func(w http.ResponseWriter, r *http.Request) {
		hosts <- r.Host
		w.WriteHeader(http.StatusTeapot)
	})
	s := startServer(t)
	events := make(chan protocol.RequestEvent, 1)
	url := startClient(t, s, app, func(o *client.Options) {
		o.HostHeader = "localhost:5173"
		o.OnRequest = func(ev protocol.RequestEvent) { events <- ev }
	}).waitURL(t)

	get(t, visitor(t, s), url+"/brew?secret=1")
	if host := <-hosts; host != "localhost:5173" {
		t.Errorf("app saw Host %q", host)
	}
	select {
	case ev := <-events:
		if ev.Method != "GET" || ev.Path != "/brew" || ev.Status != http.StatusTeapot || ev.Duration <= 0 {
			t.Errorf("event = %+v", ev)
		}
	case <-time.After(waitLimit):
		t.Error("no request event")
	}
}
