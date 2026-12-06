package app_test

import (
	"context"
	"encoding/base32"
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/mphennrichs/nelisa/api/internal/team/app"
	"github.com/mphennrichs/nelisa/api/internal/team/app/fakes"
	"github.com/mphennrichs/nelisa/api/internal/team/domain"
)

func (e *env) setupTwoFactor() *app.SetupTwoFactor {
	return app.NewSetupTwoFactor(e.w.Users(), fakes.Hasher{}, fakes.Box{})
}
func (e *env) confirmTwoFactor() *app.ConfirmTwoFactor {
	return app.NewConfirmTwoFactor(e.w.Users(), e.w.Tokens(), fakes.Box{}, e.sessions, e.w.Tx(), e.w.Audit(), e.clk)
}
func (e *env) loginTwoFactor() *app.LoginTwoFactor {
	return app.NewLoginTwoFactor(e.w.Users(), e.access, fakes.Box{}, e.sessions, e.w.Tx(), e.w.Audit(), e.clk)
}
func (e *env) resetTwoFactor() *app.ResetTwoFactor {
	return app.NewResetTwoFactor(e.w.Users(), e.w.Tokens(), e.w.Tx(), e.w.Audit(), e.clk)
}

// code é o código do app autenticador agora.
func (e *env) code(secret []byte) string {
	return domain.TOTPCode(secret, domain.TOTPStep(e.clk.Now()))
}

// enrolled cadastra alguém com 2FA ativo e devolve a chave.
func (e *env) enrolled(t *testing.T, id, email, password string, role domain.Role) []byte {
	t.Helper()
	e.user(t, id, email, password, role)
	ctx := as(id, role)
	setup, err := e.setupTwoFactor().Execute(ctx, app.SetupTwoFactorInput{Password: password})
	if err != nil {
		t.Fatal(err)
	}
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(setup.Secret)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.confirmTwoFactor().Execute(ctx, app.ConfirmTwoFactorInput{Code: e.code(secret)}); err != nil {
		t.Fatal(err)
	}
	// O próximo código é de outro passo: o da ativação não entra de novo.
	e.clk.Advance(domain.TOTPPeriod)
	return secret
}

func (e *env) challenge(t *testing.T, email, password string) string {
	t.Helper()
	r, err := e.loginWithResult().Execute(context.Background(), app.LoginInput{Email: email, Password: password})
	if err != nil || r.Challenge == "" || r.Session.AccessToken != "" {
		t.Fatalf("login with 2FA = %+v, %v", r, err)
	}
	return r.Challenge
}

func TestSetupTwoFactorGivesTheAuthenticatorItsKey(t *testing.T) {
	e := newEnv()
	e.user(t, "u1", "ana@nelisa.org", "senha-certa", domain.RoleReviewer)
	ctx := as("u1", domain.RoleReviewer)
	if _, err := e.setupTwoFactor().Execute(ctx, app.SetupTwoFactorInput{Password: "senha-errada"}); !errors.Is(err, app.ErrInvalidCredentials) {
		t.Errorf("setup with a stolen access token and no password: %v", err)
	}
	if u, _ := e.w.Users().FindByID(ctx, "u1"); u.TwoFactorSecret != nil {
		t.Error("a wrong password stores no key")
	}
	setup, err := e.setupTwoFactor().Execute(ctx, app.SetupTwoFactorInput{Password: "senha-certa"})
	if err != nil {
		t.Fatal(err)
	}
	uri, err := url.Parse(setup.URI)
	if err != nil || uri.Scheme != "otpauth" || uri.Host != "totp" || uri.Path != "/Nelisa:ana@nelisa.org" {
		t.Fatalf("uri = %q, %v", setup.URI, err)
	}
	q := uri.Query()
	if q.Get("secret") != setup.Secret || q.Get("issuer") != "Nelisa" || q.Get("digits") != "6" || q.Get("period") != "30" || q.Get("algorithm") != "SHA1" {
		t.Errorf("query = %v", q)
	}
	secret, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(setup.Secret)
	u, _ := e.w.Users().FindByID(ctx, "u1")
	if len(secret) != domain.TOTPSecretBytes || u.TwoFactorEnabled() {
		t.Fatalf("secret of %d bytes, user %+v", len(secret), u)
	}
	if opened, err := (fakes.Box{}).Open(u.TwoFactorSecret, []byte("u1")); err != nil || string(opened) != string(secret) {
		t.Errorf("stored secret must be sealed for u1: %q, %v", u.TwoFactorSecret, err)
	}

	again, _ := e.setupTwoFactor().Execute(ctx, app.SetupTwoFactorInput{Password: "senha-certa"})
	if again.Secret == setup.Secret {
		t.Error("restarting the setup draws a new key")
	}
	if _, err := e.confirmTwoFactor().Execute(ctx, app.ConfirmTwoFactorInput{Code: e.code(secret)}); !errors.Is(err, app.ErrInvalidTwoFactorCode) {
		t.Errorf("code of the replaced key: %v", err)
	}
}

func TestConfirmTwoFactorEndsPasswordOnlySessions(t *testing.T) {
	e := newEnv()
	e.user(t, "u1", "ana@nelisa.org", "senha-certa", domain.RoleAdmin)
	ctx := as("u1", domain.RoleAdmin)
	if _, err := e.confirmTwoFactor().Execute(ctx, app.ConfirmTwoFactorInput{Code: "123456"}); !errors.Is(err, app.ErrTwoFactorNotStarted) {
		t.Errorf("confirm before setup: %v", err)
	}
	old, _ := e.login().Execute(context.Background(), app.LoginInput{Email: "ana@nelisa.org", Password: "senha-certa"})
	setup, _ := e.setupTwoFactor().Execute(ctx, app.SetupTwoFactorInput{Password: "senha-certa"})
	secret, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(setup.Secret)

	for _, code := range []string{"", "000000", domain.TOTPCode(secret, domain.TOTPStep(e.clk.Now())+2)} {
		if _, err := e.confirmTwoFactor().Execute(ctx, app.ConfirmTwoFactorInput{Code: code}); !errors.Is(err, app.ErrInvalidTwoFactorCode) {
			t.Errorf("code %q: %v", code, err)
		}
	}
	e.clk.Advance(time.Second)
	s, err := e.confirmTwoFactor().Execute(ctx, app.ConfirmTwoFactorInput{Code: " " + e.code(secret) + " "})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := e.w.Users().FindByID(ctx, "u1")
	if !u.TwoFactorEnabled() || u.TwoFactorLastStep != domain.TOTPStep(e.clk.Now()) || !s.User.TwoFactorEnabled() {
		t.Fatalf("user = %+v", u)
	}
	toks := e.w.TokensOf("u1")
	if len(toks) != 1 || toks[0].TokenHash != app.HashRefreshToken(s.RefreshToken) {
		t.Errorf("only the new session survives: %+v", toks)
	}
	if _, err := e.authenticate().Execute(context.Background(), app.AuthenticateInput{AccessToken: old.AccessToken, ForSelf: true}); !errors.Is(err, app.ErrSessionExpired) {
		t.Errorf("password-only session after enabling: %v", err)
	}
	if _, err := e.authenticate().Execute(context.Background(), app.AuthenticateInput{AccessToken: s.AccessToken}); err != nil {
		t.Errorf("new session: %v", err)
	}
	ev := e.w.Events()
	last := ev[len(ev)-1]
	if last.Action != app.ActionUserTwoFactorEnable || last.ActorID != "u1" || last.TargetID != "u1" || !last.InTx {
		t.Errorf("audit = %+v", last)
	}
	if _, err := e.setupTwoFactor().Execute(ctx, app.SetupTwoFactorInput{Password: "senha-certa"}); !errors.Is(err, domain.ErrTwoFactorAlreadyEnabled) {
		t.Errorf("setup over an active 2FA: %v", err)
	}
	if _, err := e.confirmTwoFactor().Execute(ctx, app.ConfirmTwoFactorInput{Code: e.code(secret)}); !errors.Is(err, domain.ErrTwoFactorAlreadyEnabled) {
		t.Errorf("confirm twice: %v", err)
	}
}

func TestConfirmTwoFactorRollsBackWhenAuditFails(t *testing.T) {
	e := newEnv()
	e.user(t, "u1", "ana@nelisa.org", "senha-certa", domain.RoleAdmin)
	ctx := as("u1", domain.RoleAdmin)
	setup, _ := e.setupTwoFactor().Execute(ctx, app.SetupTwoFactorInput{Password: "senha-certa"})
	secret, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(setup.Secret)
	e.w.AuditErr = fakes.ErrBoom
	if _, err := e.confirmTwoFactor().Execute(ctx, app.ConfirmTwoFactorInput{Code: e.code(secret)}); !errors.Is(err, fakes.ErrBoom) {
		t.Fatalf("err = %v", err)
	}
	if u, _ := e.w.Users().FindByID(ctx, "u1"); u.TwoFactorEnabled() || len(e.w.TokensOf("u1")) != 0 {
		t.Errorf("enabled without audit: %+v", u)
	}
}

func TestConfirmTwoFactorLocksAfterTooManyWrongCodes(t *testing.T) {
	e := newEnv()
	e.user(t, "u1", "ana@nelisa.org", "senha-certa", domain.RoleAdmin)
	ctx := as("u1", domain.RoleAdmin)
	setup, _ := e.setupTwoFactor().Execute(ctx, app.SetupTwoFactorInput{Password: "senha-certa"})
	secret, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(setup.Secret)
	try := func(code string) error {
		_, err := e.confirmTwoFactor().Execute(ctx, app.ConfirmTwoFactorInput{Code: code})
		return err
	}
	for i := 1; i < domain.MaxTwoFactorFailures; i++ {
		if err := try("000000"); !errors.Is(err, app.ErrInvalidTwoFactorCode) {
			t.Fatalf("wrong code %d: %v", i, err)
		}
	}
	if err := try("000000"); !errors.Is(err, app.ErrTwoFactorLocked) {
		t.Fatalf("the last wrong code locks: %v", err)
	}
	if err := try(e.code(secret)); !errors.Is(err, app.ErrTwoFactorLocked) {
		t.Errorf("right code while locked: %v", err)
	}
	if u, _ := e.w.Users().FindByID(ctx, "u1"); u.TwoFactorEnabled() {
		t.Fatal("enabled while locked")
	}
	e.clk.Advance(domain.TwoFactorLockout)
	if err := try(e.code(secret)); err != nil {
		t.Errorf("after the lockout: %v", err)
	}
}

func TestReviewerAndAdminReachOnlyTheirAccountUntil2FA(t *testing.T) {
	e := newEnv()
	ctx := context.Background()
	for _, c := range []struct {
		role domain.Role
		want error
	}{{domain.RoleEditor, nil}, {domain.RoleReviewer, app.ErrTwoFactorSetupRequired}, {domain.RoleAdmin, app.ErrTwoFactorSetupRequired}} {
		email := string(c.role) + "@nelisa.org"
		e.user(t, string(c.role), email, "senha-certa", c.role)
		s, err := e.login().Execute(ctx, app.LoginInput{Email: email, Password: "senha-certa"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.authenticate().Execute(ctx, app.AuthenticateInput{AccessToken: s.AccessToken}); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.role, err, c.want)
		}
		if _, err := e.authenticate().Execute(ctx, app.AuthenticateInput{AccessToken: s.AccessToken, ForSelf: true}); err != nil {
			t.Errorf("%s on their own account: %v", c.role, err)
		}
	}
	// Senha temporária vem primeiro: quem a conhece (o Admin) não ativa o
	// 2FA da pessoa.
	u, _ := domain.NewUser("bia", "Bia", "bia@nelisa.org", "hashed:temporaria", domain.RoleReviewer, true, t0)
	u.TwoFactorSecret, _ = (fakes.Box{}).Seal([]byte("12345678901234567890"), []byte("bia"))
	e.w.Put(u)
	s, _ := e.login().Execute(ctx, app.LoginInput{Email: "bia@nelisa.org", Password: "temporaria"})
	if _, err := e.authenticate().Execute(ctx, app.AuthenticateInput{AccessToken: s.AccessToken}); !errors.Is(err, app.ErrPasswordChangeRequired) {
		t.Errorf("temporary password and no 2FA: %v", err)
	}
	bia := as("bia", domain.RoleReviewer)
	if _, err := e.setupTwoFactor().Execute(bia, app.SetupTwoFactorInput{Password: "senha-certa"}); !errors.Is(err, app.ErrPasswordChangeRequired) {
		t.Errorf("setup with a temporary password: %v", err)
	}
	if _, err := e.confirmTwoFactor().Execute(bia, app.ConfirmTwoFactorInput{Code: e.code([]byte("12345678901234567890"))}); !errors.Is(err, app.ErrPasswordChangeRequired) {
		t.Errorf("confirm with a temporary password: %v", err)
	}
}

func TestLoginWithTwoFactor(t *testing.T) {
	e := newEnv()
	secret := e.enrolled(t, "u1", "ana@nelisa.org", "senha-certa", domain.RoleReviewer)
	before := len(e.w.Events())
	challenge := e.challenge(t, "ana@nelisa.org", "senha-certa")
	ev := e.w.Events()
	if len(ev) != before+1 || len(e.w.TokensOf("u1")) != 1 {
		t.Fatal("the password alone opens no session")
	}
	if last := ev[len(ev)-1]; last.Action != app.ActionUserLoginChallenge || last.ActorID != "" || last.TargetID != "u1" {
		t.Errorf("challenge audit = %+v", last)
	}
	e.w.AuditErr = fakes.ErrBoom
	if _, err := e.loginWithResult().Execute(context.Background(), app.LoginInput{Email: "ana@nelisa.org", Password: "senha-certa"}); !errors.Is(err, fakes.ErrBoom) {
		t.Errorf("challenge without audit: %v", err)
	}
	e.w.AuditErr = nil
	if _, err := e.authenticate().Execute(context.Background(), app.AuthenticateInput{AccessToken: challenge, ForSelf: true}); !errors.Is(err, app.ErrUnauthenticated) {
		t.Errorf("challenge as access token: %v", err)
	}

	s, err := e.loginTwoFactor().Execute(context.Background(), app.LoginTwoFactorInput{Challenge: challenge, Code: " " + e.code(secret) + "\n"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.authenticate().Execute(context.Background(), app.AuthenticateInput{AccessToken: s.AccessToken}); err != nil {
		t.Errorf("session after the code: %v", err)
	}
	ev = e.w.Events()
	if last := ev[len(ev)-1]; last.Action != app.ActionUserLogin || last.ActorID != "u1" || !last.InTx {
		t.Errorf("audit = %+v", last)
	}

	// O mesmo código não entra de novo, nem com outro desafio.
	_, err = e.loginTwoFactor().Execute(context.Background(), app.LoginTwoFactorInput{Challenge: e.challenge(t, "ana@nelisa.org", "senha-certa"), Code: e.code(secret)})
	if !errors.Is(err, app.ErrInvalidTwoFactorCode) {
		t.Errorf("replayed code: %v", err)
	}
	ev = e.w.Events()
	if last := ev[len(ev)-1]; last.Action != app.ActionUserLoginFailed || last.ActorID != "" || last.TargetID != "u1" || last.Metadata["reason"] != app.LoginFailedTwoFactorCode {
		t.Errorf("failure audit = %+v", last)
	}
}

// O 2FA ativo vale por si, não pela role: Editor que ativou por opção, ou
// Revisor rebaixado, continua precisando do código.
func TestEditorWithTwoFactorGetsTheChallenge(t *testing.T) {
	e := newEnv()
	e.enrolled(t, "u1", "edu@nelisa.org", "senha-certa", domain.RoleEditor)
	e.challenge(t, "edu@nelisa.org", "senha-certa")
}

func TestTwoFactorLocksAfterTooManyWrongCodes(t *testing.T) {
	e := newEnv()
	secret := e.enrolled(t, "u1", "ana@nelisa.org", "senha-certa", domain.RoleAdmin)
	challenge := e.challenge(t, "ana@nelisa.org", "senha-certa")
	try := func(code string) error {
		_, err := e.loginTwoFactor().Execute(context.Background(), app.LoginTwoFactorInput{Challenge: challenge, Code: code})
		return err
	}
	wrong := func() {
		t.Helper()
		for i := 1; i < domain.MaxTwoFactorFailures; i++ {
			if err := try("000000"); !errors.Is(err, app.ErrInvalidTwoFactorCode) {
				t.Fatalf("wrong code %d: %v", i, err)
			}
		}
	}
	// Um código aceito no meio zera a conta dos errados.
	wrong()
	if err := try(e.code(secret)); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(domain.TOTPPeriod)
	challenge = e.challenge(t, "ana@nelisa.org", "senha-certa")
	wrong()
	if err := try("000000"); !errors.Is(err, app.ErrTwoFactorLocked) {
		t.Fatalf("the last wrong code locks: %v", err)
	}
	if err := try(e.code(secret)); !errors.Is(err, app.ErrTwoFactorLocked) {
		t.Errorf("right code while locked: %v", err)
	}
	ev := e.w.Events()
	if last := ev[len(ev)-1]; last.Metadata["reason"] != app.LoginFailedTwoFactorLocked {
		t.Errorf("locked attempt audit = %+v", last)
	}
	e.clk.Advance(domain.TwoFactorLockout)
	challenge = e.challenge(t, "ana@nelisa.org", "senha-certa")
	if err := try(e.code(secret)); err != nil {
		t.Errorf("after the lockout: %v", err)
	}
}

func TestTwoFactorChallengeDiesWithTheAccountState(t *testing.T) {
	cases := map[string]func(e *env){
		"password reset": func(e *env) {
			_ = e.resetPassword().Execute(as("admin", domain.RoleAdmin), app.ResetPasswordInput{UserID: "u1", NewPassword: "nova-temporaria"})
		},
		"2fa reset": func(e *env) {
			_ = e.resetTwoFactor().Execute(as("admin", domain.RoleAdmin), app.ResetTwoFactorInput{UserID: "u1"})
		},
		"deactivated": func(e *env) {
			_, _ = e.deactivateUser().Execute(as("admin", domain.RoleAdmin), app.SetUserActiveInput{UserID: "u1"})
		},
		"expired":   func(e *env) { e.clk.Advance(6 * time.Minute) },
		"forged":    nil,
		"an access": nil,
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv()
			e.user(t, "admin", "admin@nelisa.org", "senha-certa", domain.RoleAdmin)
			secret := e.enrolled(t, "u1", "ana@nelisa.org", "senha-certa", domain.RoleReviewer)
			challenge := e.challenge(t, "ana@nelisa.org", "senha-certa")
			switch name {
			case "forged":
				challenge += "x"
			case "an access":
				challenge, _, _ = e.access.Issue("u1", "reviewer")
			default:
				e.clk.Advance(time.Millisecond)
				change(e)
			}
			_, err := e.loginTwoFactor().Execute(context.Background(), app.LoginTwoFactorInput{Challenge: challenge, Code: e.code(secret)})
			if !errors.Is(err, app.ErrInvalidTwoFactorChallenge) {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestLoginTwoFactorRollsBackWhenAuditFails(t *testing.T) {
	e := newEnv()
	secret := e.enrolled(t, "u1", "ana@nelisa.org", "senha-certa", domain.RoleReviewer)
	challenge := e.challenge(t, "ana@nelisa.org", "senha-certa")
	e.w.AuditErr = fakes.ErrBoom
	if _, err := e.loginTwoFactor().Execute(context.Background(), app.LoginTwoFactorInput{Challenge: challenge, Code: e.code(secret)}); !errors.Is(err, fakes.ErrBoom) {
		t.Fatalf("err = %v", err)
	}
	if len(e.w.TokensOf("u1")) != 1 {
		t.Error("a session opened without the audit")
	}
	e.w.AuditErr = nil
	if _, err := e.loginTwoFactor().Execute(context.Background(), app.LoginTwoFactorInput{Challenge: challenge, Code: e.code(secret)}); err != nil {
		t.Errorf("the code was not spent by the failed attempt: %v", err)
	}
}

func TestResetTwoFactor(t *testing.T) {
	e := newEnv()
	e.user(t, "admin", "admin@nelisa.org", "senha-certa", domain.RoleAdmin)
	e.enrolled(t, "u1", "ana@nelisa.org", "senha-certa", domain.RoleReviewer)
	for _, role := range []domain.Role{domain.RoleEditor, domain.RoleReviewer} {
		if err := e.resetTwoFactor().Execute(as("u1", role), app.ResetTwoFactorInput{UserID: "u1"}); !errors.Is(err, app.ErrForbidden) {
			t.Errorf("%s resets 2FA: %v", role, err)
		}
	}
	if err := e.resetTwoFactor().Execute(as("admin", domain.RoleAdmin), app.ResetTwoFactorInput{UserID: "admin"}); !errors.Is(err, domain.ErrCannotResetOwnTwoFactor) {
		t.Errorf("admin resets own 2FA: %v", err)
	}
	if err := e.resetTwoFactor().Execute(as("admin", domain.RoleAdmin), app.ResetTwoFactorInput{UserID: "nobody"}); !errors.Is(err, domain.ErrUserNotFound) {
		t.Errorf("unknown user: %v", err)
	}
	if err := e.resetTwoFactor().Execute(as("admin", domain.RoleAdmin), app.ResetTwoFactorInput{UserID: "u1"}); err != nil {
		t.Fatal(err)
	}
	u, _ := e.w.Users().FindByID(context.Background(), "u1")
	if u.TwoFactorEnabled() || u.TwoFactorSecret != nil || !u.NeedsTwoFactorSetup() || len(e.w.TokensOf("u1")) != 0 {
		t.Fatalf("after reset: %+v", u)
	}
	ev := e.w.Events()
	if last := ev[len(ev)-1]; last.Action != app.ActionUserTwoFactorReset || last.ActorID != "admin" || last.TargetID != "u1" || !last.InTx {
		t.Errorf("audit = %+v", last)
	}

	e.enrolled(t, "u2", "bia@nelisa.org", "senha-certa", domain.RoleAdmin)
	if err := e.resetTwoFactor().ExecuteOnServer(context.Background(), "BIA@nelisa.org"); err != nil {
		t.Fatal(err)
	}
	ev = e.w.Events()
	if last := ev[len(ev)-1]; last.Action != app.ActionUserTwoFactorReset || last.ActorID != "" || last.TargetID != "u2" || last.Metadata["via"] != "server" || !last.InTx {
		t.Errorf("server reset audit = %+v", last)
	}
	if err := e.resetTwoFactor().ExecuteOnServer(context.Background(), "ninguem@nelisa.org"); !errors.Is(err, domain.ErrUserNotFound) {
		t.Errorf("unknown email: %v", err)
	}

	e.enrolled(t, "u3", "cris@nelisa.org", "senha-certa", domain.RoleReviewer)
	e.w.AuditErr = fakes.ErrBoom
	if err := e.resetTwoFactor().Execute(as("admin", domain.RoleAdmin), app.ResetTwoFactorInput{UserID: "u3"}); !errors.Is(err, fakes.ErrBoom) {
		t.Fatalf("err = %v", err)
	}
	if u, _ := e.w.Users().FindByID(context.Background(), "u3"); !u.TwoFactorEnabled() {
		t.Error("reset without audit")
	}
}
