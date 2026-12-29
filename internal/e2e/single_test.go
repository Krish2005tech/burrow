package e2e

import (
	"io"
	"net/http"
	"testing"

	"github.com/krish2005tech/burrow/internal/protocol"
	"github.com/krish2005tech/burrow/internal/server"
)

// startSingle starts a server in single-host mode. Its public host is
// localhost, so that clients can dial it directly.
func startSingle(t *testing.T, edit ...func(*server.Config)) *testServer {
	t.Helper()
	single := func(c *server.Config) { c.Dev, c.Domain, c.SingleHost = false, "", "localhost" }
	return startServer(t, append([]func(*server.Config){single}, edit...)...)
}

func TestSingleHost(t *testing.T) {
	checkLeaks(t)
	s := startSingle(t)
	v := visitor(t, s)
	const url = "http://localhost"
	if status, _ := get(t, v, url); status != http.StatusNotFound {
		t.Errorf("without a tunnel: got %d, want 404", status)
	}

	seen := make(chan *http.Request, 1)
	app := startApp(t, func(_ http.ResponseWriter, r *http.Request) { seen <- r })
	first := startClient(t, s, app, named("admin")) // Names are ignored.
	if got := first.waitURL(t); got != "https://localhost" {
		t.Errorf("public URL = %q", got)
	}

	req, _ := http.NewRequest("GET", url+"/connect?a=1;b", nil)
	req.Header.Set("X-Real-IP", "203.0.113.7") // Set by the proxy in front.
	req.Header.Set("X-Forwarded-For", "6.6.6.6")
	req.Header.Set("X-Forwarded-Proto", "gopher")
	resp, err := v.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("got %d", resp.StatusCode)
	}
	r := <-seen
	if r.RequestURI != "/connect?a=1;b" {
		t.Errorf("app saw %q", r.RequestURI)
	}
	for name, want := range map[string]string{
		"X-Forwarded-For": "203.0.113.7", "X-Forwarded-Proto": "https", "X-Forwarded-Host": "localhost", "X-Real-Ip": "",
	} {
		if got := r.Header.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}

	if status, _ := get(t, v, url+protocol.ControlPrefix+"other"); status != http.StatusNotFound {
		t.Errorf("reserved path: got %d, want 404", status)
	}
	if status, _ := get(t, v, "http://other.test/"); status != http.StatusNotFound {
		t.Errorf("foreign host: got %d, want 404", status)
	}

	// One port at a time; stopping the first makes room for the next.
	wantRefusal(t, startClient(t, s, app), protocol.CodeSubdomainInUse)
	first.stop()
	eventually(t, "address to be released", func() bool {
		status, _ := get(t, v, url)
		return status == http.StatusNotFound
	})
	startClient(t, s, startApp(t, hello)).waitURL(t)
	if status, body := get(t, v, url); status != 200 || body != "hello" {
		t.Errorf("after switching ports: %d %q", status, body)
	}
}
