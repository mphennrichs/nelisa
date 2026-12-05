package app

import (
	"context"

	"github.com/mphennrichs/nelisa/api/internal/team/domain"
)

type GetMeInput struct{}

// GetMe devolve o cadastro do próprio Ator.
type GetMe struct {
	users UserRepo
}

func NewGetMe(users UserRepo) *GetMe { return &GetMe{users: users} }

func (uc *GetMe) Execute(ctx context.Context, _ GetMeInput) (domain.User, error) {
	return selfUser(ctx, uc.users)
}
