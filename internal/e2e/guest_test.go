package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/krish2005tech/burrow/internal/client"
	"github.com/krish2005tech/burrow/internal/protocol"
	"github.com/krish2005tech/burrow/internal/token"
)

func saying(t *testing.T, what string) string {
	t.Helper()
	return startApp(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, what) })
}

func as(tok string) func(*client.Options) {
	return func(o *client.Options) {
		o.Token = tok
		o.MinBackoff, o.MaxBackoff = 10*time.Millisecond, 50*time.Millisecond
	}
}

func newGuest(t *testing.T, s *testServer) string {
	t.Helper()
	reply, err := client.CreateGuest(context.Background(), guestURL(s), s.token, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return reply.Token
}

func guestURL(s *testServer) string {
	_, port, _ := net.SplitHostPort(s.addr)
	return "http://localhost:" + port
}

func wantBody(t *testing.T, s *testServer, want string) {
	t.Helper()
	v := visitor(t, s)
	eventually(t, "visitors to see "+want, func() bool {
		_, body := get(t, v, "http://localhost")
		return body == want
	})
}

// wantEnd expects a client that was connected to give up with the given code.
func wantEnd(t *testing.T, c *testClient, code protocol.ErrorCode) {
	t.Helper()
	select {
	case <-c.done:
	case <-time.After(waitLimit):
		t.Fatalf("client is still running, want %s", code)
	}
	var refusal *protocol.Error
	if !errors.As(c.err, &refusal) || refusal.Code != code {
		t.Errorf("got error %v, want %s", c.err, code)
	}
}

func TestOwnerHasPriority(t *testing.T) {
	checkLeaks(t)
	s := startSingle(t)
	guest := newGuest(t, s)
	mine, theirs := saying(t, "owner"), saying(t, "guest")

	startClient(t, s, theirs, as(guest)).waitURL(t)
	wantBody(t, s, "guest")
	wantRefusal(t, startClient(t, s, theirs, as(guest)), protocol.CodeSubdomainInUse)

	owner := startClient(t, s, mine)
	owner.waitURL(t)
	if _, body := get(t, visitor(t, s), "http://localhost"); body != "owner" {
		t.Errorf("right after the takeover visitors see %q", body)
	}
	wantRefusal(t, startClient(t, s, theirs, as(guest)), protocol.CodeOwnerActive)

	// The replaced guest keeps trying and returns once the owner is done.
	owner.stop()
	wantBody(t, s, "guest")
}

func TestGuestExpiryCutsTunnel(t *testing.T) {
	checkLeaks(t)
	s := startSingle(t)
	guest := newGuest(t, s)
	setExpiry(t, s, time.Now().Add(1500*time.Millisecond))
	c := startClient(t, s, saying(t, "guest"), as(guest))
	c.waitURL(t)
	wantBody(t, s, "guest")
	wantEnd(t, c, protocol.CodeTokenExpired)
	if status, _ := get(t, visitor(t, s), "http://localhost"); status != http.StatusNotFound {
		t.Errorf("after expiry: got %d, want 404", status)
	}
}

// setExpiry rewrites the guest token's file, since real ones last a minute or
// more.
func setExpiry(t *testing.T, s *testServer, at time.Time) {
	t.Helper()
	recs, err := s.tokens.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range recs {
		if !rec.Guest {
			continue
		}
		rec.Expires = at
		data, _ := json.Marshal(rec)
		if err := os.WriteFile(filepath.Join(s.dir, rec.ID+".json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGuestRevoke(t *testing.T) {
	checkLeaks(t)
	s := startSingle(t)
	ctx := context.Background()
	c := startClient(t, s, saying(t, "guest"), as(newGuest(t, s)))
	c.waitURL(t)

	st, err := client.GuestStatus(ctx, guestURL(s), s.token)
	if err != nil || !st.GuestLive || st.OwnerLive || st.Token != "" || time.Until(st.Expires) < 59*time.Minute {
		t.Errorf("status = %+v, %v", st, err)
	}
	if st, err = client.RevokeGuest(ctx, guestURL(s), s.token); err != nil || st.GuestLive || !st.Expires.IsZero() {
		t.Errorf("after revoking: %+v, %v", st, err)
	}
	wantEnd(t, c, protocol.CodeUnauthorized)

	// A new token cancels the previous one, including its tunnel.
	c = startClient(t, s, saying(t, "guest"), as(newGuest(t, s)))
	c.waitURL(t)
	next := newGuest(t, s)
	wantEnd(t, c, protocol.CodeUnauthorized)
	startClient(t, s, saying(t, "next"), as(next)).waitURL(t)
	wantBody(t, s, "next")

	// None of this touches the owner.
	owner := startClient(t, s, saying(t, "owner"))
	owner.waitURL(t)
	if _, err := client.RevokeGuest(ctx, guestURL(s), s.token); err != nil {
		t.Fatal(err)
	}
	wantBody(t, s, "owner")
}

func TestGuestAPIAccess(t *testing.T) {
	checkLeaks(t)
	s := startSingle(t)
	ctx := context.Background()
	guest := newGuest(t, s)
	for _, tok := range []string{"", "burrow_wrong", guest} {
		if r, err := client.CreateGuest(ctx, guestURL(s), tok, time.Hour); err == nil || r.Token != "" {
			t.Errorf("token %q may create guests", tok)
		}
		if _, err := client.RevokeGuest(ctx, guestURL(s), tok); err == nil {
			t.Errorf("token %q may revoke guests", tok)
		}
		if _, err := client.GuestStatus(ctx, guestURL(s), tok); err == nil {
			t.Errorf("token %q may read the status", tok)
		}
	}
	for _, ttl := range []time.Duration{-time.Hour, 0, 59 * time.Second, token.MaxGuestTTL + time.Second, 1 << 62} {
		var refusal *protocol.Error
		if _, err := client.CreateGuest(ctx, guestURL(s), s.token, ttl); !errors.As(err, &refusal) || refusal.Code != protocol.CodeBadRequest {
			t.Errorf("lasting %v: got %v", ttl, err)
		}
	}
	// The refusals above must not have cancelled the existing token.
	if _, ok, err := s.tokens.Authenticate(guest); !ok || err != nil {
		t.Errorf("guest token: ok=%v err=%v", ok, err)
	}
	if _, err := client.CreateGuest(ctx, guestURL(s), s.token, token.MaxGuestTTL); err != nil {
		t.Errorf("24 hours refused: %v", err)
	}
	if _, err := client.GuestStatus(ctx, "http://example.com", s.token); err == nil {
		t.Error("token sent over plain HTTP")
	}
}
