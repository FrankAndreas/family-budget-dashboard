-- No ORDER BY where Python has none: both get SQLite's own order.

-- name: Categories :many
SELECT * FROM categories;

-- name: CategoryByID :one
SELECT * FROM categories WHERE id = ?;

-- name: CategoryBySystemKey :one
SELECT * FROM categories WHERE system_key = ?;

-- name: CategoryByDefaultKey :one
SELECT * FROM categories WHERE default_key = ? LIMIT 1;

-- name: CategoryByName :one
SELECT * FROM categories WHERE name = ? LIMIT 1;

-- name: CategoryByAnyName :one
SELECT * FROM categories WHERE name IN (sqlc.slice('names')) LIMIT 1;

-- name: CountCategories :one
SELECT count(*) FROM categories;

-- name: InsertCategory :exec
INSERT INTO categories (id, name, type, icon, is_global, system_key, default_key) VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: UpdateCategory :exec
UPDATE categories SET name = ?, type = ?, icon = ?, default_key = ? WHERE id = ?;

-- name: SetSystemKey :exec
UPDATE categories SET system_key = ? WHERE id = ?;

-- name: SetDefaultKey :exec
UPDATE categories SET default_key = ? WHERE id = ?;

-- name: DeleteCategory :exec
DELETE FROM categories WHERE id = ?;

-- What can use a category (categories_api.USERS): how often, per category.
-- name: CategoryUsage :many
SELECT CAST('transactions' AS TEXT) AS field, category_id, count(*) AS uses FROM transactions
WHERE category_id IS NOT NULL GROUP BY category_id
UNION ALL
SELECT 'budgets', category_id, count(*) FROM budgets WHERE category_id IS NOT NULL GROUP BY category_id
UNION ALL
SELECT 'planned_costs', category_id, count(*) FROM planned_costs WHERE category_id IS NOT NULL GROUP BY category_id
UNION ALL
SELECT 'import_rules', category_id, count(*) FROM import_rules WHERE category_id IS NOT NULL GROUP BY category_id
UNION ALL
SELECT 'article_rules', category_id, count(*) FROM article_rules GROUP BY category_id
UNION ALL
SELECT 'items', category_id, count(*) FROM transaction_items GROUP BY category_id;

-- name: DeleteSuggestionsOfCategory :exec
DELETE FROM article_rule_suggestions WHERE category_id = ?;
