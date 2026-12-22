-- Bookings, their items and the bank's lines. No ORDER BY where Python has none: both get SQLite's own order, and the
-- same query takes the same index (ix_transactions_account_date), so equal dates come in Python's order too.

-- name: TransactionByID :one
SELECT * FROM transactions WHERE id = ?;

-- A page of the account's bookings, the latest first; a negative limit is no limit, a negative offset is 0 (SQLite).
-- name: TransactionsPage :many
SELECT * FROM transactions WHERE account_id = ? ORDER BY date DESC LIMIT ? OFFSET ?;

-- name: TransactionsOfAccount :many
SELECT * FROM transactions WHERE account_id = ?;

-- Bookings a bank line could confirm: without a bank line.
-- name: TransactionsWithoutBankRow :many
SELECT * FROM transactions WHERE transactions.account_id = ?
    AND NOT EXISTS (SELECT 1 FROM bank_rows WHERE bank_rows.transaction_id = transactions.id);

-- name: TransactionsWithBankRow :many
SELECT * FROM transactions WHERE transactions.account_id = ?
    AND EXISTS (SELECT 1 FROM bank_rows WHERE bank_rows.transaction_id = transactions.id);

-- name: InsertTransaction :exec
INSERT INTO transactions (id, account_id, category_id, amount, date, description, member_id, split_id, split_shares,
                          asset_id, reference, receipt_expected, difference, difference_accepted, asset_purchase)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- Every column but split_shares, which is written only when it changes (SetSplitShares): a stored SQL NULL stays one.
-- name: UpdateTransaction :exec
UPDATE transactions SET account_id = ?, category_id = ?, amount = ?, date = ?, description = ?, member_id = ?,
    split_id = ?, asset_id = ?, reference = ?, receipt_expected = ?, difference = ?, difference_accepted = ?,
    asset_purchase = ?
WHERE id = ?;

-- name: SetSplitShares :exec
UPDATE transactions SET split_shares = ? WHERE id = ?;

-- The database deletes its items, their tags and its attachments' rows with it, and unlinks its bank lines.
-- name: DeleteTransaction :exec
DELETE FROM transactions WHERE id = ?;

-- name: UnmarkOtherPurchases :exec
UPDATE transactions SET asset_purchase = 0 WHERE asset_id = sqlc.arg(asset_id) AND id != sqlc.arg(id);

-- name: CountItems :one
SELECT count(*) FROM transaction_items WHERE transaction_id = ?;

-- name: ItemsOfTransactions :many
SELECT * FROM transaction_items WHERE transaction_id IN (sqlc.slice('ids')) ORDER BY transaction_id, position;

-- name: ItemTagsOfTransactions :many
SELECT l.item_id, l.tag_id FROM transaction_item_tags l
JOIN tags t ON t.id = l.tag_id JOIN transaction_items i ON i.id = l.item_id
WHERE i.transaction_id IN (sqlc.slice('ids')) ORDER BY t.name;

-- name: InsertItem :exec
INSERT INTO transaction_items (id, transaction_id, position, name, amount, category_id, person_id)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: InsertItemTag :exec
INSERT INTO transaction_item_tags (item_id, tag_id) VALUES (?, ?);

-- name: DeleteItems :exec
DELETE FROM transaction_items WHERE transaction_id = ?;

-- name: AttachmentsOfTransactions :many
SELECT * FROM attachments WHERE transaction_id IN (sqlc.slice('ids'));

-- name: BankRowsOfTransactions :many
SELECT * FROM bank_rows WHERE transaction_id IN (sqlc.slice('ids')) ORDER BY transaction_id, booked_on;

-- name: BankRowByID :one
SELECT * FROM bank_rows WHERE id = ?;

-- name: SetBankRowTransaction :exec
UPDATE bank_rows SET transaction_id = ? WHERE id = ?;

-- name: BankRowsOfAccount :many
SELECT * FROM bank_rows WHERE account_id = ? ORDER BY booked_on DESC, imported_at DESC;

-- name: UnlinkedBankRowsOfAccount :many
SELECT * FROM bank_rows WHERE account_id = ? AND transaction_id IS NULL ORDER BY booked_on DESC, imported_at DESC;

-- name: CountUnlinkedBankRows :one
SELECT count(*) FROM bank_rows WHERE account_id = ? AND transaction_id IS NULL;

-- The day of the account's latest bank line, NULL before the first import.
-- name: CoveredUntil :one
SELECT booked_on FROM bank_rows WHERE account_id = ? ORDER BY booked_on DESC LIMIT 1;

-- name: AssetByID :one
SELECT * FROM assets WHERE id = ?;

-- name: SetAssetPurchase :exec
UPDATE assets SET price = ?, purchase_date = ? WHERE id = ?;

-- name: TransactionsOfAccounts :many
SELECT * FROM transactions WHERE account_id IN (sqlc.slice('account_ids'));

-- In the database's own order (import_api.py's Lookups ask for none).
-- name: BankRowsKnown :many
SELECT * FROM bank_rows WHERE account_id IN (sqlc.slice('account_ids'));

-- name: BankReferences :many
SELECT reference FROM bank_rows;

-- name: InsertBankRow :exec
INSERT INTO bank_rows (id, account_id, transaction_id, booked_on, valuta_on, text, amount, balance, reference,
                       imported_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- The keys of the receipts an import or the converter booked (migros_import.already_imported).
-- name: MigrosReferences :many
SELECT reference FROM transactions WHERE reference LIKE 'migros:%';

-- A new booking of a receipt import, as Python's ORM writes it: no split_shares, not even the text null.
-- name: InsertImportedReceipt :exec
INSERT INTO transactions (id, account_id, category_id, amount, date, description, reference, receipt_expected,
                          difference_accepted, asset_purchase)
VALUES (?, ?, ?, ?, ?, ?, ?, 0, 0, 0);
