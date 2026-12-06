package app

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/mphennrichs/nelisa/api/internal/platform/clock"
	"github.com/mphennrichs/nelisa/api/internal/team/domain"
)

// totpIssuer é o nome que o app autenticador mostra ao lado do código.
const totpIssuer = "Nelisa"

type LoginTwoFactorInput struct {
	Challenge string
	Code      string
}

// LoginTwoFactor troca o desafio do Login e o código do app autenticador
// pela sessão. Os códigos errados contam por pessoa e bloqueiam pelo
// TwoFactorLockoutAfter, venham de onde vierem.
type LoginTwoFactor struct {
	users      UserRepo
	challenges ChallengeTokens
	box        SecretBox
	sessions   *Sessions
	tx         TxRunner
	audit      AuditRecorder
	clock      clock.Clock
}

func NewLoginTwoFactor(users UserRepo, challenges ChallengeTokens, box SecretBox, sessions *Sessions, tx TxRunner, audit AuditRecorder, clk clock.Clock) *LoginTwoFactor {
	return &LoginTwoFactor{users: users, challenges: challenges, box: box, sessions: sessions, tx: tx, audit: audit, clock: clk}
}

func (uc *LoginTwoFactor) Execute(ctx context.Context, in LoginTwoFactorInput) (Session, error) {
	claims, err := uc.challenges.VerifyChallenge(in.Challenge)
	if err != nil {
		return Session{}, ErrInvalidTwoFactorChallenge
	}
	user, err := uc.users.FindByID(ctx, claims.UserID)
	if errors.Is(err, domain.ErrUserNotFound) {
		return Session{}, ErrInvalidTwoFactorChallenge
	}
	if err != nil {
		return Session{}, fmt.Errorf("buscando usuário: %w", err)
	}
	// SessionValid cobre senha trocada, reset e desativação depois da senha.
	if !user.SessionValid(claims.IssuedAt) || !user.TwoFactorEnabled() {
		return Session{}, ErrInvalidTwoFactorChallenge
	}
	now := uc.clock.Now()
	if user.TwoFactorLocked(now) {
		return Session{}, loginFailed(ctx, uc.audit, targetUser, user.ID, LoginFailedTwoFactorLocked, ErrTwoFactorLocked)
	}
	secret, err := uc.box.Open(user.TwoFactorSecret, []byte(user.ID))
	if err != nil {
		return Session{}, fmt.Errorf("abrindo chave do 2FA: %w", err)
	}
	if step, ok := domain.MatchTOTP(secret, strings.TrimSpace(in.Code), now); ok {
		var s Session
		err := uc.tx.WithinTx(ctx, func(ctx context.Context) error {
			if err := uc.users.AcceptTwoFactorCode(ctx, user, step, claims.IssuedAt, now); err != nil {
				return err
			}
			var err error
			s, err = openLoggedSession(ctx, uc.tx, uc.sessions, uc.audit, user)
			return err
		})
		if !errors.Is(err, domain.ErrTwoFactorCodeStale) {
			return s, err
		}
	}
	return Session{}, uc.reject(ctx, user.ID, now)
}

// reject conta o código errado e grava a falha juntos.
func (uc *LoginTwoFactor) reject(ctx context.Context, userID string, now time.Time) error {
	errOut := ErrInvalidTwoFactorCode
	err := uc.tx.WithinTx(ctx, func(ctx context.Context) error {
		until, err := uc.users.RejectTwoFactorCode(ctx, userID, now)
		if err != nil {
			return err
		}
		if until != nil {
			errOut = ErrTwoFactorLocked
		}
		return loginFailed(ctx, uc.audit, targetUser, userID, LoginFailedTwoFactorCode, nil)
	})
	if err != nil {
		return err
	}
	return errOut
}

// TwoFactorSetup é o que o app autenticador precisa: a chave em base32 e a
// URI otpauth, que vira o QR code.
type TwoFactorSetup struct {
	Secret string
	URI    string
}

type SetupTwoFactorInput struct {
	Password string
}

// SetupTwoFactor começa a ativação do 2FA da própria pessoa: gera e guarda
// a chave, que só passa a valer com ConfirmTwoFactor. Trocar de celular com
// o 2FA ativo é reset pelo Admin. Pede a senha atual: um token de acesso
// roubado não amarra a conta ao celular de quem o roubou.
type SetupTwoFactor struct {
	users  UserRepo
	hasher PasswordHasher
	box    SecretBox
}

func NewSetupTwoFactor(users UserRepo, hasher PasswordHasher, box SecretBox) *SetupTwoFactor {
	return &SetupTwoFactor{users: users, hasher: hasher, box: box}
}

func (uc *SetupTwoFactor) Execute(ctx context.Context, in SetupTwoFactorInput) (TwoFactorSetup, error) {
	user, err := selfUser(ctx, uc.users)
	if err != nil {
		return TwoFactorSetup{}, err
	}
	// A senha temporária, que o Admin conhece, não basta para ativar; um
	// Admin que reseta senha e 2FA de alguém e entra no lugar dele só é pego
	// pela Auditoria.
	if user.MustChangePassword {
		return TwoFactorSetup{}, ErrPasswordChangeRequired
	}
	if !uc.hasher.Verify(in.Password, user.PasswordHash) {
		return TwoFactorSetup{}, ErrInvalidCredentials
	}
	secret := make([]byte, domain.TOTPSecretBytes)
	if _, err := rand.Read(secret); err != nil {
		return TwoFactorSetup{}, fmt.Errorf("gerando chave do 2FA: %w", err)
	}
	sealed, err := uc.box.Seal(secret, []byte(user.ID))
	if err != nil {
		return TwoFactorSetup{}, fmt.Errorf("cifrando chave do 2FA: %w", err)
	}
	if err := user.StartTwoFactorSetup(sealed); err != nil {
		return TwoFactorSetup{}, err
	}
	if err := uc.users.StartTwoFactorSetup(ctx, user); err != nil {
		return TwoFactorSetup{}, err
	}
	encoded := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret)
	q := url.Values{
		"secret": {encoded}, "issuer": {totpIssuer}, "algorithm": {"SHA1"},
		"digits": {fmt.Sprint(domain.TOTPDigits)}, "period": {fmt.Sprint(int(domain.TOTPPeriod.Seconds()))},
	}
	uri := url.URL{Scheme: "otpauth", Host: "totp", Path: "/" + totpIssuer + ":" + user.Email, RawQuery: q.Encode()}
	return TwoFactorSetup{Secret: encoded, URI: uri.String()}, nil
}

type ConfirmTwoFactorInput struct {
	Code string
}

// ConfirmTwoFactor conclui a ativação com o primeiro código do app. As
// sessões abertas só com a senha acabam; quem confirmou recebe uma nova.
type ConfirmTwoFactor struct {
	users    UserRepo
	tokens   RefreshTokenRepo
	box      SecretBox
	sessions *Sessions
	tx       TxRunner
	audit    AuditRecorder
	clock    clock.Clock
}

func NewConfirmTwoFactor(users UserRepo, tokens RefreshTokenRepo, box SecretBox, sessions *Sessions, tx TxRunner, audit AuditRecorder, clk clock.Clock) *ConfirmTwoFactor {
	return &ConfirmTwoFactor{users: users, tokens: tokens, box: box, sessions: sessions, tx: tx, audit: audit, clock: clk}
}

func (uc *ConfirmTwoFactor) Execute(ctx context.Context, in ConfirmTwoFactorInput) (Session, error) {
	user, err := selfUser(ctx, uc.users)
	if err != nil {
		return Session{}, err
	}
	if user.MustChangePassword {
		return Session{}, ErrPasswordChangeRequired
	}
	if user.TwoFactorEnabled() {
		return Session{}, domain.ErrTwoFactorAlreadyEnabled
	}
	if user.TwoFactorSecret == nil {
		return Session{}, ErrTwoFactorNotStarted
	}
	now := uc.clock.Now()
	if user.TwoFactorLocked(now) {
		return Session{}, ErrTwoFactorLocked
	}
	secret, err := uc.box.Open(user.TwoFactorSecret, []byte(user.ID))
	if err != nil {
		return Session{}, fmt.Errorf("abrindo chave do 2FA: %w", err)
	}
	step, ok := domain.MatchTOTP(secret, strings.TrimSpace(in.Code), now)
	if !ok {
		// Conta no mesmo bloqueio do login: um token roubado não chuta o código.
		until, err := uc.users.RejectTwoFactorCode(ctx, user.ID, now)
		if err != nil {
			return Session{}, err
		}
		if until != nil {
			return Session{}, ErrTwoFactorLocked
		}
		return Session{}, ErrInvalidTwoFactorCode
	}
	user.EnableTwoFactor(step, now)
	var s Session
	err = uc.tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := uc.users.EnableTwoFactor(ctx, user); err != nil {
			return err
		}
		if err := uc.tokens.DeleteAllForUser(ctx, user.ID); err != nil {
			return err
		}
		if err := uc.audit.Record(ctx, AuditEvent{
			ActorID: user.ID, Action: ActionUserTwoFactorEnable, TargetType: targetUser, TargetID: user.ID,
		}); err != nil {
			return err
		}
		s, err = uc.sessions.open(ctx, user)
		return err
	})
	if err != nil {
		return Session{}, err
	}
	return s, nil
}

type ResetTwoFactorInput struct {
	UserID string
}

// ResetTwoFactor é o Admin desligando o 2FA de quem perdeu o celular: a
// pessoa sai de todas as sessões e, se a role exigir, ativa de novo.
type ResetTwoFactor struct {
	users  UserRepo
	tokens RefreshTokenRepo
	tx     TxRunner
	audit  AuditRecorder
	clock  clock.Clock
}

func NewResetTwoFactor(users UserRepo, tokens RefreshTokenRepo, tx TxRunner, audit AuditRecorder, clk clock.Clock) *ResetTwoFactor {
	return &ResetTwoFactor{users: users, tokens: tokens, tx: tx, audit: audit, clock: clk}
}

func (uc *ResetTwoFactor) Execute(ctx context.Context, in ResetTwoFactorInput) error {
	actor, err := requireUserManager(ctx)
	if err != nil {
		return err
	}
	// Quem perdeu o celular não tem sessão; o auto-reset só serviria a um
	// token roubado.
	if actor.UserID == in.UserID {
		return domain.ErrCannotResetOwnTwoFactor
	}
	user, err := uc.users.FindByID(ctx, in.UserID)
	if err != nil {
		return err
	}
	return uc.reset(ctx, user, actor.UserID, nil)
}

// ExecuteOnServer é o reset pelo comando nelisa reset-2fa, para quando
// nenhum Admin consegue entrar (o único perdeu o celular). Quem roda tem o
// servidor, não uma sessão: o evento sai sem ator.
func (uc *ResetTwoFactor) ExecuteOnServer(ctx context.Context, email string) error {
	user, err := uc.users.FindByEmail(ctx, email)
	if err != nil {
		return err
	}
	return uc.reset(ctx, user, "", map[string]any{"via": "server"})
}

func (uc *ResetTwoFactor) reset(ctx context.Context, user domain.User, actorID string, metadata map[string]any) error {
	user.ResetTwoFactor(uc.clock.Now())
	return uc.tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := uc.users.ResetTwoFactor(ctx, user); err != nil {
			return err
		}
		if err := uc.tokens.DeleteAllForUser(ctx, user.ID); err != nil {
			return err
		}
		return uc.audit.Record(ctx, AuditEvent{
			ActorID: actorID, Action: ActionUserTwoFactorReset, TargetType: targetUser, TargetID: user.ID, Metadata: metadata,
		})
	})
}
