-- The export for analysis. The ORDER BY clauses are Python's; where it has none, there is none.

-- name: TransactionsOfAccountsByDate :many
SELECT * FROM transactions WHERE account_id IN (sqlc.slice('account_ids')) ORDER BY date;

-- name: BankRowsOfAccounts :many
SELECT * FROM bank_rows WHERE account_id IN (sqlc.slice('account_ids')) ORDER BY booked_on, imported_at;

-- name: SettlementsOldestFirst :many
SELECT * FROM settlements ORDER BY date;

-- name: BudgetsOfUsers :many
SELECT * FROM budgets WHERE user_id IN (sqlc.slice('user_ids'));
