package httpapi_test

import (
	"encoding/base32"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mphennrichs/nelisa/api/internal/platform/auth"
	"github.com/mphennrichs/nelisa/api/internal/team/domain"
)

func TestLoginWithTwoFactorEndpoint(t *testing.T) {
	s := newServer(t, true, "")
	s.seed("u1", "ana@nelisa.org", "senha-certa", domain.RoleReviewer)

	w := s.do(req{method: "POST", path: "/api/team/auth/login", body: `{"email":"ana@nelisa.org","password":"senha-certa"}`})
	var c struct {
		Challenge string `json:"challenge"`
		ExpiresAt string `json:"expires_at"`
	}
	if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &c) != nil || c.Challenge == "" || c.ExpiresAt == "" {
		t.Fatalf("login = %d %s", w.Code, w.Body)
	}
	if len(w.Result().Cookies()) != 0 || strings.Contains(w.Body.String(), "access_token") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("the password alone must not open a session: %v %s", w.Header(), w.Body)
	}
	wantError(t, s.do(req{method: "GET", path: "/api/team/me", bearer: c.Challenge}), http.StatusUnauthorized, "unauthenticated")

	login2fa := func(challenge, code string) *httptest.ResponseRecorder {
		return s.do(req{method: "POST", path: "/api/team/auth/login/2fa", body: `{"challenge":"` + challenge + `","code":"` + code + `"}`})
	}
	wantError(t, login2fa(c.Challenge, "000000"), http.StatusBadRequest, "invalid_two_factor_code")
	wantError(t, login2fa("x"+c.Challenge, "000000"), http.StatusUnauthorized, "invalid_two_factor_challenge")
	code := domain.TOTPCode(testTOTPSecret, domain.TOTPStep(t0))
	w = login2fa(c.Challenge, code)
	if w.Code != http.StatusOK {
		t.Fatalf("2fa = %d %s", w.Code, w.Body)
	}
	sess := decodeSession(t, w)
	refreshCookie(t, w)
	if sess.User["two_factor_enabled"] != true || sess.User["two_factor_setup_required"] != false {
		t.Errorf("user = %v", sess.User)
	}
	if w := s.do(req{method: "GET", path: "/api/team/me", bearer: sess.AccessToken}); w.Code != http.StatusOK {
		t.Errorf("/me = %d %s", w.Code, w.Body)
	}

	for range domain.MaxTwoFactorFailures - 1 {
		login2fa(c.Challenge, "000000")
	}
	wantError(t, login2fa(c.Challenge, "000000"), http.StatusTooManyRequests, "two_factor_locked")
}

func TestTwoFactorCodeSharesTheLoginRateLimit(t *testing.T) {
	s := newServer(t, true, "")
	for range 10 {
		s.do(req{method: "POST", path: "/api/team/auth/login", body: `{"email":"x@nelisa.org","password":"errada-123"}`, remote: "203.0.113.1:1000"})
	}
	wantError(t, s.do(req{method: "POST", path: "/api/team/auth/login/2fa", body: `{"challenge":"x","code":"000000"}`, remote: "203.0.113.1:1000"}),
		http.StatusTooManyRequests, "too_many_requests")
}

// Com um token roubado, nem a senha do setup nem o código do confirm vão no chute.
func TestTwoFactorActivationIsRateLimitedPerIP(t *testing.T) {
	s := newServer(t, true, "")
	u, _ := domain.NewUser("a1", "Admin", "admin@nelisa.org", "hashed:senha-certa", domain.RoleAdmin, false, t0)
	s.w.Put(u)
	tok := s.tokenFor("a1", auth.RoleAdmin)
	for range 10 {
		s.do(req{method: "POST", path: "/api/team/me/2fa/setup", bearer: tok, body: `{"password":"errada"}`, remote: "203.0.113.1:1000"})
	}
	wantError(t, s.do(req{method: "POST", path: "/api/team/me/2fa/confirm", bearer: tok, body: `{"code":"000000"}`, remote: "203.0.113.1:1000"}),
		http.StatusTooManyRequests, "too_many_requests")
}

func TestAdminWithoutTwoFactorActivatesItFirst(t *testing.T) {
	s := newServer(t, true, "")
	u, _ := domain.NewUser("a1", "Admin", "admin@nelisa.org", "hashed:senha-certa", domain.RoleAdmin, false, t0)
	s.w.Put(u)
	tok := s.tokenFor("a1", auth.RoleAdmin)

	wantError(t, s.do(req{method: "GET", path: "/api/team/users", bearer: tok}), http.StatusForbidden, "two_factor_setup_required")
	if w := s.do(req{method: "GET", path: "/api/team/me", bearer: tok}); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"two_factor_setup_required":true`) {
		t.Errorf("/me = %d %s", w.Code, w.Body)
	}
	wantError(t, s.do(req{method: "POST", path: "/api/team/me/2fa/confirm", bearer: tok, body: `{"code":"123456"}`}), http.StatusConflict, "two_factor_not_started")

	wantError(t, s.do(req{method: "POST", path: "/api/team/me/2fa/setup", bearer: tok, body: `{"password":"errada"}`}), http.StatusForbidden, "wrong_password")
	w := s.do(req{method: "POST", path: "/api/team/me/2fa/setup", bearer: tok, body: `{"password":"senha-certa"}`})
	var setup struct {
		Secret string `json:"secret"`
		URI    string `json:"otpauth_uri"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &setup) != nil || !strings.HasPrefix(setup.URI, "otpauth://totp/") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("setup = %d %v %s", w.Code, w.Header(), w.Body)
	}
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(setup.Secret)
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, s.do(req{method: "POST", path: "/api/team/me/2fa/confirm", bearer: tok, body: `{"code":"000000"}`}), http.StatusBadRequest, "invalid_two_factor_code")
	w = s.do(req{method: "POST", path: "/api/team/me/2fa/confirm", bearer: tok, body: `{"code":"` + domain.TOTPCode(secret, domain.TOTPStep(t0)) + `"}`})
	if w.Code != http.StatusOK {
		t.Fatalf("confirm = %d %s", w.Code, w.Body)
	}
	sess := decodeSession(t, w)
	refreshCookie(t, w)
	if w := s.do(req{method: "GET", path: "/api/team/users", bearer: sess.AccessToken}); w.Code != http.StatusOK {
		t.Errorf("/users after 2FA = %d %s", w.Code, w.Body)
	}
	wantError(t, s.do(req{method: "POST", path: "/api/team/me/2fa/setup", bearer: sess.AccessToken, body: `{"password":"senha-certa"}`}), http.StatusConflict, "two_factor_already_enabled")
}

func TestOnlyAdminResetsTwoFactor(t *testing.T) {
	s := newServer(t, true, "")
	s.seed("a1", "admin@nelisa.org", "senha-certa", domain.RoleAdmin)
	s.seed("r1", "rev@nelisa.org", "senha-certa", domain.RoleReviewer)
	s.seed("e1", "ed@nelisa.org", "senha-certa", domain.RoleEditor)

	for _, tok := range []string{s.tokenFor("e1", auth.RoleEditor), s.tokenFor("r1", auth.RoleReviewer)} {
		wantError(t, s.do(req{method: "POST", path: "/api/team/users/r1/2fa/reset", bearer: tok}), http.StatusForbidden, "forbidden")
	}
	admin := s.tokenFor("a1", auth.RoleAdmin)
	wantError(t, s.do(req{method: "POST", path: "/api/team/users/nobody/2fa/reset", bearer: admin}), http.StatusNotFound, "user_not_found")
	wantError(t, s.do(req{method: "POST", path: "/api/team/users/a1/2fa/reset", bearer: admin}), http.StatusConflict, "cannot_reset_own_two_factor")
	if w := s.do(req{method: "POST", path: "/api/team/users/r1/2fa/reset", bearer: admin}); w.Code != http.StatusNoContent {
		t.Fatalf("reset = %d %s", w.Code, w.Body)
	}
	if w := s.do(req{method: "GET", path: "/api/team/users", bearer: admin}); !strings.Contains(w.Body.String(), `"id":"r1"`) ||
		!strings.Contains(w.Body.String(), `"two_factor_setup_required":true`) {
		t.Errorf("list = %s", w.Body)
	}
}
