package web

import "net/http"

// WithSecurityHeaders sets headers that cost nothing to always send
// and close off a couple of easy wins:
//   - X-Content-Type-Options: nosniff stops a browser from guessing a
//     different content type than what the server declared — relevant
//     mainly for /static/uploads/*, where the content type comes from
//     MIME-sniffing at upload time (see image_upload.go) rather than
//     the client-supplied filename, so there's no reason to let the
//     browser re-sniff it on the way out too.
//   - X-Frame-Options: DENY stops this app from being iframed by any
//     other page, local or remote — there's no legitimate reason for
//     AIvalon to render inside someone else's page.
//   - CSP restricted to directives that never touch inline scripts,
//     htmx or SSE: frame-ancestors (modern XFO), no plugins, no <base>
//     hijack, forms only post back here.
//   - Referrer-Policy: no-referrer keeps local URLs (session/card IDs)
//     out of the Referer sent when following an external link.
//   - Cross-Origin-Resource-Policy: same-origin stops other sites from
//     embedding private uploads or Vault images via <img>/no-cors fetch.
func WithSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "frame-ancestors 'none'; object-src 'none'; base-uri 'self'; form-action 'self'")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}
