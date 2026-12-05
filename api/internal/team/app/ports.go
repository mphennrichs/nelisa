// Package app tem os casos de uso do cadastro da equipe e das sessões, e as
// portas de que eles precisam. A autorização acontece aqui, com o Ator
// vindo do contexto (platform/auth); o handler só recusa cedo.
package app

import (
	"context"
	"time"

	"github.com/mphennrichs/nelisa/api/internal/platform/auth"
	"github.com/mphennrichs/nelisa/api/internal/team/domain"
)

// UserRepo persiste usuários. Erros de domínio: ErrUserNotFound,
// ErrEmailTaken (e-mail já usado, sem diferenciar maiúsculas) e
// ErrCredentialsChanged.
type UserRepo interface {
	// LockUsers serializa, até o fim da transação do contexto, o bootstrap
	// e as mudanças de quem é Admin.
	LockUsers(ctx context.Context) error
	Count(ctx context.Context) (int, error)
	// CountAdmins conta só os Admins ativos.
	CountAdmins(ctx context.Context) (int, error)
	Create(ctx context.Context, u domain.User) error
	FindByID(ctx context.Context, id string) (domain.User, error)
	FindByEmail(ctx context.Context, email string) (domain.User, error)
	List(ctx context.Context) ([]domain.User, error)
	// UpdatePassword grava hash, MustChangePassword e SessionsValidAfter de
	// u, só se o hash guardado ainda for prevHash.
	UpdatePassword(ctx context.Context, u domain.User, prevHash string) error
	UpdateRole(ctx context.Context, id string, role domain.Role) (domain.User, error)
	// UpdateDeactivation grava DeactivatedAt e SessionsValidAfter de u.
	// Não existe exclusão de usuário.
	UpdateDeactivation(ctx context.Context, u domain.User) error

	// StartTwoFactorSetup grava a chave de u: ErrTwoFactorAlreadyEnabled se
	// o 2FA já estiver ativo.
	StartTwoFactorSetup(ctx context.Context, u domain.User) error
	// EnableTwoFactor ativa o 2FA de u só se a chave guardada ainda for a de
	// u e não houver senha temporária (senão ErrTwoFactorSetupChanged). Ela
	// e ResetTwoFactor nunca recuam o SessionsValidAfter guardado.
	EnableTwoFactor(ctx context.Context, u domain.User) error
	ResetTwoFactor(ctx context.Context, u domain.User) error
	// AcceptTwoFactorCode grava o passo do código aceito para u, conferindo
	// de novo na escrita o que o login leu: ErrTwoFactorCodeStale se o passo
	// não for posterior ao último, os códigos estiverem bloqueados, a chave
	// não for mais a de u ou houver corte de sessão depois de
	// challengeIssuedAt.
	AcceptTwoFactorCode(ctx context.Context, u domain.User, step int64, challengeIssuedAt, now time.Time) error
	// RejectTwoFactorCode conta um código errado e bloqueia pelo
	// TwoFactorLockoutAfter da conta; devolve até quando, se bloqueou.
	RejectTwoFactorCode(ctx context.Context, id string, now time.Time) (*time.Time, error)
}

// RefreshTokenRepo persiste sessões. FindByHash devolve
// ErrRefreshTokenInvalid quando não acha.
type RefreshTokenRepo interface {
	Create(ctx context.Context, t domain.RefreshToken) error
	FindByHash(ctx context.Context, hash string) (domain.RefreshToken, error)
	// Revoke consome o token: ErrRefreshTokenReused se outro já o consumiu,
	// ErrRefreshTokenInvalid se ele não existe mais.
	Revoke(ctx context.Context, id string, at time.Time) error
	Delete(ctx context.Context, id string) error
	DeleteAllForUser(ctx context.Context, userID string) error
}

// PasswordHasher isola o algoritmo (bcrypt em produção).
type PasswordHasher interface {
	Hash(plain string) (string, error)
	Verify(plain, hash string) bool
}

// AccessTokens assina e confere o token de acesso (platform/auth.Tokens).
type AccessTokens interface {
	Issue(userID string, role auth.Role) (string, time.Time, error)
	Verify(token string) (auth.Claims, error)
}

// ChallengeTokens assina e confere o desafio do 2FA, que prova só que a
// senha conferiu (platform/auth.Tokens).
type ChallengeTokens interface {
	IssueChallenge(userID string) (string, time.Time, error)
	VerifyChallenge(token string) (auth.Claims, error)
}

// SecretBox cifra a chave do 2FA (platform/secretbox); context amarra o
// texto cifrado à pessoa.
type SecretBox interface {
	Seal(plain, context []byte) ([]byte, error)
	Open(sealed, context []byte) ([]byte, error)
}

// TxRunner abre uma transação levada no contexto: tudo o que os stores
// fizerem com esse contexto (inclusive a Auditoria) é gravado junto ou
// desfeito junto.
type TxRunner interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// AuditEvent é o que o team manda para a Auditoria. Nunca leva senha nem
// token.
type AuditEvent struct {
	ActorID    string
	Action     string
	TargetType string
	TargetID   string
	Metadata   map[string]any
}

// AuditRecorder grava um evento de Auditoria na transação do contexto. O
// main liga a implementação do módulo audit.
type AuditRecorder interface {
	Record(ctx context.Context, e AuditEvent) error
}

// Ações auditadas do cadastro.
const (
	ActionUserBootstrap     = "user.bootstrap"
	ActionUserCreate        = "user.create"
	ActionUserPasswordReset = "user.password_reset"
	ActionUserRoleChange    = "user.role_change"
	ActionUserDeactivate    = "user.deactivate"
	ActionUserReactivate    = "user.reactivate"

	// Login (#13). A falha não tem ator: quem tentou não provou quem é.
	ActionUserLogin       = "user.login"
	ActionUserLoginFailed = "user.login_failed"
	// ActionUserLoginChallenge: a senha conferiu e falta o código do 2FA.
	// Sem ator, como a falha: a pessoa ainda não provou quem é.
	ActionUserLoginChallenge = "user.login_challenge"

	// 2FA (#10). O reset feito no servidor (nelisa reset-2fa) não tem ator.
	ActionUserTwoFactorEnable = "user.two_factor_enable"
	ActionUserTwoFactorReset  = "user.two_factor_reset"

	targetUser = "user"
	// targetLogin é o alvo da falha de login com e-mail sem conta: o e-mail
	// digitado não é gravado (pode ser a senha no campo errado).
	targetLogin = "login"
)
