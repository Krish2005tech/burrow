package e2e

import (
	"bufio"
	"context"
	"crypto/sha256"
	"fmt"
	"hash"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestConcurrentRequests(t *testing.T) {
	checkLeaks(t)
	const n = 100
	// Nobody is answered until all requests have reached the app, so the test
	// only passes if they really are in flight together.
	var arrived sync.WaitGroup
	arrived.Add(n)
	app := startApp(t, func(w http.ResponseWriter, r *http.Request) {
		arrived.Done()
		arrived.Wait()
		fmt.Fprint(w, r.URL.Path)
	})
	s := startServer(t)
	url := startClient(t, s, app).waitURL(t)
	v := visitor(t, s)
	v.Timeout = 30 * time.Second

	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			path := fmt.Sprintf("/%d", i)
			resp, err := v.Get(url + path)
			if err != nil {
				t.Error(err)
				return
			}
			defer resp.Body.Close()
			if body, _ := io.ReadAll(resp.Body); resp.StatusCode != 200 || string(body) != path {
				t.Errorf("%s: got %d %q", path, resp.StatusCode, body)
			}
		})
	}
	wg.Wait()
}

const bigBody = 100 << 20

// bigStream yields bigBody pseudo-random bytes and feeds them to h, so neither
// side of a test ever holds the whole body.
func bigStream(h hash.Hash) io.Reader {
	src := rand.NewChaCha8([32]byte{1})
	return io.TeeReader(io.LimitReader(src, bigBody), h)
}

func TestLargeDownload(t *testing.T) {
	checkLeaks(t)
	sent := sha256.New()
	app := startApp(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.Copy(w, bigStream(sent)) })
	s := startServer(t)
	url := startClient(t, s, app).waitURL(t)

	resp, err := visitor(t, s).Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got := sha256.New()
	n, err := io.Copy(got, resp.Body)
	if err != nil || n != bigBody {
		t.Fatalf("read %d bytes, err %v", n, err)
	}
	if string(got.Sum(nil)) != string(sent.Sum(nil)) {
		t.Error("body was corrupted")
	}
}

// The app echoes the upload while still receiving it, which covers streaming in
// both directions and full duplex at once.
func TestLargeUploadEcho(t *testing.T) {
	checkLeaks(t)
	app := startApp(t, func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).EnableFullDuplex()
		_, _ = io.Copy(w, r.Body)
	})
	s := startServer(t)
	url := startClient(t, s, app).waitURL(t)

	sent, got := sha256.New(), sha256.New()
	resp, err := visitor(t, s).Post(url, "application/octet-stream", bigStream(sent))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	n, err := io.Copy(got, resp.Body)
	if err != nil || n != bigBody {
		t.Fatalf("read %d bytes, err %v", n, err)
	}
	if string(got.Sum(nil)) != string(sent.Sum(nil)) {
		t.Error("body was corrupted")
	}
}

func TestServerSentEvents(t *testing.T) {
	checkLeaks(t)
	next := make(chan struct{})
	appDone := make(chan struct{})
	app := startApp(t, func(w http.ResponseWriter, r *http.Request) {
		defer close(appDone)
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 0; ; i++ {
			fmt.Fprintf(w, "data: %d\n\n", i)
			w.(http.Flusher).Flush()
			select {
			case <-next:
			case <-r.Context().Done():
				return
			}
		}
	})
	s := startServer(t)
	url := startClient(t, s, app).waitURL(t)

	ctx, cancel := context.WithTimeout(t.Context(), waitLimit)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	resp, err := visitor(t, s).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	lines := bufio.NewScanner(resp.Body)
	for i := range 5 {
		// The app sends event i+1 only after event i was seen here, so any
		// buffering along the way would deadlock into the timeout.
		if !lines.Scan() || lines.Text() != fmt.Sprintf("data: %d", i) {
			t.Fatalf("event %d: got %q, err %v", i, lines.Text(), lines.Err())
		}
		lines.Scan() // Blank separator.
		next <- struct{}{}
	}

	cancel() // The visitor leaves, and the app has to find out.
	select {
	case <-appDone:
	case <-time.After(waitLimit):
		t.Error("app was not told that the visitor disconnected")
	}
}

func echoWebSocket(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"vite-hmr"}})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(1 << 20)
	for {
		typ, msg, err := ws.Read(r.Context())
		if err != nil {
			return
		}
		if ws.Write(r.Context(), typ, msg) != nil {
			return
		}
	}
}

func dialWebSocket(ctx context.Context, t *testing.T, s *testServer, url string) *websocket.Conn {
	t.Helper()
	ws, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPClient:   visitor(t, s),
		Subprotocols: []string{"vite-hmr"},
		HTTPHeader:   http.Header{"Origin": {url}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadLimit(1 << 20)
	return ws
}

func TestWebSocketEcho(t *testing.T) {
	checkLeaks(t)
	app := startApp(t, echoWebSocket)
	s := startServer(t)
	url := startClient(t, s, app).waitURL(t)

	ctx, cancel := context.WithTimeout(t.Context(), waitLimit)
	defer cancel()
	ws := dialWebSocket(ctx, t, s, url)
	defer ws.CloseNow()
	if ws.Subprotocol() != "vite-hmr" {
		t.Errorf("subprotocol = %q", ws.Subprotocol())
	}
	for _, msg := range []string{"hello", "", strings.Repeat("x", 300_000)} {
		if err := ws.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
			t.Fatal(err)
		}
		if _, got, err := ws.Read(ctx); err != nil || string(got) != msg {
			t.Fatalf("echo of %d bytes: got %d bytes, err %v", len(msg), len(got), err)
		}
	}
	if err := ws.Close(websocket.StatusNormalClosure, ""); err != nil {
		t.Errorf("closing handshake: %v", err)
	}
}

func TestShutdownEndsLongLivedStreams(t *testing.T) {
	checkLeaks(t)
	app := startApp(t, echoWebSocket)
	s := startServer(t)
	c := startClient(t, s, app)
	ws := dialWebSocket(t.Context(), t, s, c.waitURL(t))
	defer ws.CloseNow()

	if err := s.stop(); err != nil {
		t.Errorf("Serve returned %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), waitLimit)
	defer cancel()
	if _, _, err := ws.Read(ctx); err == nil || ctx.Err() != nil {
		t.Errorf("visitor WebSocket still open after shutdown, err %v", err)
	}
}

// Requests already running when shutdown starts get to finish.
func TestShutdownDrainsRequests(t *testing.T) {
	checkLeaks(t)
	started, release := make(chan struct{}), make(chan struct{})
	app := startApp(t, func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		fmt.Fprint(w, "finished")
	})
	s := startServer(t)
	url := startClient(t, s, app).waitURL(t)
	v := visitor(t, s)

	body := make(chan string, 1)
	go func() {
		resp, err := v.Get(url)
		if err != nil {
			body <- err.Error()
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		body <- string(b)
	}()
	<-started
	stopped := make(chan error, 1)
	go func() { stopped <- s.stop() }()
	time.Sleep(100 * time.Millisecond) // Let shutdown begin.
	close(release)
	if got := <-body; got != "finished" {
		t.Errorf("in-flight request got %q", got)
	}
	if err := <-stopped; err != nil {
		t.Error(err)
	}
}
