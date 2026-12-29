package client

import (
	"testing"
	"time"
)

func TestBackoff(t *testing.T) {
	b := backoff{min: 100 * time.Millisecond, max: time.Second}
	for i, base := range []time.Duration{100, 200, 400, 800, 1000, 1000} {
		base *= time.Millisecond
		if d := b.next(); d < base/2 || d > base {
			t.Errorf("attempt %d: %v not in [%v, %v]", i, d, base/2, base)
		}
	}
	for range 100 {
		if d := b.next(); d < 500*time.Millisecond || d > time.Second {
			t.Fatalf("delay %v out of range", d)
		}
	}
	b.reset()
	if d := b.next(); d > 100*time.Millisecond {
		t.Errorf("after reset: %v", d)
	}
}

func TestEndpointURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://tunnel.example.com":      "wss://tunnel.example.com/_burrow/connect",
		"https://tunnel.example.com:8443": "wss://tunnel.example.com:8443/_burrow/connect",
		"tunnel.example.com":              "wss://tunnel.example.com/_burrow/connect",
		"wss://tunnel.example.com/":       "wss://tunnel.example.com/_burrow/connect",
		"http://localhost:8080":           "ws://localhost:8080/_burrow/connect",
		"http://[::1]:8080":               "ws://[::1]:8080/_burrow/connect",
	} {
		if got, err := endpointURL(in); err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", in, got, err, want)
		}
	}
	// The last ones would send the token in clear text over a network.
	for _, in := range []string{"", "ftp://x", "https://", "http://tunnel.example.com", "ws://10.0.0.1"} {
		if got, err := endpointURL(in); err == nil {
			t.Errorf("%q accepted as %q", in, got)
		}
	}
}
