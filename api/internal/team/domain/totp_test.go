package domain

import (
	"errors"
	"testing"
	"time"
)

// Vetores do apêndice B da RFC 6238 (SHA-1), nos 6 últimos dígitos.
func TestTOTPCodeRFC6238(t *testing.T) {
	secret := []byte("12345678901234567890")
	for unix, want := range map[int64]string{
		59: "287082", 1111111109: "081804", 1111111111: "050471",
		1234567890: "005924", 2000000000: "279037", 20000000000: "353130",
	} {
		if got := TOTPCode(secret, TOTPStep(time.Unix(unix, 0))); got != want {
			t.Errorf("T=%d: %s, want %s", unix, got, want)
		}
	}
}

func TestMatchTOTPAcceptsOneStepOfSkew(t *testing.T) {
	secret := []byte("12345678901234567890")
	now := time.Unix(1111111111, 0)
	cur := TOTPStep(now)
	for _, step := range []int64{cur - 1, cur, cur + 1} {
		got, ok := MatchTOTP(secret, TOTPCode(secret, step), now)
		if !ok || got != step {
			t.Errorf("step %d: got %d, %v", step, got, ok)
		}
	}
	for _, code := range []string{TOTPCode(secret, cur-2), TOTPCode(secret, cur+2), "", "12345", "1234567", TOTPCode([]byte("outra-chave-qualquer"), cur)} {
		if _, ok := MatchTOTP(secret, code, now); ok {
			t.Errorf("%q should not match", code)
		}
	}
}

func TestTwoFactorRequiredOnlyForReviewerAndAdmin(t *testing.T) {
	if RequiresTwoFactor(RoleEditor) || !RequiresTwoFactor(RoleReviewer) || !RequiresTwoFactor(RoleAdmin) {
		t.Fatal("2FA is for reviewer and admin")
	}
	u, _ := NewUser("id", "Ana", "a@b.org", "h", RoleReviewer, false, t0)
	if !u.NeedsTwoFactorSetup() {
		t.Error("reviewer without 2FA needs setup")
	}
	u.Role = RoleEditor
	if u.NeedsTwoFactorSetup() {
		t.Error("editor never needs setup")
	}
}

func TestTwoFactorLockoutDoublesUpToADay(t *testing.T) {
	for failures, want := range map[int]time.Duration{
		0: 0, 4: 0, 5: TwoFactorLockout, 6: 0, 10: 2 * TwoFactorLockout, 15: 4 * TwoFactorLockout,
		50: MaxTwoFactorLockout, 5000: MaxTwoFactorLockout,
	} {
		if got := TwoFactorLockoutAfter(failures); got != want {
			t.Errorf("%d failures: %v, want %v", failures, got, want)
		}
	}
}

func TestTwoFactorLifecycle(t *testing.T) {
	u, _ := NewUser("id", "Ana", "a@b.org", "h", RoleAdmin, false, t0)
	if err := u.StartTwoFactorSetup([]byte("selada-1")); err != nil {
		t.Fatal(err)
	}
	if u.TwoFactorEnabled() || !u.NeedsTwoFactorSetup() {
		t.Fatal("a pending setup is not 2FA yet")
	}
	_ = u.StartTwoFactorSetup([]byte("selada-2"))
	if string(u.TwoFactorSecret) != "selada-2" {
		t.Error("restarting a pending setup replaces the secret")
	}

	u.TwoFactorFailures = 3
	at := t0.Add(time.Hour)
	u.EnableTwoFactor(42, at)
	if !u.TwoFactorEnabled() || u.NeedsTwoFactorSetup() || u.TwoFactorLastStep != 42 || u.TwoFactorFailures != 0 {
		t.Fatalf("enable: %+v", u)
	}
	if u.SessionValid(at.Add(-time.Millisecond)) || !u.SessionValid(at) {
		t.Error("enabling 2FA ends the password-only sessions")
	}
	if err := u.StartTwoFactorSetup([]byte("x")); !errors.Is(err, ErrTwoFactorAlreadyEnabled) {
		t.Errorf("setup over an active 2FA: %v", err)
	}

	until := at.Add(TwoFactorLockout)
	u.TwoFactorLockedUntil = &until
	if !u.TwoFactorLocked(at) || u.TwoFactorLocked(until) {
		t.Error("locked until, not including, TwoFactorLockedUntil")
	}

	reset := at.Add(time.Hour)
	u.ResetTwoFactor(reset)
	if u.TwoFactorEnabled() || u.TwoFactorSecret != nil || u.TwoFactorLastStep != 0 || u.TwoFactorLockedUntil != nil || u.TwoFactorLocked(reset) {
		t.Fatalf("reset: %+v", u)
	}
	if u.SessionValid(reset.Add(-time.Millisecond)) {
		t.Error("reset ends the sessions")
	}
}
