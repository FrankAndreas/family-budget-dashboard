-- Deleting a person's data (crud.delete_user), in the order people.Delete runs these.

-- name: DeleteSettlementsOfPerson :exec
DELETE FROM settlements WHERE from_user_id = sqlc.arg(person) OR to_user_id = sqlc.arg(person);

-- name: AttachmentIDsOfAccount :many
SELECT a.id FROM attachments a JOIN transactions t ON t.id = a.transaction_id WHERE t.account_id = ?;

-- name: DeleteAccountsOfUser :exec
DELETE FROM accounts WHERE user_id = ?;

-- name: DeleteBudgetsOfUser :exec
DELETE FROM budgets WHERE user_id = ?;

-- name: DeleteWishesOfOwner :exec
DELETE FROM wishes WHERE owner_id = ?;

-- Expenses tagged with a child stay; only the tag goes.
-- name: UntagMember :exec
UPDATE transactions SET member_id = NULL WHERE member_id = ?;

-- name: DeleteSharesOfPerson :exec
DELETE FROM shares WHERE owner_id = sqlc.arg(person) OR grantee_id = sqlc.arg(person);

-- name: SetSplitSharesOfSplit :exec
UPDATE splits SET shares = ? WHERE id = ?;

-- The database takes their e-mail addresses and receipt readings with them, and clears who uploaded, forwarded or
-- photographed, and whom an item was for.
-- name: DeleteUser :exec
DELETE FROM users WHERE id = ?;
