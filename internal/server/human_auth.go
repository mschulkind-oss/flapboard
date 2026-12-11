package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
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

func (s *Server) handleHumanCodeExchange(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		writeError(w, http.StatusUnauthorized, "invalid_code", "missing human auth code")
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
		writeError(w, http.StatusUnauthorized, "invalid_code", "human auth code is invalid or expired")
		return
	}

	s.setHumanSessionCookie(w, r)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/outbox", http.StatusSeeOther)
}

func checkSameOriginCSRF(r *http.Request) bool {
	if sfs := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")); sfs != "" {
		if !strings.EqualFold(sfs, "same-origin") && !strings.EqualFold(sfs, "none") {
			return false
		}
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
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

func (s *Server) requireHumanApproval(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.hasValidHumanSession(r) {
			writeError(w, http.StatusForbidden, "human_approval_required", "human browser session required; run 'flapboard auth browser' on the host")
			return
		}
		if !checkSameOriginCSRF(r) {
			writeError(w, http.StatusForbidden, "human_approval_required", "cross-origin request rejected by CSRF guard")
			return
		}
		s.setHumanSessionCookie(w, r)
		next.ServeHTTP(w, r)
	})
}
