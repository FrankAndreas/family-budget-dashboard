// Package scans is scans.py: receipts photographed on a parent's phone, a whole pile at a time.
//
// Each photo is uploaded as soon as it is taken and waits in the inbox until a parent books it or deletes it: the paper
// has been thrown away, so nothing here removes a photo on its own. Opening one makes it the parent's pending
// attachment; booking that attachment marks the photo booked. A pile scanned with "Read with AI" off is "manual": never
// sent to the AI, typed in when checked.
package scans

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ai"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/articlerules"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/attachments"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/draft"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/inbox"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
)

// The states of a photo's reading (inbox_photos.read_state).
const (
	waitingState = "waiting"
	readingState = "reading"
	readState    = "read"
	failedState  = "failed"
	manualState  = "manual"
)

var imageTypes = map[string]string{"image/jpeg": "jpg", "image/png": "png"}

// Locker lets one reader at a time read (a *sync.Mutex).
type Locker interface {
	TryLock() bool
	Unlock()
}

// Reader keeps the photos and reads them. Build it with New; one for the app.
type Reader struct {
	DB *sql.DB
	// AI reads a photo; its calls are never inside a transaction
	AI *ai.Service
	// Files is the receipt folder; the photos are in its folder "inbox"
	Files attachments.Files
	// Lock is held by the reader: the photos are read one after another, never twice at once
	Lock Locker

	// The background's context, which Cancel ends, and its runs
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	running sync.WaitGroup
	// opening: a photo opened twice at once still makes one pending attachment
	opening sync.Mutex
}

// New is the scanned photos of this database and receipt folder, read with service.
func New(conn *sql.DB, service *ai.Service, files attachments.Files) *Reader {
	ctx, cancel := context.WithCancel(context.Background())
	return &Reader{DB: conn, AI: service, Files: files, Lock: &sync.Mutex{}, ctx: ctx, cancel: cancel}
}

// Photo is a photo as listed (photo_out).
type Photo struct {
	Row        q.InboxPhoto
	PersonName *string
	// Shop and Total are what the AI read, nil for none
	Shop      *string
	Total     *draft.Number
	Account   *string
	Duplicate bool
}

func hasDraft(photo q.InboxPhoto) bool { return photo.Draft.Valid && photo.Draft.String != "null" }

// checkDraft says in the log that the photo's draft can't be read; without the error, which would quote what was read
// off the receipt.
func checkDraft(photo q.InboxPhoto) {
	if hasDraft(photo) && draftOf(photo) == nil {
		slog.Warn("A photo's draft can't be read", "photo", photo.ID)
	}
}

// draftOf is the photo's draft, nil for none. One that can't be read is none: Python stores NaN and Infinity when the
// AI answers them, which is no JSON, and one such photo must not take the others with it.
func draftOf(photo q.InboxPhoto) *draft.Draft {
	if !hasDraft(photo) {
		return nil
	}
	d := &draft.Draft{}
	if err := json.Unmarshal([]byte(photo.Draft.String), d); err != nil {
		return nil
	}
	return d
}

func photoOut(ctx context.Context, tx *q.Queries, me *auth.User, photo q.InboxPhoto, duplicate bool) (Photo, error) {
	out := Photo{Row: photo, Duplicate: duplicate}
	taker, err := inbox.Person(ctx, tx, photo.PersonID)
	if err != nil {
		return out, err
	}
	if taker != nil {
		out.PersonName = &taker.Username
	}
	if d := draftOf(photo); d != nil {
		if d.Shop != "" {
			out.Shop = &d.Shop
		}
		out.Total = d.Total
	}
	out.Account, err = inbox.SuggestedAccount(ctx, tx, me, taker)
	return out, err
}

// reading is what the AI read that makes a receipt.
type reading struct {
	shop, date string
	total      float64
}

// likelyDuplicates are the photos that repeat an earlier one, booked or not: the same picture, or the same shop, total
// and date as read by the AI. The earliest stays the original, so deleting a duplicate is always safe.
func likelyDuplicates(photos []q.InboxPhoto) map[string]bool {
	files, readings, duplicates := map[string]bool{}, map[reading]bool{}, map[string]bool{}
	for _, photo := range photos {
		var made *reading
		if d := draftOf(photo); d != nil {
			shop := pytext.Casefold(pytext.Strip(d.Shop))
			if shop != "" && d.Total != nil && d.Date != "" {
				made = &reading{shop, d.Date, d.Total.Value()}
			}
		}
		if files[photo.Sha256] || made != nil && readings[*made] {
			duplicates[photo.ID] = true
		}
		files[photo.Sha256] = true
		if made != nil {
			readings[*made] = true
		}
	}
	return duplicates
}

// Upload keeps a photo: its file first, then its row. manual: it is never sent to the AI. It goes through when the
// client hangs up. The caller wakes the reader once the answer is made.
func (s *Reader) Upload(ctx context.Context, me *auth.User, filename string, data []byte, manual bool) (Photo, error) {
	ctx = context.WithoutCancel(ctx)
	contentType, err := attachments.Check(ctx, data, filename)
	if err != nil {
		return Photo{}, err
	}
	if imageTypes[contentType] == "" {
		return Photo{}, messages.Error(ctx, http.StatusBadRequest, "file_type_unsupported", nil)
	}
	sum := sha256.Sum256(data)
	row := q.InboxPhoto{
		ID: db.NewID(), PersonID: sql.NullString{String: me.ID, Valid: true}, TakenAt: stored.Time{Time: time.Now()},
		Size: int64(len(data)), Sha256: hex.EncodeToString(sum[:]), ReadState: waitingState,
	}
	if manual {
		row.ReadState = manualState
	}
	files := s.Files.Inbox()
	if err := files.Write(row.ID, data); err != nil {
		return Photo{}, err
	}
	inserted := false
	// Also after a panic: no row, no file
	defer func() {
		if !inserted {
			if err := files.Remove(row.ID); err != nil {
				slog.Error("A file without a photo's entry is left for the sweep", "error", err)
			}
		}
	}()
	var out Photo
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
		if err := tx.InsertInboxPhoto(ctx, q.InsertInboxPhotoParams(row)); err != nil {
			return err
		}
		out, err = photoOut(ctx, tx, me, row, false)
		return err
	})
	if err != nil {
		return Photo{}, err
	}
	inserted = true
	return out, nil
}

// List is the waiting photos, oldest first, as me sees them.
func (s *Reader) List(ctx context.Context, me *auth.User) (out []Photo, err error) {
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		photos, err := tx.AllInboxPhotos(ctx)
		if err != nil {
			return err
		}
		for _, photo := range photos {
			checkDraft(photo)
		}
		duplicates := likelyDuplicates(photos)
		for _, photo := range photos {
			if photo.BookedAt.Valid {
				continue
			}
			one, err := photoOut(ctx, tx, me, photo, duplicates[photo.ID])
			if err != nil {
				return err
			}
			out = append(out, one)
		}
		return nil
	})
	return out, err
}

func waiting(ctx context.Context, tx *q.Queries, id string) (q.InboxPhoto, error) {
	row, err := tx.WaitingInboxPhoto(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return row, messages.Error(ctx, http.StatusNotFound, "photo_not_found", nil)
	}
	return row, err
}

func (s *Reader) get(ctx context.Context, id string) (row q.InboxPhoto, err error) {
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
		row, err = waiting(ctx, tx, id)
		return err
	})
	return row, err
}

// Picture is a waiting photo's file.
func (s *Reader) Picture(ctx context.Context, id string) ([]byte, error) {
	photo, err := s.get(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.Files.Inbox().Read(photo.ID)
}

// Delete removes a waiting photo: its row, and after the commit its file.
func (s *Reader) Delete(ctx context.Context, id string) error {
	ctx = context.WithoutCancel(ctx)
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		if _, err := waiting(ctx, tx, id); err != nil {
			return err
		}
		return tx.DeleteInboxPhoto(ctx, id)
	})
	if err != nil {
		return err
	}
	if err := s.Files.Inbox().Remove(id); err != nil {
		slog.Error("The file of a deleted photo could not be removed", "error", err)
	}
	return nil
}

func fileName(photo q.InboxPhoto, contentType string) string {
	ext := imageTypes[contentType]
	if ext == "" {
		ext = "jpg"
	}
	return "beleg-" + photo.TakenAt.Format("2006-01-02") + "." + ext
}

// Opened is a photo a parent checks: its draft (if the AI read it) and the photo as their pending attachment.
type Opened struct {
	Draft      *draft.Draft
	Attachment q.Attachment
}

// Open is for a parent who checks the photo. One not read yet (waiting, failed, or over the limit) gets one more try,
// on the opener's reads.
func (s *Reader) Open(ctx context.Context, me *auth.User, id string) (Opened, error) {
	// The reading and what follows go on when the client hangs up
	ctx = context.WithoutCancel(ctx)
	photo, err := s.get(ctx, id)
	if err != nil {
		return Opened{}, err
	}
	if photo.ReadState != readState && photo.ReadState != manualState && s.AI.Enabled() {
		if _, err := s.readInto(ctx, photo, me); err != nil && !usedUp(err) && !errors.Is(err, errDeleted) {
			return Opened{}, err
		}
	}
	data, err := s.Files.Inbox().Read(photo.ID)
	if err != nil {
		return Opened{}, err
	}
	attachment, err := s.pending(ctx, me, photo, data)
	if err != nil {
		return Opened{}, err
	}
	out := Opened{Attachment: attachment}
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		// As it is now: just read, here or by the background's reader
		now, err := tx.InboxPhotoByID(ctx, photo.ID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && now.ReadState != readState {
			return nil
		}
		if err != nil {
			return err
		}
		checkDraft(now)
		out.Draft = draftOf(now)
		return articlerules.ApplyToDraft(ctx, tx, out.Draft)
	})
	return out, err
}

// pending is the photo as me's pending attachment: opened again (after Skip or Cancel), the same one, not one more.
func (s *Reader) pending(ctx context.Context, me *auth.User, photo q.InboxPhoto, data []byte) (q.Attachment, error) {
	s.opening.Lock()
	defer s.opening.Unlock()
	var found q.Attachment
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
		found, err = tx.PendingAttachmentOfContent(ctx, q.PendingAttachmentOfContentParams{
			OwnerID: sql.NullString{String: me.ID, Valid: true}, Sha256: photo.Sha256,
		})
		return err
	})
	if !errors.Is(err, sql.ErrNoRows) {
		return found, err
	}
	kind, _ := attachments.Detect(data, "")
	return attachments.Service{DB: s.DB, Files: s.Files}.Store(ctx, me, fileName(photo, kind), data, nil)
}
