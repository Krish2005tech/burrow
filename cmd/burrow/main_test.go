package main

import (
	"bytes"
	"flag"
	"slices"
	"strings"
	"testing"
	"time"

	"burrow/internal/protocol"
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
