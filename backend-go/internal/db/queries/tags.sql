-- name: Tags :many
SELECT * FROM tags;

-- name: TagByID :one
SELECT * FROM tags WHERE id = ?;

-- name: TagsByID :many
SELECT * FROM tags WHERE id IN (sqlc.slice('ids'));

-- name: InsertTag :exec
INSERT INTO tags (id, name, icon) VALUES (?, ?, ?);

-- name: UpdateTag :exec
UPDATE tags SET name = ?, icon = ? WHERE id = ?;

-- name: DeleteTag :exec
DELETE FROM tags WHERE id = ?;

-- name: TagUsage :many
SELECT CAST('items' AS TEXT) AS field, tag_id, count(*) AS uses FROM transaction_item_tags GROUP BY tag_id
UNION ALL
SELECT 'budgets', tag_id, count(*) FROM budgets WHERE tag_id IS NOT NULL GROUP BY tag_id
UNION ALL
SELECT 'assets', tag_id, count(*) FROM asset_tags GROUP BY tag_id
UNION ALL
SELECT 'article_rules', tag_id, count(*) FROM article_rule_tags GROUP BY tag_id;

-- name: CountBudgetsOfTag :one
SELECT count(*) FROM budgets WHERE tag_id = ?;

-- name: DeleteItemLinksOfTag :exec
DELETE FROM transaction_item_tags WHERE tag_id = ?;

-- name: DeleteAssetLinksOfTag :exec
DELETE FROM asset_tags WHERE tag_id = ?;

-- name: DeleteRuleLinksOfTag :exec
DELETE FROM article_rule_tags WHERE tag_id = ?;

-- name: DeleteSuggestionLinksOfTag :exec
DELETE FROM article_rule_suggestion_tags WHERE tag_id = ?;
