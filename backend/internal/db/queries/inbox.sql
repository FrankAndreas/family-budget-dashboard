-- The receipt inbox: forwarded mails and scanned photos.

-- name: InboxMailByMessageID :one
SELECT id FROM inbox_mails WHERE message_id = ?;

-- name: InsertInboxMail :exec
INSERT INTO inbox_mails (id, person_id, from_addr, subject, sent_at, received_at, message_id, attachment_names, size,
    sha256, booked_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: WaitingInboxMail :one
SELECT * FROM inbox_mails WHERE id = ? AND booked_at IS NULL;

-- name: WaitingInboxMails :many
SELECT * FROM inbox_mails WHERE booked_at IS NULL ORDER BY received_at DESC;

-- name: WaitingInboxMailIDs :many
SELECT id FROM inbox_mails WHERE booked_at IS NULL;

-- name: InboxMailsReceivedBefore :many
SELECT id FROM inbox_mails WHERE booked_at IS NULL AND received_at < ?;

-- name: DeleteInboxMail :exec
DELETE FROM inbox_mails WHERE id = ?;

-- name: InboxPhotoIDs :many
SELECT id FROM inbox_photos;

-- name: InsertInboxPhoto :exec
INSERT INTO inbox_photos (id, person_id, taken_at, size, sha256, read_state, draft, booked_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: WaitingInboxPhoto :one
SELECT * FROM inbox_photos WHERE id = ? AND booked_at IS NULL;

-- name: InboxPhotoByID :one
SELECT * FROM inbox_photos WHERE id = ?;

-- name: AllInboxPhotos :many
SELECT * FROM inbox_photos ORDER BY taken_at, id;

-- name: PhotosToRead :many
SELECT * FROM inbox_photos WHERE read_state = 'waiting' AND booked_at IS NULL AND person_id IS NOT NULL
ORDER BY taken_at, id;

-- name: SetInboxPhotoState :execrows
UPDATE inbox_photos SET read_state = ? WHERE id = ?;

-- name: SetInboxPhotoRead :execrows
UPDATE inbox_photos SET read_state = 'read', draft = ? WHERE id = ?;

-- name: ResumeInboxPhotos :exec
UPDATE inbox_photos SET read_state = 'waiting' WHERE read_state = 'reading';

-- name: DeleteInboxPhoto :exec
DELETE FROM inbox_photos WHERE id = ?;

-- name: PendingAttachmentOfContent :one
SELECT * FROM attachments WHERE owner_id = ? AND transaction_id IS NULL AND sha256 = ? LIMIT 1;

-- The account to suggest for a receipt: of the latest booking with items, else the first bank account.

-- name: LatestReceiptAccount :one
SELECT t.account_id FROM transactions t JOIN accounts a ON a.id = t.account_id
WHERE a.user_id = ? AND EXISTS (SELECT 1 FROM transaction_items i WHERE i.transaction_id = t.id)
ORDER BY t.date DESC LIMIT 1;

-- name: FirstAccountOfUser :one
SELECT id FROM accounts WHERE user_id = ? ORDER BY type != 'BANK', name LIMIT 1;
