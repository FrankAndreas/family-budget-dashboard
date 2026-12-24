-- name: AttachmentByID :one
SELECT * FROM attachments WHERE id = ?;

-- name: InsertAttachment :exec
INSERT INTO attachments (id, transaction_id, owner_id, filename, content_type, size, sha256, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: LinkAttachment :exec
UPDATE attachments SET transaction_id = ? WHERE id = ?;

-- name: DeleteAttachment :exec
DELETE FROM attachments WHERE id = ?;

-- name: PendingAttachmentsBefore :many
SELECT id FROM attachments WHERE transaction_id IS NULL AND created_at < ?;

-- name: AttachmentIDs :many
SELECT id FROM attachments;

-- name: AccountOfTransaction :one
SELECT account_id FROM transactions WHERE id = ?;

-- The inbox's entries (receipt mails and photos) of a file's content.

-- name: InboxMailsOfContent :many
SELECT id, booked_at FROM inbox_mails WHERE sha256 = ?;

-- name: InboxPhotosOfContent :many
SELECT id, booked_at FROM inbox_photos WHERE sha256 = ?;

-- name: SetInboxMailBooked :exec
UPDATE inbox_mails SET booked_at = ? WHERE id = ?;

-- name: SetInboxPhotoBooked :exec
UPDATE inbox_photos SET booked_at = ? WHERE id = ?;
