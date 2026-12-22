-- name: ImportRuleTexts :many
SELECT text FROM import_rules;

-- The oldest first.
-- name: ImportRules :many
SELECT * FROM import_rules ORDER BY created_at, id;

-- name: ImportRuleByID :one
SELECT * FROM import_rules WHERE id = ?;

-- name: InsertImportRule :exec
INSERT INTO import_rules (id, text, category_id, receipt_expected, created_at) VALUES (?, ?, ?, ?, ?);

-- name: UpdateImportRule :exec
UPDATE import_rules SET text = ?, category_id = ?, receipt_expected = ? WHERE id = ?;

-- name: DeleteImportRule :exec
DELETE FROM import_rules WHERE id = ?;
