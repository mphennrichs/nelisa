package app

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/mphennrichs/nelisa/api/internal/team/domain"
)

type LoginInput struct {
	Email    string
	Password string
}

// LoginResult é a sessão ou, se a pessoa tem 2FA, o desafio a ser trocado
// pelo código em LoginTwoFactor.
type LoginResult struct {
	Session            Session
	Challenge          string
	ChallengeExpiresAt time.Time
}

// Login troca e-mail e senha por uma sessão. Todo login vai para a
// Auditoria (#13): o que deu certo, junto com a sessão; o que falhou, com o
// motivo e sem ator. Nem o e-mail digitado nem o IP são gravados: um e-mail
// sem conta vira um evento sem alvo identificável, e gravá-lo mesmo assim
// mantém o tempo de resposta igual ao de uma conta que existe. Com 2FA, a
// senha certa só rende o desafio (user.login_challenge); o login vai para a
// Auditoria no código.
type Login struct {
	users      UserRepo
	hasher     PasswordHasher
	sessions   *Sessions
	challenges ChallengeTokens
	tx         TxRunner
	audit      AuditRecorder

	dummyOnce sync.Once
	dummy     string
}

func NewLogin(users UserRepo, hasher PasswordHasher, sessions *Sessions, challenges ChallengeTokens, tx TxRunner, audit AuditRecorder) *Login {
	return &Login{users: users, hasher: hasher, sessions: sessions, challenges: challenges, tx: tx, audit: audit}
}

// Motivos de falha de login gravados na Auditoria.
const (
	LoginFailedUnknownEmail    = "unknown_email"
	LoginFailedInvalidPassword = "invalid_password"
	LoginFailedDeactivated     = "deactivated"
	LoginFailedTwoFactorCode   = "invalid_two_factor_code"
	LoginFailedTwoFactorLocked = "two_factor_locked"
)

// loginFailed grava a falha e devolve errOut, ou o erro da Auditoria: sem o
// registro, a resposta não sai.
func loginFailed(ctx context.Context, audit AuditRecorder, targetType, targetID, reason string, errOut error) error {
	err := audit.Record(ctx, AuditEvent{
		Action: ActionUserLoginFailed, TargetType: targetType, TargetID: targetID,
		Metadata: map[string]any{"reason": reason},
	})
	if err != nil {
		return fmt.Errorf("auditando falha de login: %w", err)
	}
	return errOut
}

// dummyHash é conferido quando o e-mail não existe, para que a resposta
// demore o mesmo que uma senha errada e o tempo não revele quem tem conta.
func (uc *Login) dummyHash() string {
	uc.dummyOnce.Do(func() { uc.dummy, _ = uc.hasher.Hash("nelisa-usuario-inexistente") })
	return uc.dummy
}

func (uc *Login) Execute(ctx context.Context, in LoginInput) (LoginResult, error) {
	user, err := uc.users.FindByEmail(ctx, in.Email)
	if errors.Is(err, domain.ErrUserNotFound) {
		uc.hasher.Verify(in.Password, uc.dummyHash())
		return LoginResult{}, loginFailed(ctx, uc.audit, targetLogin, LoginFailedUnknownEmail, LoginFailedUnknownEmail, ErrInvalidCredentials)
	}
	if err != nil {
		return LoginResult{}, fmt.Errorf("buscando usuário: %w", err)
	}
	if !uc.hasher.Verify(in.Password, user.PasswordHash) {
		return LoginResult{}, loginFailed(ctx, uc.audit, targetUser, user.ID, LoginFailedInvalidPassword, ErrInvalidCredentials)
	}
	if !user.Active() {
		return LoginResult{}, loginFailed(ctx, uc.audit, targetUser, user.ID, LoginFailedDeactivated, ErrAccountDeactivated)
	}
	if user.TwoFactorEnabled() {
		c, exp, err := uc.challenges.IssueChallenge(user.ID)
		if err != nil {
			return LoginResult{}, fmt.Errorf("assinando desafio do 2FA: %w", err)
		}
		// Quem testa senhas vazadas acerta a senha sem nunca mandar código:
		// isso também fica na Auditoria.
		if err := uc.audit.Record(ctx, AuditEvent{Action: ActionUserLoginChallenge, TargetType: targetUser, TargetID: user.ID}); err != nil {
			return LoginResult{}, fmt.Errorf("auditando desafio do 2FA: %w", err)
		}
		return LoginResult{Challenge: c, ChallengeExpiresAt: exp}, nil
	}
	s, err := openLoggedSession(ctx, uc.tx, uc.sessions, uc.audit, user)
	return LoginResult{Session: s}, err
}

// openLoggedSession abre a sessão e grava o login na mesma transação.
func openLoggedSession(ctx context.Context, tx TxRunner, sessions *Sessions, audit AuditRecorder, user domain.User) (Session, error) {
	var s Session
	err := tx.WithinTx(ctx, func(ctx context.Context) error {
		var err error
		if s, err = sessions.open(ctx, user); err != nil {
			return err
		}
		return audit.Record(ctx, AuditEvent{
			ActorID: user.ID, Action: ActionUserLogin, TargetType: targetUser, TargetID: user.ID,
		})
	})
	if err != nil {
		return Session{}, err
	}
	return s, nil
}
