package e2e

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

func TestRequestThroughTunnel(t *testing.T) {
	checkLeaks(t)
	app := startApp(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s %s host=%s", r.Method, r.RequestURI, r.Host)
	})
	s := startServer(t)
	url := startClient(t, s, app, named("xyz")).waitURL(t)
	_, port, _ := net.SplitHostPort(s.addr)
	if want := "http://xyz.localhost:" + port; url != want {
		t.Fatalf("public URL = %q, want %q", url, want)
	}

	// Escapes, double slashes and odd queries must reach the app untouched.
	status, body := get(t, visitor(t, s), url+"/a%2Fb//c?q=1;2&bad=%zz")
	if want := "GET /a%2Fb//c?q=1;2&bad=%zz host=xyz.localhost:" + port; status != 200 || body != want {
		t.Errorf("got %d %q, want 200 %q", status, body, want)
	}
}

func TestForwardedHeadersReplaceVisitorValues(t *testing.T) {
	checkLeaks(t)
	got := make(chan http.Header, 1)
	app := startApp(t, func(_ http.ResponseWriter, r *http.Request) { got <- r.Header })
	s := startServer(t)
	url := startClient(t, s, app, named("xyz")).waitURL(t)

	req, _ := http.NewRequest("GET", url, nil)
	for _, h := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Forwarded-Port", "X-Real-IP", "Forwarded"} {
		req.Header.Set(h, "spoofed")
	}
	resp, err := visitor(t, s).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	h := <-got
	want := map[string]string{
		"X-Forwarded-For":   "127.0.0.1",
		"X-Forwarded-Host":  strings.TrimPrefix(url, "http://"),
		"X-Forwarded-Proto": "http",
		"X-Forwarded-Port":  "",
		"X-Real-Ip":         "",
		"Forwarded":         "",
	}
	for name, v := range want {
		if h.Get(name) != v {
			t.Errorf("%s = %q, want %q", name, h.Get(name), v)
		}
	}
}

func TestErrorPages(t *testing.T) {
	checkLeaks(t)
	// Reserve a port and free it, so nothing is listening there.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := ln.Addr().String()
	ln.Close()

	s := startServer(t)
	url := startClient(t, s, dead, named("down")).waitURL(t)
	v := visitor(t, s)

	if status, body := get(t, v, url); status != http.StatusBadGateway || !strings.Contains(body, "local app is not responding") {
		t.Errorf("local app down: got %d %q", status, body)
	}
	unknown := strings.Replace(url, "down", "nope", 1)
	if status, body := get(t, v, unknown); status != http.StatusNotFound || !strings.Contains(body, "Tunnel not found") {
		t.Errorf("unknown tunnel: got %d %q", status, body)
	}

	req, _ := http.NewRequest("GET", unknown, nil)
	req.Header.Set("Accept", "text/html")
	req.Host = `<script>.localhost`
	resp, err := v.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	page, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(page), "<script>") {
		t.Error("error page reflects the Host header unescaped")
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("browser got Content-Type %q", ct)
	}
}
