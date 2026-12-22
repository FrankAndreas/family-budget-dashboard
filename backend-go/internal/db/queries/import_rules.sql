-- name: ImportRuleTexts :many
SELECT text FROM import_rules;

-- name: InsertImportRule :exec
INSERT INTO import_rules (id, text, category_id, receipt_expected, created_at) VALUES (?, ?, ?, 0, ?);
