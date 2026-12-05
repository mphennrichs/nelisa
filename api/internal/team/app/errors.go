package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/mphennrichs/nelisa/api/internal/platform/auth"
	"github.com/mphennrichs/nelisa/api/internal/team/domain"
)

var (
	// ErrUnauthenticated: sem Ator no contexto, ou token de acesso inválido.
	ErrUnauthenticated = errors.New("team: não autenticado")
	// ErrSessionExpired: o token é de antes de uma troca ou reset de senha.
	ErrSessionExpired = errors.New("team: sessão encerrada")
	// ErrPasswordChangeRequired: a senha é temporária; só /me e a troca respondem.
	ErrPasswordChangeRequired = errors.New("team: troca de senha obrigatória")
	// ErrTwoFactorSetupRequired: a role exige 2FA e ele não está ativo; só
	// /me, a troca de senha e a ativação respondem.
	ErrTwoFactorSetupRequired = errors.New("team: ativação do 2FA obrigatória")
	// ErrInvalidTwoFactorChallenge: o desafio expirou, é falso, ou a conta
	// mudou (senha, 2FA, desativação) depois dele.
	ErrInvalidTwoFactorChallenge = errors.New("team: desafio do 2FA inválido")
	ErrInvalidTwoFactorCode      = errors.New("team: código do 2FA incorreto")
	// ErrTwoFactorLocked: erros seguidos demais; vale para todo IP.
	ErrTwoFactorLocked = errors.New("team: códigos do 2FA bloqueados")
	// ErrTwoFactorNotStarted: confirmar sem ter pedido a chave.
	ErrTwoFactorNotStarted = errors.New("team: ativação do 2FA não começou")
	// ErrPasswordUnchanged: a senha nova é igual à atual, que o Admin pode conhecer.
	ErrPasswordUnchanged = errors.New("team: a senha nova é igual à atual")
	// ErrForbidden: o Ator não tem a role que a ação exige.
	ErrForbidden = errors.New("team: sem permissão")
	// ErrInvalidCredentials não diz se o e-mail existe.
	ErrInvalidCredentials = errors.New("team: e-mail ou senha incorretos")
	// ErrAccountDeactivated só aparece com a senha certa, então não revela
	// a quem não a sabe que o e-mail existe.
	ErrAccountDeactivated = errors.New("team: conta desativada")
	// ErrBootstrapDisabled: BOOTSTRAP_TOKEN não configurado.
	ErrBootstrapDisabled     = errors.New("team: bootstrap desligado")
	ErrBootstrapTokenInvalid = errors.New("team: token de bootstrap incorreto")
	ErrAlreadyBootstrapped   = errors.New("team: já existe usuário cadastrado")
)

// currentActor lê o Ator posto no contexto pelo middleware.
func currentActor(ctx context.Context) (auth.Actor, error) {
	a, ok := auth.ActorFrom(ctx)
	if !ok {
		return auth.Actor{}, ErrUnauthenticated
	}
	return a, nil
}

// requireUserManager garante que o Ator pode administrar a equipe.
func requireUserManager(ctx context.Context) (auth.Actor, error) {
	a, err := currentActor(ctx)
	if err != nil {
		return a, err
	}
	if !domain.CanManageUsers(domain.Role(a.Role)) {
		return a, ErrForbidden
	}
	return a, nil
}

func selfUser(ctx context.Context, users UserRepo) (domain.User, error) {
	actor, err := currentActor(ctx)
	if err != nil {
		return domain.User{}, err
	}
	user, err := users.FindByID(ctx, actor.UserID)
	if errors.Is(err, domain.ErrUserNotFound) {
		return domain.User{}, ErrUnauthenticated
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("buscando usuário: %w", err)
	}
	return user, nil
}
