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

// Architecture and invariants: docs/reference/happy-path-onboarding-and-goldfish/README.md

const (
	humanSessionCookieName = "flapboard_human_session"
	humanSessionMaxAgeSecs = 34560000 // 400 days (maximum standard browser cookie Max-Age)
	humanSessionMaxAge     = time.Duration(humanSessionMaxAgeSecs) * time.Second
	humanCodeTTL           = 2 * time.Minute
	humanCookieVersion     = "v1"
	// humanConsumerCookieVersion marks a named consumer cookie: v2.<unix>.<name>.<hmac>.
	humanConsumerCookieVersion = "v2"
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

// humanSession identifies the caller behind a verified human browser cookie.
// consumer is empty for the host administrator (v1 cookie) and the configured
// consumer name for a named consumer (v2 cookie).
type humanSession struct {
	consumer string
}

func (s *Server) humanSignature(payload string) string {
	mac := hmac.New(sha256.New, []byte(s.humanToken))
	_, _ = mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// signHumanSessionCookie signs the host-admin v1 cookie.
func (s *Server) signHumanSessionCookie(issuedAt time.Time) string {
	payload := fmt.Sprintf("%s.%d", humanCookieVersion, issuedAt.Unix())
	return payload + "." + s.humanSignature(payload)
}

// signConsumerSessionCookie signs a named consumer v2 cookie.
func (s *Server) signConsumerSessionCookie(name string, issuedAt time.Time) string {
	payload := fmt.Sprintf("%s.%d.%s", humanConsumerCookieVersion, issuedAt.Unix(), name)
	return payload + "." + s.humanSignature(payload)
}

// configuredConsumer returns the configured consumer with the given normalized name.
func (s *Server) configuredConsumer(name string) (config.ConsumerConfig, bool) {
	if s.hub == nil {
		return config.ConsumerConfig{}, false
	}
	cfg := s.hub.Config()
	if cfg == nil {
		return config.ConsumerConfig{}, false
	}
	for _, c := range cfg.WebAuth.Consumers {
		if c.Name == name {
			return c, true
		}
	}
	return config.ConsumerConfig{}, false
}

// verifyHumanSessionValue verifies a v1 host-admin or v2 consumer cookie value.
// A v2 cookie fails closed when its name is no longer configured.
func (s *Server) verifyHumanSessionValue(raw string, now time.Time) (humanSession, bool) {
	if s.humanToken == "" || raw == "" {
		return humanSession{}, false
	}
	parts := strings.Split(raw, ".")
	var payload, unixPart, name, sig string
	switch {
	case len(parts) == 3 && parts[0] == humanCookieVersion:
		unixPart, sig = parts[1], parts[2]
		payload = parts[0] + "." + parts[1]
	case len(parts) == 4 && parts[0] == humanConsumerCookieVersion:
		unixPart, name, sig = parts[1], parts[2], parts[3]
		payload = parts[0] + "." + parts[1] + "." + parts[2]
		if _, ok := s.configuredConsumer(name); !ok {
			return humanSession{}, false
		}
	default:
		return humanSession{}, false
	}
	unixSec, err := strconv.ParseInt(unixPart, 10, 64)
	if err != nil || unixSec <= 0 {
		return humanSession{}, false
	}
	issuedAt := time.Unix(unixSec, 0)
	if issuedAt.After(now.Add(5 * time.Minute)) {
		return humanSession{}, false
	}
	if now.Sub(issuedAt) > humanSessionMaxAge {
		return humanSession{}, false
	}
	sigBytes, err := hex.DecodeString(sig)
	if err != nil || len(sigBytes) != sha256.Size {
		return humanSession{}, false
	}
	expected, _ := hex.DecodeString(s.humanSignature(payload))
	if !hmac.Equal(sigBytes, expected) {
		return humanSession{}, false
	}
	return humanSession{consumer: name}, true
}

// humanSessionFromRequest returns the verified human session behind the cookie.
func (s *Server) humanSessionFromRequest(r *http.Request) (humanSession, bool) {
	c, err := r.Cookie(humanSessionCookieName)
	if err != nil {
		return humanSession{}, false
	}
	return s.verifyHumanSessionValue(strings.TrimSpace(c.Value), s.now())
}

// hasValidHumanSession accepts a valid host-admin (v1) or named consumer (v2)
// cookie. It grants shared read access only; approvals need hasAdminHumanSession.
func (s *Server) hasValidHumanSession(r *http.Request) bool {
	_, ok := s.humanSessionFromRequest(r)
	return ok
}

// hasAdminHumanSession accepts only the host-admin v1 cookie.
func (s *Server) hasAdminHumanSession(r *http.Request) bool {
	sess, ok := s.humanSessionFromRequest(r)
	return ok && sess.consumer == ""
}

// setHumanSessionCookie refreshes the caller's existing session identity: a v2
// consumer cookie stays v2 for the same name, and a v1 cookie stays v1.
func (s *Server) setHumanSessionCookie(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.humanSessionFromRequest(r)
	if ok && sess.consumer != "" {
		s.writeHumanSessionCookie(w, r, s.signConsumerSessionCookie(sess.consumer, s.now()))
		return
	}
	s.writeHumanSessionCookie(w, r, s.signHumanSessionCookie(s.now()))
}

// setConsumerSessionCookie sets a v2 cookie for a redeemed consumer link.
func (s *Server) setConsumerSessionCookie(w http.ResponseWriter, r *http.Request, name string) {
	s.writeHumanSessionCookie(w, r, s.signConsumerSessionCookie(name, s.now()))
}

func (s *Server) writeHumanSessionCookie(w http.ResponseWriter, r *http.Request, value string) {
	http.SetCookie(w, &http.Cookie{
		Name:     humanSessionCookieName,
		Value:    value,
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

	// Optional ?principal=<name> (or human:<name>) mints a named consumer link.
	consumer := ""
	if raw := strings.TrimSpace(r.URL.Query().Get("principal")); raw != "" {
		name := strings.ToLower(strings.TrimPrefix(strings.ToLower(raw), "human:"))
		if !consumerNameValid(name) {
			writeError(w, http.StatusBadRequest, "invalid_principal", "principal must be a human:<name> slug ([a-z0-9][a-z0-9_-]*)")
			return
		}
		if _, ok := s.configuredConsumer(name); !ok {
			writeError(w, http.StatusNotFound, "unknown_principal", "principal "+name+" is not configured in web_auth.consumers")
			return
		}
		consumer = name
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
	if s.humanCodeConsumers == nil {
		s.humanCodeConsumers = make(map[string]string)
	}
	for k, exp := range s.humanCodes {
		if !now.Before(exp) {
			delete(s.humanCodes, k)
			delete(s.humanCodeConsumers, k)
		}
	}
	s.humanCodes[code] = expiresAt
	if consumer != "" {
		s.humanCodeConsumers[code] = consumer
	}
	s.humanCodesMu.Unlock()

	body := map[string]any{
		"code":       code,
		"url":        "/auth/human?code=" + url.QueryEscape(code),
		"expires_at": expiresAt.UTC().Format(time.RFC3339),
	}
	if consumer != "" {
		body["principal"] = "human:" + consumer
	}
	writeJSON(w, http.StatusOK, body)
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
	consumer := s.humanCodeConsumers[code]
	if ok {
		delete(s.humanCodes, code)
		delete(s.humanCodeConsumers, code)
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

	if consumer != "" {
		s.setConsumerSessionCookie(w, r, consumer)
	} else {
		// A redeemed host-admin link always issues a fresh v1 host-admin cookie,
		// even when the browser already carries a v2 consumer cookie.
		s.writeHumanSessionCookie(w, r, s.signHumanSessionCookie(s.now()))
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/outbox", http.StatusSeeOther)
}

func consumerNameValid(name string) bool {
	return config.NormalizeConsumersNameValid(name)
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
	if wantsUIJSONMutation(r) || !wantsHTML(r) {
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
		if !s.hasAdminHumanSession(r) {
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
