-- name: AccountByID :one
SELECT * FROM accounts WHERE id = ?;

-- name: AccountsOfUser :many
SELECT * FROM accounts WHERE user_id = ?;

-- name: AccountsOfUsers :many
SELECT * FROM accounts WHERE user_id IN (sqlc.slice('user_ids'));

-- name: AccountByOtherIBAN :one
SELECT * FROM accounts WHERE iban = sqlc.arg(iban) AND id IS NOT sqlc.narg(except_id) LIMIT 1;

-- The sum of the account's bookings in cents, read every time so it can't drift.
-- name: AccountBalance :one
SELECT CAST(coalesce(sum(amount), 0) AS INTEGER) FROM transactions WHERE account_id = ?;

-- name: InsertAccount :exec
INSERT INTO accounts (id, user_id, name, type, iban) VALUES (?, ?, ?, ?, ?);

-- name: UpdateAccount :exec
UPDATE accounts SET name = ?, type = ?, iban = ? WHERE id = ?;

-- name: DeleteBankRowsOfAccount :exec
DELETE FROM bank_rows WHERE account_id = ?;

-- name: DeleteTransactionsOfAccount :exec
DELETE FROM transactions WHERE account_id = ?;

-- name: DeleteAccount :exec
DELETE FROM accounts WHERE id = ?;

-- name: AllAccounts :many
SELECT * FROM accounts;
