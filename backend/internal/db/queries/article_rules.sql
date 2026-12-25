-- No ORDER BY where Python has none. Tags come by name, as the models' relationships order them.

-- name: ArticleRules :many
SELECT * FROM article_rules;

-- name: ArticleRuleByID :one
SELECT * FROM article_rules WHERE id = ?;

-- name: InsertArticleRule :exec
INSERT INTO article_rules (id, name, name_key, category_id, created_at) VALUES (?, ?, ?, ?, ?);

-- name: UpdateArticleRule :exec
UPDATE article_rules SET name = ?, name_key = ?, category_id = ? WHERE id = ?;

-- name: DeleteArticleRule :exec
DELETE FROM article_rules WHERE id = ?;

-- name: ArticleRuleTags :many
SELECT l.rule_id, l.tag_id FROM article_rule_tags l JOIN tags t ON t.id = l.tag_id ORDER BY t.name;

-- name: InsertArticleRuleTag :exec
INSERT INTO article_rule_tags (rule_id, tag_id) VALUES (?, ?);

-- name: DeleteTagLinksOfRule :exec
DELETE FROM article_rule_tags WHERE rule_id = ?;

-- name: Suggestions :many
SELECT * FROM article_rule_suggestions;

-- name: InsertSuggestion :exec
INSERT INTO article_rule_suggestions (id, name, name_key, category_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?);

-- name: UpdateSuggestion :exec
UPDATE article_rule_suggestions SET category_id = ?, updated_at = ? WHERE id = ?;

-- name: DeleteSuggestion :exec
DELETE FROM article_rule_suggestions WHERE id = ?;

-- name: SuggestionTags :many
SELECT l.suggestion_id, l.tag_id FROM article_rule_suggestion_tags l JOIN tags t ON t.id = l.tag_id ORDER BY t.name;

-- name: InsertSuggestionTag :exec
INSERT INTO article_rule_suggestion_tags (suggestion_id, tag_id) VALUES (?, ?);

-- name: DeleteTagLinksOfSuggestion :exec
DELETE FROM article_rule_suggestion_tags WHERE suggestion_id = ?;

-- What the accounts' receipt lines were booked as, of the categories that suggestions have.
-- name: BookedArticles :many
SELECT i.id, i.name, i.category_id FROM transaction_items i JOIN transactions t ON t.id = i.transaction_id
WHERE t.account_id IN (sqlc.slice('account_ids')) AND i.category_id IN (SELECT category_id FROM article_rule_suggestions);

-- name: BookedArticleTags :many
SELECT l.item_id, l.tag_id FROM transaction_item_tags l
JOIN transaction_items i ON i.id = l.item_id JOIN transactions t ON t.id = i.transaction_id
WHERE t.account_id IN (sqlc.slice('account_ids')) AND i.category_id IN (SELECT category_id FROM article_rule_suggestions);
