package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"burrow/internal/protocol"
	"burrow/internal/wire"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
)

const handshakeTimeout = 10 * time.Second

// handleConnect owns a client session from WebSocket upgrade to disconnect.
func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return // Accept has already replied.
	}
	session, err := wire.Server(ws, s.cfg.Wire)
	if err != nil {
		_ = ws.CloseNow()
		s.log.Error("starting session", "err", err)
		return
	}
	defer session.Close()
	// http.Server forgets hijacked connections, so shutdown has to reach this
	// one through the server's own context.
	stop := context.AfterFunc(s.ctx, func() { _ = session.Close() })
	defer stop()

	log := s.log.With("remote", r.RemoteAddr)
	control, hello, err := readHello(session)
	if err != nil {
		log.Info("handshake failed", "err", err)
		return
	}
	t, err := s.register(hello, session)
	if err != nil {
		var refusal *protocol.Error
		if !errors.As(err, &refusal) {
			log.Error("registering tunnel", "err", err)
			refusal = protocol.Errorf(protocol.CodeInternal, "internal server error")
		}
		log.Info("tunnel refused", "code", refusal.Code)
		refuse(session, control, refusal)
		return
	}
	defer s.registry.remove(t)

	if err := json.NewEncoder(control).Encode(protocol.Welcome{URL: s.publicURL(t.name), Subdomain: t.name}); err != nil {
		return
	}
	log.Info("tunnel opened", "tunnel", t.name)
	<-session.CloseChan()
	log.Info("tunnel closed", "tunnel", t.name)
}

func readHello(session *yamux.Session) (*yamux.Stream, protocol.Hello, error) {
	var hello protocol.Hello
	timer := time.AfterFunc(handshakeTimeout, func() { _ = session.Close() })
	defer timer.Stop()

	control, err := session.AcceptStream()
	if err != nil {
		return nil, hello, err
	}
	// Clients open only the control stream. Without this, a peer could open
	// many streams and fill each one's receive window before authenticating.
	go func() {
		if _, err := session.AcceptStream(); err == nil {
			_ = session.Close()
		}
	}()
	err = json.NewDecoder(io.LimitReader(control, protocol.MaxHelloBytes)).Decode(&hello)
	return control, hello, err
}

// refuse sends the reason and lets the client hang up first, since closing
// right away could discard the message before it is read.
func refuse(session *yamux.Session, control *yamux.Stream, refusal *protocol.Error) {
	_ = control.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if json.NewEncoder(control).Encode(protocol.Welcome{Error: refusal}) != nil {
		return
	}
	select {
	case <-session.CloseChan():
	case <-time.After(2 * time.Second):
	}
}

func (s *Server) register(hello protocol.Hello, session *yamux.Session) (*tunnel, error) {
	if hello.Version != protocol.Version {
		return nil, protocol.Errorf(protocol.CodeUnsupportedVersion,
			"client speaks protocol %d but the server needs %d; upgrade the older one", hello.Version, protocol.Version)
	}
	name := hello.Subdomain
	if name == "" {
		name = randomName()
	}
	t := newTunnel(name, session, s.log)
	return t, s.registry.add(t)
}

// randomName returns 50 random bits, so collisions are not worth retrying and
// names cannot be found by guessing.
func randomName() string {
	return strings.ToLower(rand.Text()[:10])
}
