package e2e

import (
	"io"
	"net"
	"sync"
	"testing"
)

// flakyLink is a TCP proxy between client and server whose connections can be
// made to fail in the ways real networks do.
type flakyLink struct {
	ln     net.Listener
	target string
	wg     sync.WaitGroup

	mu     sync.Mutex
	links  []*link
	closed bool
}

type link struct {
	client, server net.Conn
	frozen         chan struct{}
}

func startFlakyLink(t *testing.T, target string) *flakyLink {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &flakyLink{ln: ln, target: target}
	f.wg.Go(f.accept)
	t.Cleanup(func() {
		f.mu.Lock()
		f.closed = true
		f.mu.Unlock()
		ln.Close()
		f.each(func(l *link) { l.client.Close(); l.server.Close() })
		f.wg.Wait()
	})
	return f
}

func (f *flakyLink) accept() {
	for {
		client, err := f.ln.Accept()
		if err != nil {
			return
		}
		server, err := net.Dial("tcp", f.target)
		if err != nil {
			client.Close()
			continue
		}
		l := &link{client: client, server: server, frozen: make(chan struct{})}
		f.mu.Lock()
		if f.closed {
			f.mu.Unlock()
			client.Close()
			server.Close()
			return
		}
		f.links = append(f.links, l)
		f.mu.Unlock()
		f.wg.Go(func() { l.copy(server, client) })
		f.wg.Go(func() { l.copy(client, server) })
	}
}

func (l *link) copy(dst, src net.Conn) {
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		select {
		case <-l.frozen:
			// Swallow everything and pass on neither data nor hangup, like a
			// NAT that has forgotten the connection.
			_, _ = io.Copy(io.Discard, src)
			return
		default:
		}
		if err != nil {
			dst.Close()
			return
		}
		if _, err := dst.Write(buf[:n]); err != nil {
			src.Close()
			return
		}
	}
}

// each applies fn to all current links and forgets them.
func (f *flakyLink) each(fn func(*link)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	keep := f.links[:0]
	for _, l := range f.links {
		fn(l)
		if !f.closed {
			keep = append(keep, l)
		}
	}
	f.links = keep
}

// cut resets both sides of all current connections.
func (f *flakyLink) cut() {
	f.each(func(l *link) { l.client.Close(); l.server.Close() })
}

// freeze silently stops all current connections. New ones work.
func (f *flakyLink) freeze() {
	f.each(func(l *link) {
		select {
		case <-l.frozen:
		default:
			close(l.frozen)
		}
	})
}

// cutClientSide drops the client's side while the server notices nothing.
func (f *flakyLink) cutClientSide() {
	f.freeze()
	f.each(func(l *link) { l.client.Close() })
}

func (f *flakyLink) port() string {
	_, port, _ := net.SplitHostPort(f.ln.Addr().String())
	return port
}
