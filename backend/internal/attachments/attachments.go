// Package attachments is attachments.py: receipts kept with their booking (issue #56), photos, PDFs and e-mails.
//
// An attachment without a booking is pending: its uploader can still book it; after 24 hours the sweep deletes it, and
// files whose row is gone (bulk deletes of accounts or people) too.
package attachments

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/pytext"
)

const (
	// MaxBytes is the largest receipt file.
	MaxBytes     = 10 * 1024 * 1024
	pendingHours = 24
	// Only for display; the file is stored under the id
	maxName     = 200
	defaultName = "beleg"
)

// Service keeps the attachments: their rows in DB and their files.
type Service struct {
	DB    *sql.DB
	Files Files
}

// Check is the file's type if it can be kept as a receipt; else a 400.
func Check(ctx context.Context, data []byte, filename string) (string, error) {
	if len(data) > MaxBytes {
		return "", messages.Error(ctx, http.StatusBadRequest, "attachment_too_large", nil)
	}
	contentType, ok := Detect(data, filename)
	if !ok {
		return "", messages.Error(ctx, http.StatusBadRequest, "file_type_unsupported", nil)
	}
	return contentType, nil
}

// StoredName is the uploaded name as it is kept, for showing: without folders, cut at 200 characters.
func StoredName(filename string) string {
	if filename == "" {
		filename = defaultName
	}
	return pytext.Cut(filename[strings.LastIndex(filename, "/")+1:], maxName)
}

// Store keeps a file as me's attachment: of the booking, or pending (transactionID nil). The file is written first,
// then its row; if the row fails, the file is removed. It goes through when the client hangs up. The access to the
// booking is asked again with the row: it may have gone while the file was read and written.
func (s Service) Store(
	ctx context.Context, me *auth.User, filename string, data []byte, transactionID *string,
) (row q.Attachment, err error) {
	ctx = context.WithoutCancel(ctx)
	contentType, err := Check(ctx, data, filename)
	if err != nil {
		return q.Attachment{}, err
	}
	sum := sha256.Sum256(data)
	// Its own variable: a failed return empties row
	id := db.NewID()
	row = q.Attachment{
		ID: id, OwnerID: sql.NullString{String: me.ID, Valid: true}, Filename: StoredName(filename),
		ContentType: contentType, Size: int64(len(data)), Sha256: hex.EncodeToString(sum[:]),
		CreatedAt: stored.Time{Time: time.Now()},
	}
	if transactionID != nil {
		row.TransactionID = sql.NullString{String: *transactionID, Valid: true}
	}
	if err := s.Files.Write(id, data); err != nil {
		return q.Attachment{}, err
	}
	inserted := false
	// Also after a panic: no row, no file
	defer func() {
		if !inserted {
			if err := s.Files.Remove(id); err != nil {
				slog.Error("A file without an attachment is left for the sweep", "error", err)
			}
		}
	}()
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		if transactionID != nil {
			may, err := CanAccess(ctx, tx, me, *transactionID, true)
			if err != nil {
				return err
			}
			if !may {
				return messages.Error(ctx, http.StatusNotFound, "transaction_not_found", nil)
			}
		}
		return tx.InsertAttachment(ctx, q.InsertAttachmentParams(row))
	})
	if err != nil {
		return q.Attachment{}, err
	}
	inserted = true
	return row, nil
}

// Link attaches me's own pending uploads to a booking, in the booking's transaction. An inbox entry (mail or photo) of
// the same content becomes booked. It returns the files to delete (Files.Remove) once the transaction is committed.
func Link(
	ctx context.Context, tx *q.Queries, me *auth.User, transactionID string, ids []string,
) (removeAfterCommit []string, err error) {
	for _, id := range ids {
		attachment, err := tx.AttachmentByID(ctx, id)
		if errors.Is(err, sql.ErrNoRows) ||
			err == nil && (attachment.OwnerID.String != me.ID || attachment.TransactionID.Valid) {
			return nil, messages.Error(ctx, http.StatusBadRequest, "attachment_not_found", nil)
		}
		if err != nil {
			return nil, err
		}
		remove, err := bookFromInbox(ctx, tx, attachment.Sha256)
		if err != nil {
			return nil, err
		}
		err = tx.LinkAttachment(ctx, q.LinkAttachmentParams{
			TransactionID: sql.NullString{String: transactionID, Valid: true}, ID: id,
		})
		if err != nil {
			return nil, err
		}
		removeAfterCommit = append(removeAfterCommit, remove...)
	}
	return removeAfterCommit, nil
}

// bookFromInbox is already_booked and booked_from_inbox. A mail or photo from the inbox that was booked already, and
// isn't waiting a second time, is refused (two parents opened the same photo, and the other one booked it first). The
// waiting ones stay as booked entries, so the same one isn't taken again; their files go: the booking has the content.
func bookFromInbox(ctx context.Context, tx *q.Queries, sum string) (remove []string, err error) {
	mails, err := tx.InboxMailsOfContent(ctx, sum)
	if err != nil {
		return nil, err
	}
	photos, err := tx.InboxPhotosOfContent(ctx, sum)
	if err != nil {
		return nil, err
	}
	at := stored.NullTime{V: stored.Time{Time: time.Now()}, Valid: true}
	for _, mail := range mails {
		if !mail.BookedAt.Valid {
			err := tx.SetInboxMailBooked(ctx, q.SetInboxMailBookedParams{BookedAt: at, ID: mail.ID})
			if err != nil {
				return nil, err
			}
			remove = append(remove, inboxFolder+"/"+mail.ID)
		}
	}
	for _, photo := range photos {
		if !photo.BookedAt.Valid {
			err := tx.SetInboxPhotoBooked(ctx, q.SetInboxPhotoBookedParams{BookedAt: at, ID: photo.ID})
			if err != nil {
				return nil, err
			}
			remove = append(remove, inboxFolder+"/"+photo.ID)
		}
	}
	if len(remove) == 0 && len(mails)+len(photos) > 0 {
		return nil, messages.Error(ctx, http.StatusConflict, "receipt_already_booked", nil)
	}
	return remove, nil
}

// CanAccess: may me see (with write: change) the booking? It follows its account's owner.
func CanAccess(ctx context.Context, tx *q.Queries, me *auth.User, transactionID string, write bool) (bool, error) {
	accountID, err := tx.AccountOfTransaction(ctx, transactionID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	account, err := tx.AccountByID(ctx, accountID.String)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	owner, err := tx.UserByID(ctx, account.UserID.String)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	level, err := privacy.Access(ctx, tx, me, auth.FromRow(owner))
	return level != privacy.None && (!write || level.CanWrite()), err
}

// Readable is the attachment if me may see (with write: change) its booking, or it is their own pending upload; else
// 404.
func Readable(ctx context.Context, tx *q.Queries, me *auth.User, id string, write bool) (q.Attachment, error) {
	notFound := messages.Error(ctx, http.StatusNotFound, "attachment_not_found", nil)
	attachment, err := tx.AttachmentByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return q.Attachment{}, notFound
	}
	if err != nil {
		return q.Attachment{}, err
	}
	if !attachment.TransactionID.Valid {
		if attachment.OwnerID.Valid && attachment.OwnerID.String == me.ID {
			return attachment, nil
		}
		return q.Attachment{}, notFound
	}
	ok, err := CanAccess(ctx, tx, me, attachment.TransactionID.String, write)
	if err != nil {
		return q.Attachment{}, err
	}
	if !ok {
		return q.Attachment{}, notFound
	}
	return attachment, nil
}

// Delete removes an attachment me may change: its row, and after the commit its file.
func (s Service) Delete(ctx context.Context, me *auth.User, id string) error {
	ctx = context.WithoutCancel(ctx)
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		if _, err := Readable(ctx, tx, me, id, true); err != nil {
			return err
		}
		return tx.DeleteAttachment(ctx, id)
	})
	if err != nil {
		return err
	}
	return s.Files.Remove(id)
}

// Sweep deletes pending attachments older than 24 h, and files without a row (an hour old, and not older than the database). It returns how many files
// were removed. The inbox folder is never touched.
func (s Service) Sweep(ctx context.Context, now time.Time) (int, error) {
	ctx = context.WithoutCancel(ctx)
	var gone []string
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
		cutoff := stored.Time{Time: now.Add(-pendingHours * time.Hour)}
		if gone, err = tx.PendingAttachmentsBefore(ctx, cutoff); err != nil {
			return err
		}
		for _, id := range gone {
			if err := tx.DeleteAttachment(ctx, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if err := s.Files.Remove(gone...); err != nil {
		return 0, err
	}
	// Without the list of rows every file would look like an orphan: an error ends the sweep here
	ids, err := q.New(s.DB).AttachmentIDs(ctx)
	if err != nil {
		return 0, err
	}
	known := map[string]bool{}
	for _, id := range ids {
		known[id] = true
	}
	born, err := db.Born(ctx, s.DB)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(s.Files.Dir, 0o777); err != nil {
		return 0, err
	}
	orphans, err := RemoveOrphans(s.Files.Dir, known, now, born)
	return len(gone) + orphans, err
}
