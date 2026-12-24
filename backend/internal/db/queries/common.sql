-- The common budget: shared expenses and settlements.

-- Shared = booked with the split's percentages (the split itself may have been deleted since). Newest first, each with
-- its payer; a negative limit is no limit.
-- name: SharedTransactions :many
SELECT sqlc.embed(transactions), accounts.user_id AS payer_id FROM transactions
JOIN accounts ON transactions.account_id = accounts.id
WHERE json_type(transactions.split_shares) = 'object'
ORDER BY transactions.date DESC LIMIT ?;

-- name: Settlements :many
SELECT * FROM settlements;

-- name: SettlementsByDate :many
SELECT * FROM settlements ORDER BY date DESC;

-- name: SettlementByID :one
SELECT * FROM settlements WHERE id = ?;

-- name: InsertSettlement :exec
INSERT INTO settlements (id, from_user_id, to_user_id, amount, date, from_transaction_id, to_transaction_id)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- One side of a settlement. It leaves split_shares SQL NULL, not the text null, as Python does here.
-- name: InsertSettlementBooking :exec
INSERT INTO transactions (id, account_id, category_id, amount, date, description, receipt_expected,
                          difference_accepted, asset_purchase)
VALUES (?, ?, ?, ?, ?, ?, 0, 0, 0);

-- name: DeleteSettlement :exec
DELETE FROM settlements WHERE id = ?;

-- Every parent, also a removed one, whose open balance must still be settled.
-- name: ParentIDs :many
SELECT id FROM users WHERE role = 'PARENT';
