package scans

// Reading the photos with the AI: one reader, oldest first, a limit per person, now and every 15 minutes and after an
// upload. Never inside a transaction.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ai"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/draft"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/inbox"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/memtrim"
)

const every = 15 * time.Minute

// errDeleted: the photo was removed while it was read.
var errDeleted = errors.New("scans: the photo is gone")

// usedUp says that the refusal is the hour's limit.
func usedUp(err error) bool {
	var refused *apierr.Error
	return errors.As(err, &refused) && refused.Status == http.StatusTooManyRequests
}

// Resume is for the start: photos whose reading was cut off are read again.
func (s *Reader) Resume(ctx context.Context) error {
	return q.New(s.DB).ResumeInboxPhotos(ctx)
}

// Start reads the waiting photos now and every 15 minutes, until ctx ends or Cancel.
func (s *Reader) Start(ctx context.Context) {
	context.AfterFunc(ctx, s.Cancel)
	s.run(func(ctx context.Context) {
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			s.ReadWaiting(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	})
}

// Wake reads the waiting photos beside the caller (after an upload).
func (s *Reader) Wake() {
	s.run(func(ctx context.Context) { s.ReadWaiting(ctx) })
}

func (s *Reader) run(work func(context.Context)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	s.running.Add(1)
	go func() {
		defer s.running.Done()
		work(s.ctx)
	}()
}

// Cancel ends the background's reading; a photo in work stays "reading" and is read again after the next start.
func (s *Reader) Cancel() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancel()
}

// Wait returns once nothing is read beside the requests (for the stop, after Cancel, and for tests).
func (s *Reader) Wait() { s.running.Wait() }

// ReadWaiting reads the waiting photos, oldest first; how many were read. A person whose hourly reads are used up is
// skipped until the next run.
func (s *Reader) ReadWaiting(ctx context.Context) (done int) {
	if !s.AI.Enabled() {
		return 0
	}
	skipped := map[string]bool{}
	for s.Lock.TryLock() {
		read, ok := s.readAll(ctx, skipped)
		s.Lock.Unlock()
		// Not again after a run that failed (the database, say): the next one tries
		if !ok {
			break
		}
		done += read
		// A photo uploaded while this run was ending found the reader busy and left it to this one: look once more
		photo, err := s.next(ctx, skipped)
		if err != nil {
			failedRun(ctx, err)
		}
		if photo == nil {
			break
		}
	}
	return done
}

func failedRun(ctx context.Context, err error) {
	if ctx.Err() == nil {
		slog.Error("Reading scanned receipts failed", "error", err)
	}
}

// next is the photo to read next: the oldest waiting one of a person whose reads aren't used up; nil for none.
func (s *Reader) next(ctx context.Context, skipped map[string]bool) (*q.InboxPhoto, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var found *q.InboxPhoto
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		photos, err := tx.PhotosToRead(ctx)
		for _, photo := range photos {
			if !skipped[photo.PersonID.String] {
				found = &photo
				break
			}
		}
		return err
	})
	return found, err
}

// readAll reads until none is waiting: how many were read, false when the run failed.
func (s *Reader) readAll(ctx context.Context, skipped map[string]bool) (done int, ok bool) {
	// A panic ends the run, never the app
	defer func() {
		if p := recover(); p != nil {
			slog.Error("Reading scanned receipts panicked", "panic", p, "stack", string(debug.Stack()))
			ok = false
		}
	}()
	// What is written is written, also when the app is stopping
	write := context.WithoutCancel(ctx)
	for {
		photo, err := s.next(ctx, skipped)
		if err != nil {
			failedRun(ctx, err)
			return done, false
		}
		if photo == nil {
			return done, true
		}
		var taker *auth.User
		var rows int64
		err = db.InTx(write, s.DB, func(tx *q.Queries) (err error) {
			if taker, err = inbox.Person(write, tx, photo.PersonID); err != nil || taker == nil {
				return err
			}
			rows, err = tx.SetInboxPhotoState(write, q.SetInboxPhotoStateParams{ReadState: readingState, ID: photo.ID})
			return err
		})
		switch {
		case err != nil:
			failedRun(ctx, err)
			return done, false
		case taker == nil:
			skipped[photo.PersonID.String] = true
			continue
		case rows == 0:
			continue
		}
		read, err := s.readInto(ctx, *photo, taker)
		// The picture and the AI's request leave memory behind
		memtrim.Soon()
		switch {
		case usedUp(err):
			// Back in line for later
			_, err = q.New(s.DB).SetInboxPhotoState(write,
				q.SetInboxPhotoStateParams{ReadState: waitingState, ID: photo.ID})
			if err != nil {
				failedRun(ctx, err)
				return done, false
			}
			skipped[taker.ID] = true
		case errors.Is(err, errDeleted):
			// Removed on the scan screen while it was read: on with the next one
		case err != nil:
			failedRun(ctx, err)
			return done, false
		case read:
			done++
		}
	}
}

// readInto reads the photo with the AI, counting toward the reader's hourly limit, in their language. True when read;
// the limit's refusal is returned, any other problem leaves the photo failed. When ctx ends meanwhile (the app stops),
// the photo is left as it is.
func (s *Reader) readInto(ctx context.Context, photo q.InboxPhoto, reader *auth.User) (bool, error) {
	ctx = i18n.With(ctx, reader.Language())
	err := ai.TakeRead(ctx, s.DB, reader.ID, s.AI.Settings.ReadsPerHour, s.AI.Now(), ai.ReceiptReads)
	if err != nil {
		return false, err
	}
	found, err := s.draftFrom(ctx, photo)
	write := context.WithoutCancel(ctx)
	var rows int64
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		// Never left "reading": a failed photo is typed in, and opening it tries once more
		var refused *apierr.Error
		if !errors.As(err, &refused) {
			slog.Error("Reading a scanned receipt failed", "error", err)
		}
		rows, err = q.New(s.DB).SetInboxPhotoState(write,
			q.SetInboxPhotoStateParams{ReadState: failedState, ID: photo.ID})
		if err == nil && rows == 0 {
			err = errDeleted
		}
		return false, err
	}
	text, err := stored.Dumps(found)
	if err != nil {
		return false, err
	}
	rows, err = q.New(s.DB).SetInboxPhotoRead(write,
		q.SetInboxPhotoReadParams{Draft: sql.NullString{String: text, Valid: true}, ID: photo.ID})
	if err == nil && rows == 0 {
		err = errDeleted
	}
	return err == nil, err
}

// draftFrom is the AI's draft of the photo's file. A panic on a picture is that photo's failure.
func (s *Reader) draftFrom(ctx context.Context, photo q.InboxPhoto) (found *draft.Draft, err error) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("Reading a scanned receipt panicked", "stack", string(debug.Stack()))
			err = fmt.Errorf("scans: panic: %v", p)
		}
	}()
	data, err := s.Files.Inbox().Read(photo.ID)
	if err != nil {
		return nil, err
	}
	parts, err := s.AI.File(ctx, fileName(photo, ""), data)
	if err != nil {
		return nil, err
	}
	return s.AI.Draft(ctx, parts)
}
