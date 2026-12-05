package main

import (
	"context"
	"encoding/base32"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	auditstore "github.com/mphennrichs/nelisa/api/internal/audit/store"
	"github.com/mphennrichs/nelisa/api/internal/platform/clock"
	"github.com/mphennrichs/nelisa/api/internal/platform/httpx"
	"github.com/mphennrichs/nelisa/api/internal/platform/testdb"
	teamapp "github.com/mphennrichs/nelisa/api/internal/team/app"
	teamdomain "github.com/mphennrichs/nelisa/api/internal/team/domain"
)

// Teste de ponta a ponta com o Postgres real: roteador, casos de uso, stores
// do team e da Auditoria ligados como em produção.
func TestTeamEndToEndWithAudit(t *testing.T) {
	pool, _ := testdb.New(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := testConfig()
	cfg.BootstrapToken = "segredo-de-bootstrap-e2e"
	clk := clock.System{}
	h := newRouter(cfg, pool, newTeamModule(cfg, postgresTeamPorts(pool, clk, testBox()), clk, logger), fakeContent(logger), logger)

	do := func(method, path, body, bearer string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.RemoteAddr = "192.0.2.10:1234"
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	code := func(w *httptest.ResponseRecorder) string {
		var e httpx.ErrorBody
		_ = json.Unmarshal(w.Body.Bytes(), &e)
		return e.Error.Code
	}
	var session struct {
		AccessToken string `json:"access_token"`
		User        struct{ ID, Role string }
	}

	w := do("POST", "/api/team/auth/bootstrap",
		`{"token":"segredo-de-bootstrap-e2e","name":"Ana","email":"ana@nelisa.org","password":"senha-forte"}`, "", nil)
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &session) != nil || session.User.Role != "admin" {
		t.Fatalf("bootstrap: %d %s", w.Code, w.Body)
	}
	adminID, adminTok := session.User.ID, session.AccessToken
	if w := do("GET", "/api/team/users", "", adminTok, nil); w.Code != http.StatusForbidden || code(w) != "two_factor_setup_required" {
		t.Fatalf("admin before 2FA: %d %s", w.Code, w.Body)
	}
	secret, adminTok := enrollTwoFactor(t, h, adminTok, "senha-forte")

	// Com 2FA, a senha só rende o desafio; o código do passo seguinte
	// (o da ativação já foi gasto) abre a sessão.
	w = do("POST", "/api/team/auth/login", `{"email":"ana@nelisa.org","password":"senha-forte"}`, "", nil)
	var challenge struct{ Challenge string }
	if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &challenge) != nil {
		t.Fatalf("login with 2FA: %d %s", w.Code, w.Body)
	}
	next := teamdomain.TOTPCode(secret, teamdomain.TOTPStep(time.Now())+1)
	if w := do("POST", "/api/team/auth/login/2fa", `{"challenge":"`+challenge.Challenge+`","code":"`+next+`"}`, "", nil); w.Code != http.StatusOK {
		t.Fatalf("2fa code: %d %s", w.Code, w.Body)
	}

	w = do("POST", "/api/team/users", `{"name":"Bia","email":"bia@nelisa.org","password":"temporaria","role":"editor"}`, adminTok, nil)
	var created struct{ ID string }
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &created) != nil {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}

	// Falhas de login (#13): sem ator, com o motivo; o e-mail sem conta
	// não é gravado.
	if w := do("POST", "/api/team/auth/login", `{"email":"bia@nelisa.org","password":"errada-123"}`, "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("senha errada: %d %s", w.Code, w.Body)
	}
	if w := do("POST", "/api/team/auth/login", `{"email":"ninguem@nelisa.org","password":"errada-123"}`, "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("e-mail sem conta: %d %s", w.Code, w.Body)
	}
	var failed int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM audit.events
		WHERE action = 'user.login_failed' AND actor_id IS NULL
		AND ((target_type = 'user' AND target_id = $1 AND metadata->>'reason' = 'invalid_password')
		  OR (target_type = 'login' AND target_id = 'unknown_email' AND metadata::text NOT LIKE '%ninguem%'))`, created.ID).Scan(&failed); err != nil || failed != 2 {
		t.Fatalf("falhas de login auditadas = %d, %v", failed, err)
	}

	w = do("POST", "/api/team/auth/login", `{"email":"BIA@nelisa.org","password":"temporaria"}`, "", nil)
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &session) != nil {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	// Sem trocar a temporária, a Bia nem chegaria à checagem de role.
	w = do("POST", "/api/team/me/password", `{"current_password":"temporaria","new_password":"senha-da-bia"}`, session.AccessToken, nil)
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &session) != nil {
		t.Fatalf("change password: %d %s", w.Code, w.Body)
	}
	editorTok := session.AccessToken
	var cookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == "nelisa_refresh" {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("no refresh cookie")
	}
	if w := do("PATCH", "/api/team/users/"+created.ID, `{"role":"admin"}`, editorTok, nil); w.Code != http.StatusForbidden || code(w) != "forbidden" {
		t.Fatalf("editor promoting herself: %d %s", w.Code, w.Body)
	}
	if w := do("POST", "/api/team/auth/refresh", "", "", cookie); w.Code != http.StatusOK {
		t.Fatalf("refresh: %d %s", w.Code, w.Body)
	}

	if w := do("PATCH", "/api/team/users/"+created.ID, `{"role":"reviewer"}`, adminTok, nil); w.Code != http.StatusOK {
		t.Fatalf("role: %d %s", w.Code, w.Body)
	}
	if w := do("POST", "/api/team/users/"+created.ID+"/2fa/reset", "", adminTok, nil); w.Code != http.StatusNoContent {
		t.Fatalf("2fa reset: %d %s", w.Code, w.Body)
	}
	if w := do("POST", "/api/team/users/"+created.ID+"/password", `{"password":"nova-temporaria"}`, adminTok, nil); w.Code != http.StatusNoContent {
		t.Fatalf("reset: %d %s", w.Code, w.Body)
	}
	// the reset ended Bia's sessions
	if w := do("GET", "/api/team/me", "", editorTok, nil); w.Code != http.StatusUnauthorized || code(w) != "session_expired" {
		t.Fatalf("token from before the reset: %d %s", w.Code, w.Body)
	}
	if w := do("POST", "/api/team/users/"+created.ID+"/deactivate", "", adminTok, nil); w.Code != http.StatusOK {
		t.Fatalf("deactivate: %d %s", w.Code, w.Body)
	}

	events, err := auditstore.New(pool).ListByTarget(context.Background(), "user", created.ID)
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	logins := 0
	for _, e := range events {
		if e.Action == teamapp.ActionUserLoginFailed {
			continue // conferido acima
		}
		if e.Action == teamapp.ActionUserLogin {
			// O login (#13) é da própria pessoa, gravado no Postgres.
			if e.ActorID != created.ID {
				t.Errorf("login by %q, want %q", e.ActorID, created.ID)
			}
			logins++
			continue
		}
		if e.ActorID != adminID {
			t.Errorf("event %s by %q, want admin", e.Action, e.ActorID)
		}
		actions = append(actions, e.Action)
	}
	if logins == 0 {
		t.Error("o login não foi auditado")
	}
	want := []string{teamapp.ActionUserCreate, teamapp.ActionUserRoleChange, teamapp.ActionUserTwoFactorReset, teamapp.ActionUserPasswordReset, teamapp.ActionUserDeactivate}
	if strings.Join(actions, ",") != strings.Join(want, ",") {
		t.Errorf("audit = %v, want %v", actions, want)
	}
	var adminActions []string
	admin, _ := auditstore.New(pool).ListByTarget(context.Background(), "user", adminID)
	for _, e := range admin {
		adminActions = append(adminActions, e.Action)
	}
	if want := []string{teamapp.ActionUserBootstrap, teamapp.ActionUserTwoFactorEnable, teamapp.ActionUserLoginChallenge, teamapp.ActionUserLogin}; strings.Join(adminActions, ",") != strings.Join(want, ",") {
		t.Errorf("admin audit = %v, want %v", adminActions, want)
	}
	assertNoSecretsInAudit(t, pool, base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret))
}

func assertNoSecretsInAudit(t *testing.T, pool *pgxpool.Pool, more ...string) {
	t.Helper()
	var dump string
	if err := pool.QueryRow(context.Background(), "SELECT coalesce(string_agg(metadata::text, ' '), '') FROM audit.events").Scan(&dump); err != nil {
		t.Fatal(err)
	}
	for _, secret := range append([]string{"temporaria", "senha-forte", "senha-da-bia", "$2a$"}, more...) {
		if strings.Contains(dump, secret) {
			t.Fatalf("audit metadata carries a secret (%q): %s", secret, dump)
		}
	}
}

// enrollTwoFactor ativa o 2FA de quem tem token e devolve a chave e o
// token da sessão nova (a ativação encerra as outras).
func enrollTwoFactor(t *testing.T, h http.Handler, token, password string) (secret []byte, newToken string) {
	t.Helper()
	call := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.RemoteAddr = "192.0.2.250:1234"
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	var setup struct {
		Secret string `json:"secret"`
	}
	w := call("/api/team/me/2fa/setup", `{"password":"`+password+`"}`)
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &setup) != nil {
		t.Fatalf("2fa setup: %d %s", w.Code, w.Body)
	}
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(setup.Secret)
	if err != nil {
		t.Fatal(err)
	}
	w = call("/api/team/me/2fa/confirm", `{"code":"`+teamdomain.TOTPCode(secret, teamdomain.TOTPStep(time.Now()))+`"}`)
	var s struct {
		AccessToken string `json:"access_token"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &s) != nil {
		t.Fatalf("2fa confirm: %d %s", w.Code, w.Body)
	}
	return secret, s.AccessToken
}
