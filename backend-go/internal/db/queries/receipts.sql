-- The AI reads of the last hour (receipt_ai.take_read).

-- name: DeleteReadsUntil :exec
DELETE FROM receipt_reads WHERE read_at <= ?;

-- name: ReadsOfUser :many
SELECT read_at FROM receipt_reads WHERE user_id = ? ORDER BY read_at;

-- name: InsertRead :exec
INSERT INTO receipt_reads (id, user_id, read_at) VALUES (?, ?, ?);
