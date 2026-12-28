package server

import (
	"fmt"
	"html/template"
	"net/http"
	"strings"
)

type errorPage struct {
	Title  string
	Detail string
}

var errorTemplate = template.Must(template.New("error").Parse(`<!DOCTYPE html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Status}} {{.Title}}</title>
<style>
:root { color-scheme: light dark }
body { font: 16px/1.6 system-ui, sans-serif; max-width: 34rem; margin: 18vh auto; padding: 0 1.5rem }
h1 { font-size: 1.5rem; line-height: 1.3 }
small { opacity: .65 }
</style>
<h1>{{.Title}}</h1>
<p>{{.Detail}}</p>
<small>burrow &middot; HTTP {{.Status}}</small>
</html>
`))

// writeError answers with a page for browsers and plain text for everyone else.
func writeError(w http.ResponseWriter, r *http.Request, status int, p errorPage) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	// Lets callers tell burrow's own errors from the app's.
	h.Set("Burrow-Error", http.StatusText(status))
	if !strings.Contains(r.Header.Get("Accept"), "text/html") {
		h.Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(status)
		fmt.Fprintf(w, "%s\n%s\n", p.Title, p.Detail)
		return
	}
	h.Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = errorTemplate.Execute(w, struct {
		errorPage
		Status int
	}{p, status})
}
