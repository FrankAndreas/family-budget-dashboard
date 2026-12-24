-- A dependent child's costs of a time: a booking tagged with them, or with a receipt item for them. No ORDER BY:
-- Python has none.

-- name: CostsOfChild :many
SELECT * FROM transactions WHERE transactions.date >= sqlc.arg(since) AND transactions.date < sqlc.arg(before)
    AND (transactions.member_id = sqlc.arg(child)
        OR EXISTS (SELECT 1 FROM transaction_items
            WHERE transactions.id = transaction_items.transaction_id AND transaction_items.person_id = sqlc.arg(child)));
