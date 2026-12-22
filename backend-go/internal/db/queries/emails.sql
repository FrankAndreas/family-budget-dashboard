-- name: Emails :many
SELECT * FROM user_emails ORDER BY address;

-- name: EmailByID :one
SELECT * FROM user_emails WHERE id = ?;

-- name: EmailByAddress :one
SELECT * FROM user_emails WHERE address = ? LIMIT 1;

-- name: InsertEmail :exec
INSERT INTO user_emails (id, user_id, address) VALUES (?, ?, ?);

-- name: DeleteEmail :exec
DELETE FROM user_emails WHERE id = ?;
