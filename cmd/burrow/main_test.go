package main

import (
	"bytes"
	"flag"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/krish2005tech/burrow/internal/protocol"
)

func TestParseInterspersed(t *testing.T) {
	for _, args := range [][]string{
		{"3000", "--subdomain", "xyz"},
		{"--subdomain", "xyz", "3000"},
		{"--subdomain=xyz", "3000"},
	} {
		fs := flag.NewFlagSet("", flag.ContinueOnError)
		sub := fs.String("subdomain", "", "")
		pos, err := parseInterspersed(fs, args)
		if err != nil || !slices.Equal(pos, []string{"3000"}) || *sub != "xyz" {
			t.Errorf("%v: positional %v, subdomain %q, err %v", args, pos, *sub, err)
		}
	}
}

func TestLocalAddr(t *testing.T) {
	for in, want := range map[string]string{
		"3000":             "localhost:3000",
		"127.0.0.1:3000":   "127.0.0.1:3000",
		"[::1]:3000":       "[::1]:3000",
		"192.168.1.5:8080": "192.168.1.5:8080",
	} {
		if got, err := localAddr(in); err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "abc", "0", "70000", ":3000", "http://localhost:3000", "localhost:x"} {
		if got, err := localAddr(in); err == nil {
			t.Errorf("%q accepted as %q", in, got)
		}
	}
}

func TestRequestLine(t *testing.T) {
	var buf bytes.Buffer
	u := &ui{out: &buf, now: func() time.Time { return time.Date(2026, 1, 1, 9, 8, 7, 0, time.UTC) }}
	u.request(protocol.RequestEvent{Method: "GET", Path: "/a\x1b[2J\nb", Status: 200, Duration: 12340 * time.Microsecond})
	if got, want := buf.String(), "09:08:07  GET     200    12.3ms  /a[2Jb\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if strings.ContainsRune(buf.String(), 0x1b) {
		t.Error("escape sequence reached the terminal")
	}
}

func TestGuestFlags(t *testing.T) {
	t.Setenv("BURROW_SERVER", "https://tunnel.example.com")
	t.Setenv("BURROW_TOKEN", "burrow_mine")
	for _, args := range [][]string{
		{"3000", "--guest"},             // Must not fall back to the saved token.
		{"3000", "--token", "burrow_x"}, // Must not be mistaken for a login.
	} {
		if err := runHTTP(t.Context(), args); err == nil || !strings.Contains(err.Error(), "go together") {
			t.Errorf("%v: got %v", args, err)
		}
	}
	if err := runGuest(t.Context(), []string{"create", "--time", "soon"}); err == nil {
		t.Error("invalid time accepted")
	}
}

func TestGuestOutput(t *testing.T) {
	now := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	var buf bytes.Buffer
	printInvite(&buf, "https://t.example.com", protocol.GuestReply{Token: "burrow_x", Expires: now})
	if want := "burrow http 3000 --server https://t.example.com --guest --token burrow_x\n"; !strings.Contains(buf.String(), want) {
		t.Errorf("invite lacks the command:\n%s", buf.String())
	}
	buf.Reset()
	printStatus(&buf, protocol.GuestReply{Expires: now.Add(90 * time.Minute), GuestLive: true}, now)
	if out := buf.String(); !strings.Contains(out, "your guest") || !strings.Contains(out, "1h30m0s left") {
		t.Errorf("status = %q", out)
	}
}
