-- Wishes. No ORDER BY: Python has none, and of equal positions the first found counts.

-- name: Wishes :many
SELECT * FROM wishes;

-- name: WishByID :one
SELECT * FROM wishes WHERE id = ?;

-- name: InsertWish :exec
INSERT INTO wishes (id, name, estimate, notes, owner_id, split_id, best_price, best_shop, best_url, best_checked,
                    position, family_position, bought_on, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateWish :exec
UPDATE wishes SET name = ?, estimate = ?, notes = ?, owner_id = ?, split_id = ?, best_price = ?, best_shop = ?,
    best_url = ?, best_checked = ?, position = ?, family_position = ?, bought_on = ?
WHERE id = ?;

-- name: DeleteWish :exec
DELETE FROM wishes WHERE id = ?;

-- name: LastWishPositionOfSplit :one
SELECT CAST(coalesce(max(position), 0) AS INTEGER) FROM wishes WHERE split_id = ?;

-- An owner of NULL: the wishes without one.
-- name: LastWishPositionOfOwner :one
SELECT CAST(coalesce(max(position), 0) AS INTEGER) FROM wishes WHERE owner_id IS sqlc.narg(owner_id);

-- name: LastFamilyPosition :one
SELECT CAST(coalesce(max(family_position), 0) AS INTEGER) FROM wishes;

-- The open wishes a move looks at.
-- name: OtherPlannedWishes :many
SELECT * FROM wishes WHERE id != sqlc.arg(id) AND bought_on IS NULL AND family_position IS NOT NULL;

-- name: OtherWishesOfSplit :many
SELECT * FROM wishes WHERE id != sqlc.arg(id) AND bought_on IS NULL AND split_id = sqlc.arg(split_id);

-- name: OtherWishesOfOwner :many
SELECT * FROM wishes WHERE id != sqlc.arg(id) AND bought_on IS NULL AND owner_id IS sqlc.narg(owner_id);
