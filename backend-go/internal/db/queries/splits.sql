-- name: Splits :many
SELECT * FROM splits ORDER BY name;

-- name: SplitByID :one
SELECT * FROM splits WHERE id = ?;

-- name: CountSplits :one
SELECT count(*) FROM splits;

-- Another split than except_id (NULL: any) with this name.
-- name: SplitNamed :one
SELECT * FROM splits WHERE name = sqlc.arg(name) AND id IS NOT sqlc.narg(except_id) LIMIT 1;

-- name: InsertSplit :exec
INSERT INTO splits (id, name, shares) VALUES (?, ?, ?);

-- name: UpdateSplit :exec
UPDATE splits SET name = ?, shares = ? WHERE id = ?;

-- name: DeleteSplit :exec
DELETE FROM splits WHERE id = ?;

-- What keeps a split: planned costs, investments and wishes.
-- name: SplitInUse :one
SELECT CAST(EXISTS (SELECT 1 FROM planned_costs WHERE planned_costs.split_id = sqlc.arg(id))
    OR EXISTS (SELECT 1 FROM assets WHERE assets.split_id = sqlc.arg(id))
    OR EXISTS (SELECT 1 FROM wishes WHERE wishes.split_id = sqlc.arg(id)) AS INTEGER) AS used;

-- Shared expenses keep the percentages they were booked with (split_shares); only the link goes.
-- name: UnlinkSplit :exec
UPDATE transactions SET split_id = NULL WHERE split_id = ?;
