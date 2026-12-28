package server

import (
	"net/http/httptest"
	"testing"
)

func TestRedirectHTTPS(t *testing.T) {
	for _, tc := range []struct{ host, port, location string }{
		{"xyz.example.com", "443", "https://xyz.example.com/a?b=1"},
		{"XYZ.example.com:80", "8443", "https://xyz.example.com:8443/a?b=1"},
		{"evil.test", "443", ""},
		{"evilexample.com", "443", ""},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/a?b=1", nil)
		r.Host = tc.host
		RedirectHTTPS("example.com", tc.port).ServeHTTP(w, r)
		if got := w.Header().Get("Location"); got != tc.location {
			t.Errorf("%s: Location = %q, want %q", tc.host, got, tc.location)
		}
	}
}
