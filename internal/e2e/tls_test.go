package e2e

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/krish2005tech/burrow/internal/client"
	"github.com/krish2005tech/burrow/internal/protocol"
	"github.com/krish2005tech/burrow/internal/server"

	"github.com/coder/websocket"
)

// selfSigned returns a certificate for *.domain and a pool that trusts it.
func selfSigned(t *testing.T, domain string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		DNSNames:     []string{"*." + domain},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

// This runs the production setup, with only the certificate's origin and DNS
// replaced.
func TestTLS(t *testing.T) {
	checkLeaks(t)
	cert, roots := selfSigned(t, "burrow.test")
	app := startApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "" {
			echoWebSocket(w, r)
			return
		}
		fmt.Fprintf(w, "%s %s", r.Host, r.Header.Get("X-Forwarded-Proto"))
	})
	s := startServer(t, func(c *server.Config) {
		c.Domain = "burrow.test"
		c.Dev = false
		c.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}}
	})
	_, port, _ := net.SplitHostPort(s.addr)
	tr := &http.Transport{
		TLSClientConfig:   &tls.Config{RootCAs: roots},
		ForceAttemptHTTP2: true,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, s.addr)
		},
	}
	t.Cleanup(tr.CloseIdleConnections)
	v := &http.Client{Transport: tr}

	url := startClient(t, s, app, named("xyz"), func(o *client.Options) {
		o.ServerURL = "https://tunnel.burrow.test:" + port
		o.HTTPClient = v
	}).waitURL(t)
	if want := "https://xyz.burrow.test:" + port; url != want {
		t.Fatalf("URL = %q, want %q", url, want)
	}

	resp, err := v.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if want := strings.TrimPrefix(url, "https://") + " https"; string(body) != want {
		t.Errorf("body = %q, want %q", body, want)
	}
	if resp.ProtoMajor != 2 {
		t.Errorf("visitor got %s, want HTTP/2", resp.Proto)
	}

	ctx, cancel := context.WithTimeout(t.Context(), waitLimit)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPClient: v})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := ws.Write(ctx, websocket.MessageText, []byte("hi")); err != nil {
		t.Fatal(err)
	}
	if _, got, err := ws.Read(ctx); err != nil || string(got) != "hi" {
		t.Errorf("echo = %q, %v", got, err)
	}

	// Outside dev mode the bare domain must not accept clients.
	req, _ := http.NewRequest("GET", "https://tunnel.burrow.test:"+port+protocol.ConnectPath, nil)
	req.Host = "burrow.test"
	if resp, err := v.Do(req); err != nil {
		t.Error(err)
	} else if resp.Body.Close(); resp.StatusCode != http.StatusNotFound {
		t.Errorf("connect on bare domain: got %d, want 404", resp.StatusCode)
	}
}
