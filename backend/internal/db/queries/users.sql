-- No ORDER BY where Python has none: both get SQLite's own order.

-- name: AllUsers :many
SELECT * FROM users;

-- name: ActiveUsers :many
SELECT * FROM users WHERE is_active IS 1;

-- name: ActiveParents :many
SELECT * FROM users WHERE role = 'PARENT' AND is_active IS 1;

-- name: RemovedUsers :many
SELECT * FROM users WHERE is_active IS 0 ORDER BY username;

-- name: UserByID :one
SELECT * FROM users WHERE id = ?;

-- name: ActiveUserByHubID :one
SELECT * FROM users WHERE hub_id = ? AND is_active IS 1 LIMIT 1;

-- A new row, with the values models.User gives the columns it has a default for.
-- name: InsertUser :exec
INSERT INTO users (id, username, hub_id, role, has_allowance, privacy_enabled, is_active, settings, failed_logins,
                   lockouts, wrong_pins, token_version)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, 0, 0, 0);

-- name: SetUsername :exec
UPDATE users SET username = ? WHERE id = ?;

-- What the hub sync writes; never start_view (issue #215).
-- name: UpdateUserFromHub :exec
UPDATE users SET hub_id = ?, username = ?, role = ?, has_allowance = ?, privacy_enabled = ?, settings = ?, is_active = ?
WHERE id = ?;

-- name: HideUser :exec
UPDATE users SET is_active = 0 WHERE id = ?;

-- name: SetUserFlags :exec
UPDATE users SET has_allowance = ?, privacy_enabled = ? WHERE id = ?;

-- name: SetStartView :exec
UPDATE users SET start_view = ? WHERE id = ?;
