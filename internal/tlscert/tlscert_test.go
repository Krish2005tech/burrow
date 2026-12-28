package tlscert

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libdns/libdns"
	"github.com/miekg/dns"
)

func TestProviderErrors(t *testing.T) {
	t.Setenv("CLOUDFLARE_API_TOKEN", "")
	for provider, want := range map[string]string{
		"nope":       "supported: cloudflare",
		"cloudflare": "CLOUDFLARE_API_TOKEN is not set",
	} {
		_, _, err := Manage(t.Context(), Options{Domain: "example.com", Provider: provider, StorageDir: t.TempDir()})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", provider, err, want)
		}
	}
}

// TestIssueWildcard runs a real DNS-01 issuance against Pebble, Let's Encrypt's
// test CA. Set PEBBLE to the path of its binary to enable it:
//
//	go install github.com/letsencrypt/pebble/v2/cmd/pebble@latest
func TestIssueWildcard(t *testing.T) {
	pebble := os.Getenv("PEBBLE")
	if pebble == "" {
		t.Skip("PEBBLE is not set")
	}
	zone := &fakeZone{name: "burrow.test."}
	resolver := zone.serve(t)
	directory, roots := startPebble(t, pebble, resolver)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cfg, stop, err := Manage(ctx, Options{
		Domain:     "burrow.test",
		CA:         directory,
		StorageDir: t.TempDir(),
		dns:        zone,
		resolvers:  []string{resolver},
		roots:      roots,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	ln, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.(*tls.Conn).Handshake()
			conn.Close()
		}
	}()
	for deadline := time.Now().Add(50 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		// Pebble's root is random, so check the name rather than the chain.
		conn, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{ServerName: "xyz.burrow.test", InsecureSkipVerify: true})
		if err == nil {
			for _, host := range []string{"xyz.burrow.test", "tunnel.burrow.test"} {
				if err := conn.ConnectionState().PeerCertificates[0].VerifyHostname(host); err != nil {
					t.Error(err)
				}
			}
			conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no certificate: %v", err)
		}
	}
	eventuallyEmpty(t, zone)
}

func eventuallyEmpty(t *testing.T, z *fakeZone) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		z.mu.Lock()
		n := len(z.txt)
		z.mu.Unlock()
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d challenge records were left behind", n)
		}
	}
}

// fakeZone is a DNS provider and the nameserver that publishes its records.
type fakeZone struct {
	name string
	mu   sync.Mutex
	txt  []libdns.RR
}

func (z *fakeZone) AppendRecords(_ context.Context, _ string, recs []libdns.Record) ([]libdns.Record, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	for _, r := range recs {
		z.txt = append(z.txt, r.RR())
	}
	return recs, nil
}

func (z *fakeZone) DeleteRecords(_ context.Context, _ string, recs []libdns.Record) ([]libdns.Record, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	for _, r := range recs {
		for i, have := range z.txt {
			if have.Name == r.RR().Name && have.Data == r.RR().Data {
				z.txt = append(z.txt[:i], z.txt[i+1:]...)
				break
			}
		}
	}
	return recs, nil
}

func (z *fakeZone) ServeDNS(w dns.ResponseWriter, req *dns.Msg) {
	reply := new(dns.Msg).SetReply(req)
	q := req.Question[0]
	soa := &dns.SOA{
		Hdr: dns.RR_Header{Name: z.name, Rrtype: dns.TypeSOA, Class: dns.ClassINET},
		Ns:  "ns." + z.name, Mbox: "admin." + z.name,
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	switch {
	case q.Qtype == dns.TypeSOA && strings.EqualFold(q.Name, z.name):
		reply.Answer = append(reply.Answer, soa)
	case q.Qtype == dns.TypeTXT:
		for _, rec := range z.txt {
			if strings.EqualFold(q.Name, libdns.AbsoluteName(rec.Name, z.name)) {
				reply.Answer = append(reply.Answer, &dns.TXT{
					Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET},
					Txt: []string{rec.Data},
				})
			}
		}
	}
	if len(reply.Answer) == 0 {
		reply.Ns = append(reply.Ns, soa)
	}
	_ = w.WriteMsg(reply)
}

func (z *fakeZone) serve(t *testing.T) string {
	t.Helper()
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tcp, err := net.Listen("tcp", udp.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	for _, srv := range []*dns.Server{{PacketConn: udp, Handler: z}, {Listener: tcp, Handler: z}} {
		go func() { _ = srv.ActivateAndServe() }()
		t.Cleanup(func() { _ = srv.Shutdown() })
	}
	return udp.LocalAddr().String()
}

func startPebble(t *testing.T, binary, resolver string) (directory string, roots *x509.CertPool) {
	t.Helper()
	dir := t.TempDir()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "pebble"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	roots = x509.NewCertPool()
	roots.AddCert(leaf)
	keyDER, _ := x509.MarshalPKCS8PrivateKey(key)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	write := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	config, _ := json.Marshal(map[string]any{"pebble": map[string]any{
		"listenAddress": addr,
		"certificate":   write("cert.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		"privateKey":    write("key.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})),
		"httpPort":      1,
		"tlsPort":       1,
	}})
	cmd := exec.Command(binary, "-config", write("config.json", config), "-dnsserver", resolver)
	// Pebble otherwise sleeps up to 15 s and rejects nonces at random.
	cmd.Env = append(os.Environ(), "PEBBLE_VA_NOSLEEP=1", "PEBBLE_WFE_NONCEREJECT=0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if c, err := net.Dial("tcp", addr); err == nil {
			c.Close()
			return "https://" + addr + "/dir", roots
		}
		if time.Now().After(deadline) {
			t.Fatal("pebble did not start")
		}
	}
}
