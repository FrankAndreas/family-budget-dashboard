-- Reports and budgets. No ORDER BY where Python has none: the order of the lines decides sums to the last bit and the
-- order of equal amounts, so the joins are Python's.

-- A person's incomes and expenses.
-- name: ReportBookings :many
SELECT sqlc.embed(transactions), sqlc.embed(categories) FROM transactions
JOIN accounts ON transactions.account_id = accounts.id
JOIN categories ON transactions.category_id = categories.id
WHERE accounts.user_id = sqlc.arg(owner) AND categories.type IN ('INCOME', 'EXPENSE');

-- name: ReportBookingsBetween :many
SELECT sqlc.embed(transactions), sqlc.embed(categories) FROM transactions
JOIN accounts ON transactions.account_id = accounts.id
JOIN categories ON transactions.category_id = categories.id
WHERE accounts.user_id = sqlc.arg(owner) AND categories.type IN ('INCOME', 'EXPENSE')
    AND transactions.date >= sqlc.arg(since) AND transactions.date < sqlc.arg(before);

-- name: AllAssetTags :many
SELECT asset_id, tag_id FROM asset_tags;

-- The investments that are still there and have a tag.
-- name: TaggedAssets :many
SELECT * FROM assets
WHERE EXISTS (SELECT 1 FROM asset_tags, tags WHERE assets.id = asset_tags.asset_id AND tags.id = asset_tags.tag_id)
    AND assets.archived_on IS NULL;

-- Splits as they come (Splits orders them by name).
-- name: AllSplits :many
SELECT * FROM splits;

-- name: BudgetsOfUser :many
SELECT * FROM budgets WHERE user_id = ?;

-- name: BudgetByID :one
SELECT * FROM budgets WHERE id = ?;

-- name: InsertBudget :exec
INSERT INTO budgets (id, user_id, category_id, tag_id, "limit", period) VALUES (?, ?, ?, ?, ?, ?);

-- name: UpdateBudget :exec
UPDATE budgets SET "limit" = ?, period = ? WHERE id = ?;

-- name: DeleteBudget :exec
DELETE FROM budgets WHERE id = ?;
