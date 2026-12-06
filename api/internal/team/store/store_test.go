package store_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mphennrichs/nelisa/api/internal/platform/auth"
	"github.com/mphennrichs/nelisa/api/internal/platform/clock"
	"github.com/mphennrichs/nelisa/api/internal/platform/db"
	"github.com/mphennrichs/nelisa/api/internal/platform/testdb"
	"github.com/mphennrichs/nelisa/api/internal/team/app"
	"github.com/mphennrichs/nelisa/api/internal/team/app/fakes"
	"github.com/mphennrichs/nelisa/api/internal/team/domain"
	"github.com/mphennrichs/nelisa/api/internal/team/store"
)

var t0 = time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)

const (
	id1 = "00000000-0000-4000-8000-000000000001"
	id2 = "00000000-0000-4000-8000-000000000002"
	id3 = "00000000-0000-4000-8000-000000000003"
)

func mkUser(t *testing.T, users *store.Users, id, email string, role domain.Role) domain.User {
	t.Helper()
	u, err := domain.NewUser(id, "Pessoa", email, "hash-"+id, role, true, t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := users.Create(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestUsersCreateAndFind(t *testing.T) {
	pool, _ := testdb.New(t)
	users := store.NewUsers(pool)
	ctx := context.Background()
	u := mkUser(t, users, id1, "Ana@Nelisa.org", domain.RoleReviewer)

	got, err := users.FindByEmail(ctx, "ana@NELISA.org")
	if err != nil {
		t.Fatalf("email lookup is case-insensitive: %v", err)
	}
	if got.ID != u.ID || got.Name != u.Name || got.Role != domain.RoleReviewer || !got.MustChangePassword || !got.CreatedAt.Equal(t0) || got.SessionsValidAfter != nil {
		t.Errorf("got %+v", got)
	}
	if _, err := users.FindByID(ctx, id1); err != nil {
		t.Error(err)
	}

	dup, _ := domain.NewUser(id2, "Outra", "ANA@nelisa.org", "h", domain.RoleEditor, false, t0)
	if err := users.Create(ctx, dup); !errors.Is(err, domain.ErrEmailTaken) {
		t.Errorf("duplicate email: %v", err)
	}
	for _, id := range []string{id3, "nao-e-uuid"} {
		if _, err := users.FindByID(ctx, id); !errors.Is(err, domain.ErrUserNotFound) {
			t.Errorf("FindByID(%q): %v", id, err)
		}
	}
	if _, err := users.FindByEmail(ctx, "ninguem@nelisa.org"); !errors.Is(err, domain.ErrUserNotFound) {
		t.Errorf("unknown email: %v", err)
	}
}

func TestUsersCountListRoleDeactivate(t *testing.T) {
	pool, _ := testdb.New(t)
	users := store.NewUsers(pool)
	tokens := store.NewRefreshTokens(pool)
	ctx := context.Background()
	mkUser(t, users, id1, "a@nelisa.org", domain.RoleAdmin)
	mkUser(t, users, id2, "b@nelisa.org", domain.RoleEditor)

	if n, _ := users.Count(ctx); n != 2 {
		t.Errorf("count = %d", n)
	}
	if n, _ := users.CountAdmins(ctx); n != 1 {
		t.Errorf("admins = %d", n)
	}
	list, err := users.List(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %v, %v", list, err)
	}

	u, err := users.UpdateRole(ctx, id2, domain.RoleAdmin)
	if err != nil || u.Role != domain.RoleAdmin {
		t.Fatalf("update role: %+v, %v", u, err)
	}
	if _, err := users.UpdateRole(ctx, id3, domain.RoleAdmin); !errors.Is(err, domain.ErrUserNotFound) {
		t.Errorf("update unknown: %v", err)
	}

	if err := tokens.Create(ctx, domain.NewRefreshToken(id3, id2, "hash-b", t0)); err != nil {
		t.Fatal(err)
	}
	if n, _ := users.CountAdmins(ctx); n != 2 {
		t.Errorf("admins = %d", n)
	}
	u.Deactivate(t0.Add(time.Hour))
	if err := users.UpdateDeactivation(ctx, u); err != nil {
		t.Fatal(err)
	}
	got, err := users.FindByID(ctx, id2)
	if err != nil || got.Active() || !got.DeactivatedAt.Equal(*u.DeactivatedAt) || !got.SessionsValidAfter.Equal(*u.SessionsValidAfter) {
		t.Fatalf("deactivated = %+v, %v", got, err)
	}
	if n, _ := users.CountAdmins(ctx); n != 1 {
		t.Errorf("a deactivated admin must not count: %d", n)
	}
	got.Reactivate()
	if err := users.UpdateDeactivation(ctx, got); err != nil {
		t.Fatal(err)
	}
	if got, _ := users.FindByID(ctx, id2); !got.Active() {
		t.Error("reactivate not saved")
	}
	if err := users.UpdateDeactivation(ctx, domain.User{ID: id3}); !errors.Is(err, domain.ErrUserNotFound) {
		t.Errorf("unknown: %v", err)
	}
}

func TestUsersUpdatePasswordGuardsConcurrentChange(t *testing.T) {
	pool, _ := testdb.New(t)
	users := store.NewUsers(pool)
	ctx := context.Background()
	u := mkUser(t, users, id1, "a@nelisa.org", domain.RoleEditor)
	prev := u.PasswordHash

	u.ChangePassword("novo-hash", t0.Add(1500*time.Microsecond))
	if err := users.UpdatePassword(ctx, u, prev); err != nil {
		t.Fatal(err)
	}
	got, _ := users.FindByID(ctx, id1)
	if got.PasswordHash != "novo-hash" || got.MustChangePassword || got.SessionsValidAfter == nil || !got.SessionsValidAfter.Equal(t0.Add(time.Millisecond)) {
		t.Errorf("got %+v", got)
	}
	// a writer that read the old hash loses
	u.ResetPassword("outro-hash", t0)
	if err := users.UpdatePassword(ctx, u, prev); !errors.Is(err, domain.ErrCredentialsChanged) {
		t.Errorf("stale write: %v", err)
	}
	if err := users.UpdatePassword(ctx, u, "novo-hash"); err != nil {
		t.Fatal(err)
	}
	if got, _ := users.FindByID(ctx, id1); got.PasswordHash != "outro-hash" || !got.MustChangePassword {
		t.Errorf("reset must mark the password as temporary: %+v", got)
	}
	u.ID = id2
	if err := users.UpdatePassword(ctx, u, prev); !errors.Is(err, domain.ErrUserNotFound) {
		t.Errorf("unknown user: %v", err)
	}
}

func TestUsersTwoFactor(t *testing.T) {
	pool, _ := testdb.New(t)
	users := store.NewUsers(pool)
	ctx := context.Background()
	u := mkUser(t, users, id1, "a@nelisa.org", domain.RoleReviewer)

	_ = u.StartTwoFactorSetup([]byte("chave-velha"))
	if err := users.StartTwoFactorSetup(ctx, u); err != nil {
		t.Fatal(err)
	}
	if err := users.AcceptTwoFactorCode(ctx, u, 10, t0, t0); !errors.Is(err, domain.ErrTwoFactorCodeStale) {
		t.Errorf("a pending setup accepts no login code: %v", err)
	}
	// Uma troca de senha posterior à leitura não é desfeita pela ativação.
	later := t0.Add(time.Minute)
	reset := u
	reset.ResetPassword("outro-hash", later)
	reset.MustChangePassword = false
	if err := users.UpdatePassword(ctx, reset, u.PasswordHash); err != nil {
		t.Fatal(err)
	}
	stale := u
	stale.EnableTwoFactor(10, t0)
	_ = u.StartTwoFactorSetup([]byte("chave-selada"))
	if err := users.StartTwoFactorSetup(ctx, u); err != nil {
		t.Fatal(err)
	}
	if err := users.EnableTwoFactor(ctx, stale); !errors.Is(err, domain.ErrTwoFactorSetupChanged) {
		t.Errorf("enabling a replaced key: %v", err)
	}
	// Códigos errados em paralelo bloquearam depois da leitura.
	for i := 0; i < domain.MaxTwoFactorFailures; i++ {
		if _, err := users.RejectTwoFactorCode(ctx, id1, t0); err != nil {
			t.Fatal(err)
		}
	}
	locked := u
	locked.EnableTwoFactor(10, t0)
	if err := users.EnableTwoFactor(ctx, locked); !errors.Is(err, domain.ErrTwoFactorSetupChanged) {
		t.Errorf("enabling while locked: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE team.users SET two_factor_locked_until = NULL WHERE id = $1`, id1); err != nil {
		t.Fatal(err)
	}
	u.EnableTwoFactor(10, t0)
	if err := users.EnableTwoFactor(ctx, u); err != nil {
		t.Fatal(err)
	}
	got, _ := users.FindByID(ctx, id1)
	if string(got.TwoFactorSecret) != "chave-selada" || !got.TwoFactorEnabledAt.Equal(t0) || got.TwoFactorLastStep != 10 || !got.SessionsValidAfter.Equal(later) {
		t.Fatalf("enabled = %+v", got)
	}
	if err := users.StartTwoFactorSetup(ctx, u); !errors.Is(err, domain.ErrTwoFactorAlreadyEnabled) {
		t.Errorf("setup over an active 2FA: %v", err)
	}

	// O desafio é de depois do reset de senha (later).
	iat := later
	for _, step := range []int64{10, 9} {
		if err := users.AcceptTwoFactorCode(ctx, u, step, iat, t0); !errors.Is(err, domain.ErrTwoFactorCodeStale) {
			t.Errorf("step %d after 10: %v", step, err)
		}
	}
	otherKey := u
	otherKey.TwoFactorSecret = []byte("chave-velha")
	if err := users.AcceptTwoFactorCode(ctx, otherKey, 11, iat, t0); !errors.Is(err, domain.ErrTwoFactorCodeStale) {
		t.Errorf("code checked against a replaced key: %v", err)
	}
	if err := users.AcceptTwoFactorCode(ctx, u, 11, iat.Add(-time.Millisecond), t0); !errors.Is(err, domain.ErrTwoFactorCodeStale) {
		t.Errorf("challenge from before a session cut: %v", err)
	}
	// Dois logins com o mesmo código ao mesmo tempo: só um passa.
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() { defer wg.Done(); errs[i] = users.AcceptTwoFactorCode(ctx, u, 11, iat, t0) }()
	}
	wg.Wait()
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Errorf("same code twice at once: %v", errs)
	}

	for i := 1; i < domain.MaxTwoFactorFailures; i++ {
		if until, err := users.RejectTwoFactorCode(ctx, id1, t0); err != nil || until != nil {
			t.Fatalf("failure %d: %v, %v", i, until, err)
		}
	}
	until, err := users.RejectTwoFactorCode(ctx, id1, t0)
	if err != nil || until == nil || !until.Equal(t0.Add(domain.TwoFactorLockout)) {
		t.Fatalf("lock: %v, %v", until, err)
	}
	got, _ = users.FindByID(ctx, id1)
	if !got.TwoFactorLocked(t0) || got.TwoFactorFailures != domain.MaxTwoFactorFailures {
		t.Errorf("locked user = %+v", got)
	}
	if err := users.AcceptTwoFactorCode(ctx, u, 12, iat, t0.Add(time.Minute)); !errors.Is(err, domain.ErrTwoFactorCodeStale) {
		t.Errorf("right code while locked: %v", err)
	}
	// Sem acerto no meio, o bloqueio seguinte dobra.
	var next *time.Time
	for range domain.MaxTwoFactorFailures {
		if next, err = users.RejectTwoFactorCode(ctx, id1, *until); err != nil {
			t.Fatal(err)
		}
	}
	if next == nil || !next.Equal(until.Add(2*domain.TwoFactorLockout)) {
		t.Fatalf("second lock until %v", next)
	}
	// Errados seguidos: um acerto no meio zera a conta.
	for range domain.MaxTwoFactorFailures - 1 {
		_, _ = users.RejectTwoFactorCode(ctx, id1, *next)
	}
	if err := users.AcceptTwoFactorCode(ctx, u, 12, iat, *next); err != nil {
		t.Errorf("right code after the lock: %v", err)
	}
	if until, err := users.RejectTwoFactorCode(ctx, id1, *next); err != nil || until != nil {
		t.Errorf("one failure after an accepted code locks: %v, %v", until, err)
	}
	if got, _ := users.FindByID(ctx, id1); got.TwoFactorFailures != 1 || got.TwoFactorLastStep != 12 {
		t.Errorf("an accepted code clears the failures: %+v", got)
	}
	deactivated := got
	deactivated.Deactivate(*next)
	if err := users.UpdateDeactivation(ctx, deactivated); err != nil {
		t.Fatal(err)
	}
	if err := users.AcceptTwoFactorCode(ctx, u, 13, iat, *next); !errors.Is(err, domain.ErrTwoFactorCodeStale) {
		t.Errorf("deactivated account: %v", err)
	}

	got.ResetTwoFactor(t0.Add(time.Hour))
	if err := users.ResetTwoFactor(ctx, got); err != nil {
		t.Fatal(err)
	}
	got, _ = users.FindByID(ctx, id1)
	if got.TwoFactorSecret != nil || got.TwoFactorEnabled() || got.TwoFactorLastStep != 0 || got.TwoFactorFailures != 0 || got.TwoFactorLockedUntil != nil {
		t.Errorf("reset = %+v", got)
	}
	// O reset corta as sessões, mas nunca para trás de um corte mais novo.
	if !got.SessionsValidAfter.Equal(t0.Add(time.Hour)) {
		t.Errorf("sessions_valid_after after reset = %v", got.SessionsValidAfter)
	}
	older := got
	older.ResetTwoFactor(t0)
	if err := users.ResetTwoFactor(ctx, older); err != nil {
		t.Fatal(err)
	}
	if again, _ := users.FindByID(ctx, id1); !again.SessionsValidAfter.Equal(*got.SessionsValidAfter) {
		t.Errorf("an older reset moved the cut back: %v", again.SessionsValidAfter)
	}
	// Ativar corta as sessões abertas só com a senha.
	ed := mkUser(t, users, id3, "c@nelisa.org", domain.RoleAdmin)
	ed.MustChangePassword = false
	if err := users.UpdatePassword(ctx, ed, ed.PasswordHash); err != nil {
		t.Fatal(err)
	}
	_ = ed.StartTwoFactorSetup([]byte("chave"))
	if err := users.StartTwoFactorSetup(ctx, ed); err != nil {
		t.Fatal(err)
	}
	ed.EnableTwoFactor(1, t0.Add(2*time.Hour))
	if err := users.EnableTwoFactor(ctx, ed); err != nil {
		t.Fatal(err)
	}
	if got, _ := users.FindByID(ctx, id3); got.SessionsValidAfter == nil || !got.SessionsValidAfter.Equal(t0.Add(2*time.Hour)) {
		t.Errorf("enable cuts sessions: %v", got.SessionsValidAfter)
	}
	// Um reset de senha entre a leitura e a gravação barra a ativação.
	temp := mkUser(t, users, "00000000-0000-4000-8000-000000000004", "d@nelisa.org", domain.RoleReviewer)
	temp.MustChangePassword = false
	if err := users.UpdatePassword(ctx, temp, temp.PasswordHash); err != nil {
		t.Fatal(err)
	}
	_ = temp.StartTwoFactorSetup([]byte("chave"))
	if err := users.StartTwoFactorSetup(ctx, temp); err != nil {
		t.Fatal(err)
	}
	reset2 := temp
	reset2.ResetPassword("temporaria", t0.Add(time.Minute))
	if err := users.UpdatePassword(ctx, reset2, temp.PasswordHash); err != nil {
		t.Fatal(err)
	}
	temp.EnableTwoFactor(1, t0.Add(2*time.Minute))
	if err := users.EnableTwoFactor(ctx, temp); !errors.Is(err, domain.ErrTwoFactorSetupChanged) {
		t.Errorf("enable after a password reset: %v", err)
	}
	nobody := domain.User{ID: id2, SessionsValidAfter: &t0}
	for name, err := range map[string]error{
		"setup":  users.StartTwoFactorSetup(ctx, nobody),
		"enable": users.EnableTwoFactor(ctx, nobody),
		"reset":  users.ResetTwoFactor(ctx, nobody),
	} {
		if !errors.Is(err, domain.ErrUserNotFound) {
			t.Errorf("%s unknown user: %v", name, err)
		}
	}
	if _, err := users.RejectTwoFactorCode(ctx, id2, t0); !errors.Is(err, domain.ErrUserNotFound) {
		t.Errorf("reject unknown user: %v", err)
	}
}

func TestRefreshTokens(t *testing.T) {
	pool, _ := testdb.New(t)
	users := store.NewUsers(pool)
	tokens := store.NewRefreshTokens(pool)
	ctx := context.Background()
	mkUser(t, users, id1, "a@nelisa.org", domain.RoleEditor)

	tok := domain.NewRefreshToken(id2, id1, "hash-1", t0)
	if err := tokens.Create(ctx, tok); err != nil {
		t.Fatal(err)
	}
	got, err := tokens.FindByHash(ctx, "hash-1")
	if err != nil || got.ID != id2 || got.UserID != id1 || !got.ExpiresAt.Equal(tok.ExpiresAt) || got.RevokedAt != nil {
		t.Fatalf("got %+v, %v", got, err)
	}

	if err := tokens.Revoke(ctx, id2, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := tokens.Revoke(ctx, id2, t0.Add(2*time.Minute)); !errors.Is(err, domain.ErrRefreshTokenReused) {
		t.Errorf("second revoke: %v", err)
	}
	got, _ = tokens.FindByHash(ctx, "hash-1")
	if got.RevokedAt == nil || !got.RevokedAt.Equal(t0.Add(time.Minute)) {
		t.Errorf("revoked_at = %v", got.RevokedAt)
	}
	if err := tokens.Delete(ctx, id2); err != nil {
		t.Fatal(err)
	}
	if err := tokens.Revoke(ctx, id2, t0); !errors.Is(err, domain.ErrRefreshTokenInvalid) {
		t.Errorf("revoke deleted: %v", err)
	}

	_ = tokens.Create(ctx, domain.NewRefreshToken(id2, id1, "hash-2", t0))
	_ = tokens.Create(ctx, domain.NewRefreshToken(id3, id1, "hash-3", t0))
	if err := tokens.DeleteAllForUser(ctx, id1); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"hash-2", "hash-3"} {
		if _, err := tokens.FindByHash(ctx, h); !errors.Is(err, domain.ErrRefreshTokenInvalid) {
			t.Errorf("%s survived: %v", h, err)
		}
	}
}

// nopAudit aceita tudo: aqui o que se testa é a trava no banco real.
type nopAudit struct{}

func (nopAudit) Record(context.Context, app.AuditEvent) error { return nil }

func TestConcurrentBootstrapCreatesOneAdmin(t *testing.T) {
	pool, _ := testdb.New(t)
	users := store.NewUsers(pool)
	tokens := store.NewRefreshTokens(pool)
	clk := &clock.Fixed{T: t0}
	sessions := app.NewSessions(auth.NewTokens(strings.Repeat("s", 32), clk), tokens, clk)
	uc := app.NewBootstrap(users, fakes.Hasher{}, sessions, db.NewTxRunner(pool), nopAudit{}, clk, "segredo-de-bootstrap")

	const n = 5
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = uc.Execute(context.Background(), app.BootstrapInput{
				Token: "segredo-de-bootstrap", Name: "Ana", Email: "ana" + string(rune('a'+i)) + "@nelisa.org", Password: "senha-forte",
			})
		}()
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, app.ErrAlreadyBootstrapped):
			t.Errorf("unexpected error: %v", err)
		}
	}
	if count, _ := users.Count(context.Background()); ok != 1 || count != 1 {
		t.Fatalf("successes = %d, users = %d; want exactly one admin", ok, count)
	}
}
