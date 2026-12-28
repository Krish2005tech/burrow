package server

import (
	"net/http"
	"strings"
)

// RedirectHTTPS sends plain HTTP requests for domain and its subdomains to
// HTTPS on httpsPort. Other hosts are refused, because echoing an arbitrary
// Host header would make this an open redirect.
func RedirectHTTPS(domain, httpsPort string) http.Handler {
	port := ""
	if httpsPort != "443" {
		port = ":" + httpsPort
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := normalizeHost(r.Host)
		if host != domain && !strings.HasSuffix(host, "."+domain) {
			http.Error(w, "unknown host", http.StatusNotFound)
			return
		}
		// 308 rather than 301, so that POST requests stay POST requests.
		w.Header().Set("Location", "https://"+host+port+r.URL.RequestURI())
		w.WriteHeader(http.StatusPermanentRedirect)
	})
}
