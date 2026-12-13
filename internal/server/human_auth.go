package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
)

const (
	humanSessionCookieName = "flapboard_human_session"
	humanSessionMaxAgeSecs = 34560000 // 400 days (maximum standard browser cookie Max-Age)
	humanSessionMaxAge     = time.Duration(humanSessionMaxAgeSecs) * time.Second
	humanCodeTTL           = 2 * time.Minute
	humanCookieVersion     = "v1"
)

func initHumanToken(opts Options) (string, error) {
	if tok := strings.TrimSpace(opts.HumanToken); tok != "" {
		return tok, nil
	}
	if cfgPath := strings.TrimSpace(opts.ConfigPath); cfgPath != "" {
		tokPath := config.HumanTokenPath(cfgPath)
		if opts.ReadOnly {
			if tok, err := config.LoadHumanToken(tokPath); err == nil {
				return tok, nil
			}
		} else {
			return config.EnsureHumanToken(tokPath)
		}
	}
	// Ephemeral in-memory secret when no config path is provided (e.g. unit tests)
	// so human-gate enforcement is always active.
	return randomHexToken(32)
}

func randomHexToken(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate random token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// HumanToken returns the server's host-only human token (for tests).
func (s *Server) HumanToken() string {
	return s.humanToken
}

func (s *Server) now() time.Time {
	if s.humanClock != nil {
		return s.humanClock()
	}
	return time.Now()
}

func (s *Server) signHumanSessionCookie(issuedAt time.Time) string {
	payload := fmt.Sprintf("%s.%d", humanCookieVersion, issuedAt.Unix())
	mac := hmac.New(sha256.New, []byte(s.humanToken))
	_, _ = mac.Write([]byte(payload))
	sig := hex.EncodeToString(mac.Sum(nil))
	return payload + "." + sig
}

func (s *Server) verifyHumanSessionValue(raw string, now time.Time) bool {
	if s.humanToken == "" || raw == "" {
		return false
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 || parts[0] != humanCookieVersion {
		return false
	}
	unixSec, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || unixSec <= 0 {
		return false
	}
	issuedAt := time.Unix(unixSec, 0)
	if issuedAt.After(now.Add(5 * time.Minute)) {
		return false
	}
	if now.Sub(issuedAt) > humanSessionMaxAge {
		return false
	}
	sigBytes, err := hex.DecodeString(parts[2])
	if err != nil || len(sigBytes) != sha256.Size {
		return false
	}
	payload := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, []byte(s.humanToken))
	_, _ = mac.Write([]byte(payload))
	expected := mac.Sum(nil)
	return hmac.Equal(sigBytes, expected)
}

func (s *Server) hasValidHumanSession(r *http.Request) bool {
	c, err := r.Cookie(humanSessionCookieName)
	if err != nil {
		return false
	}
	return s.verifyHumanSessionValue(strings.TrimSpace(c.Value), s.now())
}

func (s *Server) setHumanSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     humanSessionCookieName,
		Value:    s.signHumanSessionCookie(s.now()),
		Path:     "/",
		MaxAge:   humanSessionMaxAgeSecs,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
	})
}

func (s *Server) handleCreateHumanCode(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Get("Authorization")
	token := ""
	if strings.HasPrefix(auth, "Bearer ") {
		token = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	}
	if token == "" || s.humanToken == "" || subtle.ConstantTimeCompare([]byte(token), []byte(s.humanToken)) != 1 {
		writeError(w, http.StatusUnauthorized, "unauthorized", "valid host human.token bearer authorization required")
		return
	}

	code, err := randomHexToken(32)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	now := s.now()
	expiresAt := now.Add(humanCodeTTL)

	s.humanCodesMu.Lock()
	if s.humanCodes == nil {
		s.humanCodes = make(map[string]time.Time)
	}
	for k, exp := range s.humanCodes {
		if !now.Before(exp) {
			delete(s.humanCodes, k)
		}
	}
	s.humanCodes[code] = expiresAt
	s.humanCodesMu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"code":       code,
		"url":        "/auth/human?code=" + url.QueryEscape(code),
		"expires_at": expiresAt.UTC().Format(time.RFC3339),
	})
}

func isPrefetchRequest(r *http.Request) bool {
	if r.Method == http.MethodHead {
		return true
	}
	if strings.Contains(strings.ToLower(r.Header.Get("Sec-Purpose")), "prefetch") {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Purpose")), "prefetch") {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Purpose")), "preview") {
		return true
	}
	return false
}

func (s *Server) handleHumanCodeExchange(w http.ResponseWriter, r *http.Request) {
	if isPrefetchRequest(r) {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		if s.hasValidHumanSession(r) {
			s.setHumanSessionCookie(w, r)
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, "/outbox", http.StatusSeeOther)
			return
		}
		writeHumanAuthCodeError(w, r, "missing human auth code")
		return
	}
	now := s.now()

	s.humanCodesMu.Lock()
	exp, ok := s.humanCodes[code]
	if ok {
		delete(s.humanCodes, code)
	}
	s.humanCodesMu.Unlock()

	if !ok || !now.Before(exp) {
		if s.hasValidHumanSession(r) {
			s.setHumanSessionCookie(w, r)
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, "/outbox", http.StatusSeeOther)
			return
		}
		writeHumanAuthCodeError(w, r, "human auth code is invalid or expired")
		return
	}

	s.setHumanSessionCookie(w, r)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/outbox", http.StatusSeeOther)
}

func writeHumanAuthCodeError(w http.ResponseWriter, r *http.Request, msg string) {
	if strings.Contains(r.Header.Get("Accept"), "text/html") {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>Flapboard Sign-In Link Expired</title></head>
<body style="font-family: system-ui, sans-serif; max-width: 36rem; margin: 4rem auto; padding: 0 1rem; line-height: 1.5;">
  <h1>Sign-in link already used or expired</h1>
  <p>This one-time sign-in link has expired or was already redeemed.</p>
  <p>If you already signed in from this browser, <a href="/outbox">open Outbox</a>. Otherwise, run <code>flapboard auth browser</code> on the host to mint a fresh link.</p>
</body>
</html>`))
		return
	}
	writeError(w, http.StatusUnauthorized, "invalid_code", msg)
}

func checkSameOriginCSRF(r *http.Request) bool {
	sfs := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))
	if sfs != "" {
		if !strings.EqualFold(sfs, "same-origin") && !strings.EqualFold(sfs, "none") {
			return false
		}
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if strings.EqualFold(origin, "null") {
			// Browsers (e.g. Chromium under Referrer-Policy: no-referrer or
			// privacy extensions) can send "Origin: null" on same-origin form
			// POSTs. Trust it only when the forbidden Fetch Metadata header
			// explicitly attests same-origin.
			return strings.EqualFold(sfs, "same-origin")
		}
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
		return true
	}
	if ref := strings.TrimSpace(r.Header.Get("Referer")); ref != "" {
		u, err := url.Parse(ref)
		if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	}
	return true
}

// wantsHTML reports whether the caller is a browser that prefers an HTML page
// over JSON (an explicit text/html entry in Accept; "*/*" alone means API client).
func wantsHTML(r *http.Request) bool {
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html")
}

// writeHumanApprovalRequired answers a human-gated request that lacks a human
// session: friendly HTML with the exact command for browsers, JSON for APIs.
func writeHumanApprovalRequired(w http.ResponseWriter, r *http.Request) {
	if !wantsHTML(r) {
		writeError(w, http.StatusForbidden, "human_approval_required", "human browser session required; run 'flapboard auth browser' on the host")
		return
	}
	cmd := "flapboard auth browser --url " + requestOrigin(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write([]byte(`<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>Flapboard: prove you are a human</title></head>
<body style="font-family: system-ui, sans-serif; max-width: 36rem; margin: 4rem auto; padding: 0 1rem; line-height: 1.5;">
  <h1>Beep boop? Not so fast.</h1>
  <p>This button is for humans only, and this browser has not shown it is one yet. Nothing was changed.</p>
  <p>On the host machine, run this once to sign this browser in:</p>
  <pre><code>` + html.EscapeString(cmd) + `</code></pre>
  <p>Open the link it prints, then go back and click again. The sign-in lasts a long time.</p>
  <p><a href="/outbox">Back to Outbox</a></p>
</body>
</html>`))
}

func (s *Server) requireHumanApproval(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.hasValidHumanSession(r) {
			writeHumanApprovalRequired(w, r)
			return
		}
		if !checkSameOriginCSRF(r) {
			if s.logger != nil {
				s.logger.Warn("csrf guard rejected human approval request",
					"method", r.Method,
					"path", r.URL.Path,
					"host", r.Host,
					"sec_fetch_site", r.Header.Get("Sec-Fetch-Site"),
					"origin", r.Header.Get("Origin"),
					"referer", r.Header.Get("Referer"),
				)
			}
			writeError(w, http.StatusForbidden, "human_approval_required", "cross-origin request rejected by CSRF guard")
			return
		}
		s.setHumanSessionCookie(w, r)
		next.ServeHTTP(w, r)
	})
}

// canonicalLoopbackURL returns the localhost form of a browser request that
// arrived on a loopback IP literal (127.0.0.1 or [::1]). Browsers keep cookies
// per host name, so a human login on localhost is invisible on 127.0.0.1.
// Redirecting every browser page load to one canonical name means the login
// cookie always matches, whichever address the human typed.
func canonicalLoopbackURL(r *http.Request) (string, bool) {
	if r == nil || r.URL == nil || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return "", false
	}
	if r.Header.Get("X-Forwarded-Host") != "" || strings.HasPrefix(r.URL.Path, "/v1/") {
		return "", false
	}
	if !wantsHTML(r) {
		return "", false
	}
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil {
		host, port = strings.Trim(r.Host, "[]"), ""
	}
	if host != "127.0.0.1" && host != "::1" {
		return "", false
	}
	target := "localhost"
	if port != "" {
		target = net.JoinHostPort("localhost", port)
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + target + r.URL.RequestURI(), true
}

func (s *Server) loopbackCanonicalMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, ok := canonicalLoopbackURL(r); ok {
			http.Redirect(w, r, u, http.StatusTemporaryRedirect)
			return
		}
		next.ServeHTTP(w, r)
	})
}
