package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/krish2005tech/burrow/internal/protocol"
	"github.com/krish2005tech/burrow/internal/token"
)

// serveGuest lets the owner lend the server out: POST makes a guest token, GET
// describes it and DELETE cancels it.
func (s *Server) serveGuest(w http.ResponseWriter, r *http.Request) {
	bearer, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	rec, ok, err := s.cfg.Tokens.Authenticate(bearer)
	switch {
	case err != nil && !errors.Is(err, token.ErrExpired):
		s.internalError(w, "checking token", err)
		return
	case !ok:
		writeJSON(w, http.StatusUnauthorized, protocol.GuestReply{Error: protocol.Errorf(protocol.CodeUnauthorized, "invalid token")})
		return
	case rec.Guest:
		writeJSON(w, http.StatusForbidden, protocol.GuestReply{Error: protocol.Errorf(protocol.CodeUnauthorized, "only the owner can manage guests")})
		return
	}

	// One change at a time, so that there is never more than one guest token.
	s.guestMu.Lock()
	defer s.guestMu.Unlock()
	var reply protocol.GuestReply
	switch r.Method {
	case http.MethodGet:
	case http.MethodDelete:
		if err := s.revokeGuests(""); err != nil {
			s.internalError(w, "revoking guest", err)
			return
		}
		s.log.Info("guest token revoked")
	case http.MethodPost:
		var req protocol.GuestRequest
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, protocol.MaxHelloBytes)).Decode(&req) != nil {
			writeJSON(w, http.StatusBadRequest, protocol.GuestReply{Error: protocol.Errorf(protocol.CodeBadRequest, "malformed request")})
			return
		}
		// Checked in seconds, because a huge number would overflow a Duration.
		if req.Seconds < int64(token.MinGuestTTL/time.Second) || req.Seconds > int64(token.MaxGuestTTL/time.Second) {
			writeJSON(w, http.StatusBadRequest, protocol.GuestReply{Error: protocol.Errorf(protocol.CodeBadRequest,
				"a guest token must last between 1 minute and 24 hours")})
			return
		}
		tok, guest, err := s.cfg.Tokens.CreateGuest(time.Duration(req.Seconds) * time.Second)
		if err == nil {
			err = s.revokeGuests(guest.ID)
		}
		if err != nil {
			s.internalError(w, "creating guest", err)
			return
		}
		reply.Token = tok
		s.log.Info("guest token created", "token_id", guest.ID, "expires", guest.Expires)
	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		writeJSON(w, http.StatusMethodNotAllowed, protocol.GuestReply{Error: protocol.Errorf(protocol.CodeBadRequest, "method not allowed")})
		return
	}

	recs, err := s.cfg.Tokens.List()
	if err != nil {
		s.internalError(w, "listing tokens", err)
		return
	}
	for _, rec := range recs {
		if rec.Guest && !rec.Expired() {
			reply.Expires = rec.Expires
		}
	}
	reply.OwnerLive, reply.GuestLive = s.registry.live()
	writeJSON(w, http.StatusOK, reply)
}

// revokeGuests deletes all guest tokens but the one to keep, and cuts their
// tunnels.
func (s *Server) revokeGuests(keep string) error {
	recs, err := s.cfg.Tokens.List()
	if err != nil {
		return err
	}
	for _, rec := range recs {
		if !rec.Guest || rec.ID == keep {
			continue
		}
		if err := s.cfg.Tokens.Revoke(rec.ID); err != nil {
			return err
		}
		s.registry.disconnect(rec.ID)
	}
	return nil
}

func (s *Server) internalError(w http.ResponseWriter, doing string, err error) {
	s.log.Error(doing, "err", err)
	writeJSON(w, http.StatusInternalServerError, protocol.GuestReply{Error: protocol.Errorf(protocol.CodeInternal, "internal server error")})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
