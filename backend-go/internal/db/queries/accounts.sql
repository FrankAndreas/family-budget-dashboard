-- name: AccountByID :one
SELECT * FROM accounts WHERE id = ?;

-- name: AccountsOfUser :many
SELECT * FROM accounts WHERE user_id = ?;

-- name: AccountsOfUsers :many
SELECT * FROM accounts WHERE user_id IN (sqlc.slice('user_ids'));
