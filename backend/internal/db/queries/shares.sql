-- name: ShareBetween :one
SELECT * FROM shares WHERE owner_id = ? AND grantee_id = ? LIMIT 1;

-- name: SharesOfPerson :many
SELECT * FROM shares WHERE owner_id = sqlc.arg(person) OR grantee_id = sqlc.arg(person);

-- name: DeleteShare :exec
DELETE FROM shares WHERE owner_id = ? AND grantee_id = ?;

-- name: InsertShare :exec
INSERT INTO shares (id, owner_id, grantee_id, level) VALUES (?, ?, ?, ?);
