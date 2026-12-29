package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/krish2005tech/burrow/internal/protocol"
	"github.com/krish2005tech/burrow/internal/token"
	"github.com/krish2005tech/burrow/internal/wire"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
)

const (
	handshakeTimeout = 10 * time.Second
	// maxPendingHandshakes bounds the resources held by unauthenticated peers.
	maxPendingHandshakes = 256
)

// handleConnect owns a client session from WebSocket upgrade to disconnect.
func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request) {
	select {
	case s.handshakes <- struct{}{}:
	default:
		http.Error(w, "too many pending connections", http.StatusServiceUnavailable)
		return
	}
	release := sync.OnceFunc(func() { <-s.handshakes })
	defer release()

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

	log := s.log.With("remote", s.visitorAddr(r))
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
	release()
	if !t.expires.IsZero() {
		expiry := time.AfterFunc(time.Until(t.expires), func() { _ = session.Close() })
		defer expiry.Stop()
	}

	enc := json.NewEncoder(control)
	if err := enc.Encode(protocol.Welcome{URL: s.publicURL(t.name), Subdomain: t.name}); err != nil {
		return
	}
	log = log.With("tunnel", t.name, "token_id", t.tokenID)
	log.Info("tunnel opened")
	defer log.Info("tunnel closed")
	for {
		select {
		case ev := <-t.events:
			if enc.Encode(ev) != nil {
				return
			}
		case <-session.CloseChan():
			return
		}
	}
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
	rec, ok, err := s.cfg.Tokens.Authenticate(hello.Token)
	if errors.Is(err, token.ErrExpired) {
		return nil, protocol.Errorf(protocol.CodeTokenExpired, "this token has expired")
	}
	if err != nil {
		return nil, fmt.Errorf("checking token: %w", err)
	}
	if !ok {
		return nil, protocol.Errorf(protocol.CodeUnauthorized, "invalid token")
	}
	name := s.cfg.SingleHost // The requested name means nothing in this mode.
	if name == "" {
		name = strings.ToLower(hello.Subdomain)
		if name == "" {
			name = randomName()
		}
		if err := validateName(name); err != nil {
			return nil, err
		}
	}
	t := newTunnel(tunnelConfig{
		name:       name,
		tokenID:    rec.ID,
		expires:    rec.Expires,
		guest:      rec.Guest,
		instance:   hello.Instance,
		hostHeader: hello.HostHeader,
		maxStreams: s.cfg.MaxStreamsPerTunnel,
		forwarded:  s.setForwarded,
	}, session, s.log)
	replaced, err := s.registry.claim(t)
	if err != nil {
		return nil, err
	}
	if replaced != nil {
		_ = replaced.session.Close()
	}
	// If the token was revoked after the check above but before the claim, the
	// revocation could not find this tunnel to close it.
	if _, ok, err := s.cfg.Tokens.Authenticate(hello.Token); err != nil || !ok {
		s.registry.remove(t)
		return nil, protocol.Errorf(protocol.CodeUnauthorized, "invalid token")
	}
	return t, nil
}
