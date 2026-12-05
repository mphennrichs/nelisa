// Package domain tem as regras do cadastro da equipe (ADR 0001): quem é
// usuário, que role tem, como a senha e as sessões se comportam. Só Go
// padrão.
package domain

import (
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	ErrUserNotFound     = errors.New("team: usuário não encontrado")
	ErrEmailTaken       = errors.New("team: e-mail já cadastrado")
	ErrInvalidEmail     = errors.New("team: e-mail inválido")
	ErrInvalidName      = errors.New("team: nome obrigatório, até 120 caracteres")
	ErrInvalidRole      = errors.New("team: role deve ser editor, reviewer ou admin")
	ErrPasswordTooShort = errors.New("team: senha com menos de 8 caracteres")
	ErrPasswordTooLong  = errors.New("team: senha com mais de 72 bytes")
	ErrPasswordBreached = errors.New("team: senha presente em vazamentos conhecidos")
	// ErrLastAdmin: a mudança deixaria o Nelisa sem nenhum Admin, e só o
	// Admin cadastra pessoas.
	ErrLastAdmin            = errors.New("team: precisa sobrar ao menos um Admin")
	ErrCannotDeactivateSelf = errors.New("team: ninguém desativa a própria conta")
	// ErrCannotResetOwnTwoFactor: o próprio 2FA só se reseta por outro Admin
	// ou no servidor.
	ErrCannotResetOwnTwoFactor = errors.New("team: ninguém reseta o próprio 2FA")
	// ErrCredentialsChanged: a senha mudou entre a leitura e a gravação.
	ErrCredentialsChanged = errors.New("team: a senha mudou nesse meio-tempo; tente de novo")
	// ErrTwoFactorAlreadyEnabled: trocar de celular passa pelo reset do Admin.
	ErrTwoFactorAlreadyEnabled = errors.New("team: 2FA já ativado")
	// ErrTwoFactorSetupChanged: a ativação recomeçou (chave nova) ou a senha
	// foi resetada entre o código e a gravação.
	ErrTwoFactorSetupChanged = errors.New("team: a ativação do 2FA mudou nesse meio-tempo; comece de novo")
	// ErrTwoFactorCodeStale: o que o login leu (passo, bloqueio, chave, corte
	// de sessão) mudou antes da gravação.
	ErrTwoFactorCodeStale = errors.New("team: código do 2FA não vale mais")
)

// Códigos de 2FA errados contam por pessoa, não por IP: com a senha vazada,
// o código é a última barreira. Cada MaxTwoFactorFailures erros seguidos
// bloqueiam os códigos, por TwoFactorLockout no primeiro bloqueio e pelo
// dobro a cada um seguido, até MaxTwoFactorLockout. Só um código aceito
// zera a conta.
const (
	MaxTwoFactorFailures = 5
	TwoFactorLockout     = 15 * time.Minute
	MaxTwoFactorLockout  = 24 * time.Hour
)

// TwoFactorLockoutAfter é o bloqueio que failures erros seguidos impõem;
// zero se failures não fecha uma rodada de MaxTwoFactorFailures.
func TwoFactorLockoutAfter(failures int) time.Duration {
	if failures <= 0 || failures%MaxTwoFactorFailures != 0 {
		return 0
	}
	d := TwoFactorLockout
	for i := failures / MaxTwoFactorFailures; i > 1 && d < MaxTwoFactorLockout; i-- {
		d *= 2
	}
	return min(d, MaxTwoFactorLockout)
}

// MinPasswordLen é o mínimo da ADR 0001.
const MinPasswordLen = 8

// maxPasswordBytes: o bcrypt ignora (ou recusa) o que passa de 72 bytes.
const maxPasswordBytes = 72

const maxNameLen = 120

// Role é a role na equipe. Editor ⊂ Revisor ⊂ Admin.
type Role string

const (
	RoleEditor   Role = "editor"
	RoleReviewer Role = "reviewer"
	RoleAdmin    Role = "admin"
)

// Roles lista as roles válidas, da menor para a maior.
func Roles() []Role { return []Role{RoleEditor, RoleReviewer, RoleAdmin} }

func ParseRole(s string) (Role, error) {
	for _, r := range Roles() {
		if Role(s) == r {
			return r, nil
		}
	}
	return "", ErrInvalidRole
}

// RequiresTwoFactor: Revisor e Admin aprovam e administram, então só
// entram com 2FA (ADR 0001).
func RequiresTwoFactor(r Role) bool { return r == RoleReviewer || r == RoleAdmin }

// CanManageUsers: só o Admin cadastra, troca role, reseta senha, desativa e
// reativa.
func CanManageUsers(r Role) bool { return r == RoleAdmin }

var emailPattern = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)

// User é uma pessoa da equipe. Não há estado pendente nem convite: o Admin
// cadastra a pessoa já com senha e role (a primeira Admin nasce pelo
// bootstrap).
type User struct {
	ID           string
	Name         string
	Email        string
	PasswordHash string
	Role         Role
	// MustChangePassword marca a Senha temporária, definida pelo Admin no
	// cadastro ou no reset.
	MustChangePassword bool
	// SessionsValidAfter: tokens emitidos antes deste instante são
	// recusados, então trocar ou resetar a senha encerra todas as sessões.
	SessionsValidAfter *time.Time
	// DeactivatedAt: a conta foi desativada pelo Admin. Ninguém é excluído,
	// porque Auditoria, Autoria e aprovações continuam apontando para a
	// pessoa. nil = ativa.
	DeactivatedAt *time.Time
	CreatedAt     time.Time

	// TwoFactorSecret é a chave TOTP cifrada; só o app a abre. Com
	// TwoFactorEnabledAt nil, a ativação não terminou e o 2FA não vale.
	TwoFactorSecret    []byte
	TwoFactorEnabledAt *time.Time
	// TwoFactorLastStep é o passo do último código aceito: o mesmo código
	// não entra duas vezes.
	TwoFactorLastStep    int64
	TwoFactorFailures    int
	TwoFactorLockedUntil *time.Time
}

// NewUser valida e monta um usuário. passwordHash já vem do hasher;
// mustChange indica senha definida por outra pessoa (o Admin).
func NewUser(id, name, email, passwordHash string, role Role, mustChange bool, now time.Time) (User, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxNameLen {
		return User{}, ErrInvalidName
	}
	email = strings.TrimSpace(email)
	if !emailPattern.MatchString(email) || len(email) > 254 {
		return User{}, ErrInvalidEmail
	}
	if _, err := ParseRole(string(role)); err != nil {
		return User{}, err
	}
	return User{
		ID: id, Name: name, Email: email, PasswordHash: passwordHash, Role: role,
		MustChangePassword: mustChange, CreatedAt: now,
	}, nil
}

// ValidatePassword confere o tamanho (8 caracteres no mínimo, sem regra de
// classes de caractere) e recusa senha presente em vazamentos conhecidos.
func ValidatePassword(plain string) error {
	if utf8.RuneCountInString(plain) < MinPasswordLen {
		return ErrPasswordTooShort
	}
	if len(plain) > maxPasswordBytes {
		return ErrPasswordTooLong
	}
	if breached(plain) {
		return ErrPasswordBreached
	}
	return nil
}

// ChangePassword é a troca feita pela própria pessoa: a senha deixa de ser
// temporária e todas as sessões abertas acabam.
func (u *User) ChangePassword(hash string, now time.Time) {
	u.PasswordHash = hash
	u.MustChangePassword = false
	u.endSessions(now)
}

// ResetPassword é o reset feito pelo Admin: a nova senha é temporária e
// quem estava logado sai.
func (u *User) ResetPassword(hash string, now time.Time) {
	u.PasswordHash = hash
	u.MustChangePassword = true
	u.endSessions(now)
}

// TwoFactorEnabled diz se o login pede o código.
func (u User) TwoFactorEnabled() bool { return u.TwoFactorEnabledAt != nil }

// NeedsTwoFactorSetup: a role exige 2FA e ele não está ativo; até ativar, a
// pessoa só alcança a própria conta.
func (u User) NeedsTwoFactorSetup() bool { return RequiresTwoFactor(u.Role) && !u.TwoFactorEnabled() }

// TwoFactorLocked diz se os códigos estão bloqueados por erros seguidos.
func (u User) TwoFactorLocked(now time.Time) bool {
	return u.TwoFactorLockedUntil != nil && now.Before(*u.TwoFactorLockedUntil)
}

// StartTwoFactorSetup guarda uma chave nova, ainda sem valer. Recomeçar
// uma ativação pendente troca a chave.
func (u *User) StartTwoFactorSetup(sealedSecret []byte) error {
	if u.TwoFactorEnabled() {
		return ErrTwoFactorAlreadyEnabled
	}
	u.TwoFactorSecret = sealedSecret
	return nil
}

// EnableTwoFactor conclui a ativação com o código do passo step. As sessões
// abertas só com a senha acabam.
func (u *User) EnableTwoFactor(step int64, now time.Time) {
	t := now.UTC()
	u.TwoFactorEnabledAt = &t
	u.TwoFactorLastStep = step
	u.TwoFactorFailures = 0
	u.TwoFactorLockedUntil = nil
	u.endSessions(now)
}

// ResetTwoFactor é o reset feito pelo Admin: a pessoa sai e, se a role
// exigir, ativa de novo no próximo login.
func (u *User) ResetTwoFactor(now time.Time) {
	u.TwoFactorSecret = nil
	u.TwoFactorEnabledAt = nil
	u.TwoFactorLastStep = 0
	u.TwoFactorFailures = 0
	u.TwoFactorLockedUntil = nil
	u.endSessions(now)
}

// Active diz se a pessoa pode entrar e usar uma sessão.
func (u User) Active() bool { return u.DeactivatedAt == nil }

// Deactivate bloqueia o login e encerra todas as sessões. Desativar quem já
// está desativado não muda nada.
func (u *User) Deactivate(now time.Time) {
	if !u.Active() {
		return
	}
	u.endSessions(now)
	t := *u.SessionsValidAfter
	u.DeactivatedAt = &t
}

// Reactivate devolve o acesso. As sessões de antes da desativação seguem
// mortas: a pessoa entra de novo com a senha.
func (u *User) Reactivate() { u.DeactivatedAt = nil }

// endSessions trunca em milissegundos, a precisão do token de acesso.
func (u *User) endSessions(now time.Time) {
	t := now.UTC().Truncate(time.Millisecond)
	u.SessionsValidAfter = &t
}

// SessionValid diz se um token emitido em issuedAt ainda vale. Conta
// desativada não tem sessão válida.
func (u User) SessionValid(issuedAt time.Time) bool {
	if !u.Active() {
		return false
	}
	return u.SessionsValidAfter == nil || !issuedAt.Before(*u.SessionsValidAfter)
}
