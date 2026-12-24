package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v4/internal/view"
)

// csrfField is the form field every write carries: CSRF(token).
const csrfField = "csrf"

// unauthorizedPage is the whole answer to a request without the token: it
// says where the token is and nothing else.
const unauthorizedPage = "<!DOCTYPE html>\n<html lang=\"en\"><head><meta charset=\"utf-8\">" +
	"<meta name=\"viewport\" content=\"width=device-width,initial-scale=1\"><title>cairn web</title></head>" +
	"<body><p>" + view.WebOpenURL + "</p>" +
	"<form method=\"post\" action=\"/pair\"><p><label>Pairing code (cairn web pair) " +
	"<input name=\"code\" inputmode=\"numeric\" autocomplete=\"one-time-code\" pattern=\"[0-9 ]*\" maxlength=\"7\" autofocus></label> " +
	"<button>Sign in</button></p></form></body></html>\n"

// CSRF is the form token of a launch: hex HMAC-SHA256(token, "csrf").
func CSRF(token string) string {
	m := hmac.New(sha256.New, []byte(token))
	m.Write([]byte("csrf"))
	return hex.EncodeToString(m.Sum(nil))
}

// tokenEqual compares a presented secret with the expected one in
// constant time. Both are hashed first, so not even the length leaks.
func tokenEqual(got, want string) bool {
	if len(want) == 0 || len(got) == 0 {
		return false
	}
	g, w := sha256.Sum256([]byte(got)), sha256.Sum256([]byte(want))
	return subtle.ConstantTimeCompare(g[:], w[:]) == 1
}

// cookieName is cairn_<port>: browsers share cookies across ports, so two
// launches on two ports each read only their own.
func (s *Server) cookieName() string { return "cairn_" + strconv.Itoa(s.port) }

// checkHost answers 421 unless Host is exactly one of this server's own
// (DNS rebinding: a foreign name resolving to 127.0.0.1).
func (s *Server) checkHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.hosts[r.Host] {
			refuse(w, view.WebWrongHost, http.StatusMisdirectedRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// checkToken lets a request through with the launch token as the
// Authorization bearer or the port's cookie. ?t=<token> (the URL printed
// to the terminal) sets the cookie and answers 303 to the same path and
// query without t, so the token leaves the address bar (and every later
// Referer). ?c=<code> alone (the URL given to the browser launcher) spends
// a single-use launch code, sets the cookie and answers 303 to /.
// Anything else: 401.
//
// Cookies are not separated by port: any HTTP service on this host (or
// script injected into one) can set cairn_<port>. A planted value never
// authenticates (it is not the token, and every value sent is checked, so
// a planted one cannot shadow the real one), but it can overwrite the
// real cookie (same name and path: the user is logged out until he opens
// the printed URL again), and a cookie bomb over the header limit makes
// every request 431 until the user clears the host's cookies. Plain http
// has no fix (__Host- needs Secure); spec §10 lists it.
func (s *Server) checkToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/pair" {
			s.pair(w, r)
			return
		}
		if r.Method == http.MethodGet && pwaPublic(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		q, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			unauthorized(w)
			return
		}
		if cs, ok := q["c"]; ok {
			if len(cs) != 1 || len(q) != 1 || !s.redeem(cs[0]) {
				unauthorized(w)
				return
			}
			s.setCookie(w, r)
			w.Header().Set("Location", "/")
			w.WriteHeader(http.StatusSeeOther)
			return
		}
		if ts, ok := q["t"]; ok {
			if len(ts) != 1 || !tokenEqual(ts[0], s.token) {
				unauthorized(w)
				return
			}
			q.Del("t")
			loc := sameOriginPath(r.URL.EscapedPath())
			if enc := q.Encode(); enc != "" {
				loc += "?" + enc
			}
			s.setCookie(w, r)
			w.Header().Set("Location", loc)
			w.WriteHeader(http.StatusSeeOther)
			return
		}
		if !s.authorized(r) {
			unauthorized(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// setCookie sets the session cookie: the token, HttpOnly, SameSite=Strict,
// and Secure when r came through ui.web.origin (the browser is on https);
// a loopback login stays plain http, where a Secure cookie would be
// dropped.
func (s *Server) setCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(), Value: s.token, Path: "/", HttpOnly: true,
		Secure: s.viaOrigin(r), SameSite: http.SameSiteStrictMode})
}

// viaOrigin reports whether r's Host is ui.web.origin's host.
func (s *Server) viaOrigin(r *http.Request) bool {
	if s.o.Origin == "" {
		return false
	}
	u, err := url.Parse(s.o.Origin)
	return err == nil && r.Host == u.Host
}

// originOK reports whether r carries exactly one Origin header that is
// this server's own: ui.web.origin when Host is that origin's host,
// else http://<Host>. X-Forwarded-* and Tailscale headers are never read.
func (s *Server) originOK(r *http.Request) bool {
	o := r.Header.Values("Origin")
	if len(o) != 1 {
		return false
	}
	if s.viaOrigin(r) {
		// Reached through the https origin: only that origin writes.
		return o[0] == s.o.Origin
	}
	return o[0] == "http://"+r.Host
}

// authorized reports whether r carries the token: an Authorization header,
// when present, decides alone (a wrong one is never rescued by a cookie).
func (s *Server) authorized(r *http.Request) bool {
	if hs := r.Header.Values("Authorization"); len(hs) > 0 {
		if len(hs) != 1 {
			return false
		}
		scheme, cred, ok := strings.Cut(hs[0], " ")
		return ok && strings.EqualFold(scheme, "Bearer") && tokenEqual(cred, s.token)
	}
	for _, c := range r.CookiesNamed(s.cookieName()) {
		if tokenEqual(c.Value, s.token) {
			return true
		}
	}
	return false
}

// sameOriginPath is p when a browser reads it as a path on this origin,
// else "/": "//host" or "/\host" would leave it.
func sameOriginPath(p string) string {
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\\") ||
		strings.ContainsFunc(p, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return "/"
	}
	return p
}

// unauthorized answers 401 with unauthorizedPage.
func unauthorized(w http.ResponseWriter) {
	closeAfter(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = io.WriteString(w, unauthorizedPage)
}

// checkWrite lets GET and HEAD through. Anything else is a write: refused
// on a read-only server, and otherwise it needs Origin equal to this
// server's own, Sec-Fetch-Site absent or same-origin, and the csrf form
// field (urlencoded body only) equal to CSRF(token). No CORS: a preflight
// is refused like any other foreign write.
func (s *Server) checkWrite(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}
		if s.o.ReadOnly {
			refuse(w, view.WebReadOnly, http.StatusForbidden)
			return
		}
		if !s.originOK(r) {
			forbidden(w)
			return
		}
		if sf := r.Header.Values("Sec-Fetch-Site"); len(sf) > 1 || len(sf) == 1 && sf[0] != "same-origin" {
			forbidden(w)
			return
		}
		if strings.HasPrefix(r.URL.Path, hubPrefix+"/") {
			// The hub inbox's JSON API: the CSRF token comes in a header (a
			// custom header also forces a CORS preflight, which is refused).
			if v := r.Header.Values(hubCSRFHeader); len(v) != 1 || !tokenEqual(v[0], s.csrf) {
				forbidden(w)
				return
			}
			if ct := r.Header.Get("Content-Type"); ct != "" || r.ContentLength != 0 {
				if mt, _, err := mime.ParseMediaType(ct); err != nil || mt != "application/json" {
					forbidden(w)
					return
				}
			}
			next.ServeHTTP(w, r)
			return
		}
		if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/x-www-form-urlencoded" {
			forbidden(w)
			return
		}
		if err := r.ParseForm(); err != nil {
			var mbe *http.MaxBytesError
			var ne net.Error
			switch {
			case errors.As(err, &mbe):
				tooLarge(w, r)
			case errors.As(err, &ne) && ne.Timeout():
				refuse(w, view.WebSlowBody, http.StatusRequestTimeout)
			default:
				forbidden(w)
			}
			return
		}
		// The whole body is in: the handler is not bound by its deadline.
		_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
		if v := r.PostForm[csrfField]; len(v) != 1 || !tokenEqual(v[0], s.csrf) {
			forbidden(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// forbidden answers a write that did not come from this server's page.
func forbidden(w http.ResponseWriter) {
	refuse(w, view.WebForbidden, http.StatusForbidden)
}
