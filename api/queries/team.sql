-- Consultas do módulo team (cadastro de equipe e sessões).

-- name: LockUsers :exec
-- Serializa o bootstrap e as mudanças de quem é Admin. Só vale dentro de
-- transação (pg_advisory_xact_lock é solto no fim dela).
SELECT pg_advisory_xact_lock(7364526100001);

-- name: CountUsers :one
SELECT count(*) FROM team.users;

-- name: CountAdmins :one
-- Só Admins ativos: um Admin desativado não administra nada.
SELECT count(*) FROM team.users WHERE role = 'admin' AND deactivated_at IS NULL;

-- name: CreateUser :exec
INSERT INTO team.users (id, name, email, password_hash, role, must_change_password, sessions_valid_after, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- name: GetUserByID :one
SELECT id, name, email, password_hash, role, must_change_password, sessions_valid_after, deactivated_at, created_at,
       two_factor_secret, two_factor_enabled_at, two_factor_last_step, two_factor_failures, two_factor_locked_until
FROM team.users WHERE id = $1;

-- name: GetUserByEmail :one
SELECT id, name, email, password_hash, role, must_change_password, sessions_valid_after, deactivated_at, created_at,
       two_factor_secret, two_factor_enabled_at, two_factor_last_step, two_factor_failures, two_factor_locked_until
FROM team.users WHERE lower(email) = lower(sqlc.arg(email));

-- name: ListUsers :many
SELECT id, name, email, password_hash, role, must_change_password, sessions_valid_after, deactivated_at, created_at,
       two_factor_secret, two_factor_enabled_at, two_factor_last_step, two_factor_failures, two_factor_locked_until
FROM team.users ORDER BY created_at, id;

-- name: UpdatePassword :execrows
-- Só grava se o hash ainda for o lido antes: duas trocas simultâneas não
-- desfazem uma à outra.
UPDATE team.users
SET password_hash = sqlc.arg(password_hash),
    must_change_password = sqlc.arg(must_change_password),
    sessions_valid_after = sqlc.arg(sessions_valid_after)
WHERE id = sqlc.arg(id) AND password_hash = sqlc.arg(prev_hash);

-- name: UpdateRole :one
UPDATE team.users SET role = $2 WHERE id = $1
RETURNING id, name, email, password_hash, role, must_change_password, sessions_valid_after, deactivated_at, created_at,
       two_factor_secret, two_factor_enabled_at, two_factor_last_step, two_factor_failures, two_factor_locked_until;

-- name: UpdateDeactivation :execrows
-- Desativar ou reativar: a conta nunca é apagada.
UPDATE team.users
SET deactivated_at = sqlc.arg(deactivated_at),
    sessions_valid_after = sqlc.arg(sessions_valid_after)
WHERE id = sqlc.arg(id);

-- name: StartTwoFactorSetup :execrows
-- Guarda a chave nova de uma ativação; nunca por cima de um 2FA ativo.
UPDATE team.users SET two_factor_secret = sqlc.arg(two_factor_secret)
WHERE id = sqlc.arg(id) AND two_factor_enabled_at IS NULL;

-- name: EnableTwoFactor :execrows
-- Só com a chave que o código conferiu (uma ativação recomeçada em paralelo
-- não é ativada com a chave velha), sem senha temporária, que um reset de
-- senha no meio-tempo pode ter posto, e sem bloqueio por códigos errados
-- em paralelo. O corte de sessões nunca volta atrás.
UPDATE team.users
SET two_factor_enabled_at = sqlc.arg(enabled_at),
    two_factor_last_step = sqlc.arg(last_step),
    two_factor_failures = 0,
    two_factor_locked_until = NULL,
    sessions_valid_after = GREATEST(sessions_valid_after, sqlc.arg(sessions_valid_after)::timestamptz)
WHERE id = sqlc.arg(id) AND two_factor_enabled_at IS NULL AND two_factor_secret = sqlc.arg(two_factor_secret)
  AND NOT must_change_password
  AND (two_factor_locked_until IS NULL OR two_factor_locked_until <= sqlc.arg(enabled_at));

-- name: ResetTwoFactor :execrows
UPDATE team.users
SET two_factor_secret = NULL,
    two_factor_enabled_at = NULL,
    two_factor_last_step = 0,
    two_factor_failures = 0,
    two_factor_locked_until = NULL,
    sessions_valid_after = GREATEST(sessions_valid_after, sqlc.arg(sessions_valid_after)::timestamptz)
WHERE id = sqlc.arg(id);

-- name: AcceptTwoFactorCode :execrows
-- Tudo o que o login conferiu na leitura vale de novo na escrita: passo
-- posterior ao último aceito (dois logins com o mesmo código não passam os
-- dois), sem bloqueio, a mesma chave e nenhum corte de sessão (reset,
-- desativação) depois do desafio.
UPDATE team.users
SET two_factor_last_step = sqlc.arg(step), two_factor_failures = 0
WHERE id = sqlc.arg(id)
  AND two_factor_enabled_at IS NOT NULL
  AND two_factor_secret = sqlc.arg(two_factor_secret)
  AND two_factor_last_step < sqlc.arg(step)
  AND (two_factor_locked_until IS NULL OR two_factor_locked_until <= sqlc.arg(now)::timestamptz)
  AND (sessions_valid_after IS NULL OR sessions_valid_after <= sqlc.arg(challenge_issued_at)::timestamptz);

-- name: AddTwoFactorFailure :one
-- Na mesma escrita, para tentativas em paralelo não se perderem.
UPDATE team.users SET two_factor_failures = two_factor_failures + 1
WHERE id = $1
RETURNING two_factor_failures;

-- name: LockTwoFactor :exec
UPDATE team.users
SET two_factor_locked_until = $2
WHERE id = $1;

-- name: CreateRefreshToken :exec
INSERT INTO team.refresh_tokens (id, user_id, token_hash, created_at, expires_at, revoked_at)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: GetRefreshTokenByHash :one
SELECT id, user_id, token_hash, created_at, expires_at, revoked_at
FROM team.refresh_tokens WHERE token_hash = $1;

-- name: RevokeRefreshToken :execrows
UPDATE team.refresh_tokens SET revoked_at = $2 WHERE id = $1 AND revoked_at IS NULL;

-- name: RefreshTokenExists :one
SELECT EXISTS (SELECT 1 FROM team.refresh_tokens WHERE id = $1);

-- name: DeleteRefreshToken :exec
DELETE FROM team.refresh_tokens WHERE id = $1;

-- name: DeleteRefreshTokensForUser :exec
DELETE FROM team.refresh_tokens WHERE user_id = $1;
