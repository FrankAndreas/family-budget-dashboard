// Package inbox is inbox.py: receipt mails forwarded by family members (issue #57).
//
// The Cloudflare Email Worker posts a mail only after Cloudflare found it authentic; the app then takes it only from an
// address registered for an active person. On arrival just the headers and the MIME structure are read: nothing is
// decoded and no AI runs until a parent releases it. The raw mail waits as a file in ATTACHMENTS_DIR/inbox, which the
// scanned photos (package scans) share.
package inbox

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend/internal/ai"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/attachments"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/draft"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/emails"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/pytext"
)

const (
	// MaxBytes is the largest mail taken.
	MaxBytes = attachments.MaxBytes
	keepDays = 30
)

// Service keeps the inbox's mails: their rows in DB and their files.
type Service struct {
	DB *sql.DB
	// Files is the receipt folder; the waiting files are in its folder "inbox"
	Files attachments.Files
	// Now is the clock of received_at (nil: the real one).
	Now func() time.Time
}

func (s Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Receive puts the mail in the inbox for the person who forwarded it; nil (and no error) if it is there, or was booked,
// already. The file is written first, then its row. It goes through when the sender hangs up.
func (s Service) Receive(ctx context.Context, raw []byte) (entry *q.InboxMail, err error) {
	ctx = context.WithoutCancel(ctx)
	mail := Headers(raw)
	// Whether the mail is taken, asked before the file and again with the row
	check := func(tx *q.Queries) (personID string, known bool, err error) {
		var person *auth.User
		if len(mail.From) == 1 {
			if person, err = emails.PersonFor(ctx, tx, mail.From[0]); err != nil {
				return "", false, err
			}
		}
		if person == nil {
			return "", false, messages.Error(ctx, http.StatusForbidden, "inbound_sender_unknown", nil)
		}
		_, err = tx.InboxMailByMessageID(ctx, mail.MessageID)
		if errors.Is(err, sql.ErrNoRows) {
			return person.ID, false, nil
		}
		return person.ID, err == nil, err
	}
	var known bool
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
		_, known, err = check(tx)
		return err
	})
	if err != nil || known {
		return nil, err
	}
	// Only now, for a mail that is taken: its parts
	names, err := stored.Dumps(attachmentNames(raw))
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	row := q.InboxMail{
		ID: db.NewID(), Subject: mail.Subject, ReceivedAt: stored.Time{Time: s.now()}, MessageID: mail.MessageID,
		AttachmentNames: names, Size: int64(len(raw)), Sha256: hex.EncodeToString(sum[:]),
	}
	if mail.Sent != nil {
		row.SentAt = stored.NullTime{V: stored.Time{Time: *mail.Sent}, Valid: true}
	}
	files := s.Files.Inbox()
	if err := files.Write(row.ID, raw); err != nil {
		return nil, err
	}
	inserted := false
	// Also after a panic: no row, no file
	defer func() {
		if !inserted {
			if err := files.Remove(row.ID); err != nil {
				slog.Error("A file without an inbox entry is left for the sweep", "error", err)
			}
		}
	}()
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
		var personID string
		if personID, known, err = check(tx); err != nil || known {
			return err
		}
		row.PersonID, row.FromAddr = sql.NullString{String: personID, Valid: true}, mail.From[0]
		return tx.InsertInboxMail(ctx, q.InsertInboxMailParams(row))
	})
	if err != nil || known {
		return nil, err
	}
	inserted = true
	return &row, nil
}

// SuggestedAccount is the forwarder's account of their latest receipt (a booking with items), else their first bank
// account (then any first account) by name; nil unless the releasing parent may book on it.
func SuggestedAccount(ctx context.Context, tx *q.Queries, releaser, forwarder *auth.User) (*string, error) {
	if forwarder == nil {
		return nil, nil
	}
	mine := sql.NullString{String: forwarder.ID, Valid: true}
	latest, err := tx.LatestReceiptAccount(ctx, mine)
	id := latest.String
	if errors.Is(err, sql.ErrNoRows) {
		id, err = tx.FirstAccountOfUser(ctx, mine)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// The account is the forwarder's, so its owner is
	level, err := privacy.Access(ctx, tx, releaser, forwarder)
	if err != nil || !level.CanWrite() {
		return nil, err
	}
	return &id, nil
}

// Person is the person with this id, nil for none.
func Person(ctx context.Context, tx *q.Queries, id sql.NullString) (*auth.User, error) {
	if !id.Valid || id.String == "" {
		return nil, nil
	}
	row, err := tx.UserByID(ctx, id.String)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return auth.FromRow(row), nil
}

// Entry is a waiting mail as listed.
type Entry struct {
	Row        q.InboxMail
	PersonName *string
	Names      []string
	Account    *string
}

// List is the waiting mails, newest first, as me sees them.
func (s Service) List(ctx context.Context, me *auth.User) (out []Entry, err error) {
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		rows, err := tx.WaitingInboxMails(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			forwarder, err := Person(ctx, tx, row.PersonID)
			if err != nil {
				return err
			}
			entry := Entry{Row: row}
			if forwarder != nil {
				entry.PersonName = &forwarder.Username
			}
			if err := json.Unmarshal([]byte(row.AttachmentNames), &entry.Names); err != nil {
				return err
			}
			if entry.Account, err = SuggestedAccount(ctx, tx, me, forwarder); err != nil {
				return err
			}
			out = append(out, entry)
		}
		return nil
	})
	return out, err
}

func waiting(ctx context.Context, tx *q.Queries, id string) (q.InboxMail, error) {
	row, err := tx.WaitingInboxMail(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return row, messages.Error(ctx, http.StatusNotFound, "inbox_not_found", nil)
	}
	return row, err
}

// Delete removes a waiting mail: its row, and after the commit its file.
func (s Service) Delete(ctx context.Context, id string) error {
	ctx = context.WithoutCancel(ctx)
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		if _, err := waiting(ctx, tx, id); err != nil {
			return err
		}
		return tx.DeleteInboxMail(ctx, id)
	})
	if err != nil {
		return err
	}
	if err := s.Files.Inbox().Remove(id); err != nil {
		slog.Error("The file of a deleted mail could not be removed", "error", err)
	}
	return nil
}

// Released is a mail a parent opened: the AI's draft (nil without the AI), and the mail as their pending attachment.
type Released struct {
	Draft      *draft.Draft
	Attachment q.Attachment
}

// Release is for a parent who opens the mail: the AI reads it (if set up) into a draft, and it becomes their pending
// attachment. The entry stays until that attachment is booked.
func (s Service) Release(ctx context.Context, me *auth.User, id string, service *ai.Service) (Released, error) {
	var row q.InboxMail
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
		row, err = waiting(ctx, tx, id)
		return err
	})
	if err != nil {
		return Released{}, err
	}
	raw, err := s.Files.Inbox().Read(row.ID)
	if err != nil {
		return Released{}, err
	}
	filename := pytext.Cut(strings.NewReplacer("/", "-", `\`, "-").Replace(row.Subject), 100)
	if filename == "" {
		filename = "beleg"
	}
	filename += ".eml"
	if service.Enabled() {
		read, err := service.Read(ctx, me, filename, raw)
		return Released{Draft: read.Draft, Attachment: read.Attachment}, err
	}
	attachment, err := attachments.Service{DB: s.DB, Files: s.Files}.Store(ctx, me, filename, raw, nil)
	return Released{Attachment: attachment}, err
}

// Sweep deletes mails nobody released within 30 days, and waiting files without an entry (an hour old, and not older than
// the database). It returns how
// many mails went. Scanned photos are never removed here.
func (s Service) Sweep(ctx context.Context, now time.Time) (int, error) {
	ctx = context.WithoutCancel(ctx)
	var gone []string
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
		cutoff := stored.Time{Time: now.Add(-keepDays * 24 * time.Hour)}
		if gone, err = tx.InboxMailsReceivedBefore(ctx, cutoff); err != nil {
			return err
		}
		for _, id := range gone {
			if err := tx.DeleteInboxMail(ctx, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	files := s.Files.Inbox()
	if err := files.Remove(gone...); err != nil {
		return 0, err
	}
	// Without the whole list of entries every file would look like an orphan: an error ends the sweep here
	known := map[string]bool{}
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		mails, err := tx.WaitingInboxMailIDs(ctx)
		if err != nil {
			return err
		}
		photos, err := tx.InboxPhotoIDs(ctx)
		if err != nil {
			return err
		}
		for _, id := range append(mails, photos...) {
			known[id] = true
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	born, err := db.Born(ctx, s.DB)
	if err != nil {
		return 0, err
	}
	// A file's age is by the real clock
	_, err = attachments.RemoveOrphans(files.Dir, known, time.Now(), born)
	return len(gone), err
}
