package ai

import (
	"context"
	"database/sql"
	"math"
	"net/http"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
)

// What the refusal says has been used up (take_read's key).
const (
	ReceiptReads = "receipt_reads_used_up"
	Questions    = "ask_used_up"
)

// TakeRead is take_read: it counts one read for the person, or refuses with a 429 when the last hour's reads are used
// up. Reads are kept in the database, so a restart doesn't reset them; reads older than an hour are removed here. It is
// a short transaction of its own: before, and never inside, another one, and before the service is asked.
func TakeRead(ctx context.Context, conn *sql.DB, userID string, perHour int, now time.Time, key string) error {
	ctx = context.WithoutCancel(ctx)
	var refused error
	err := db.InTx(ctx, conn, func(tx *q.Queries) error {
		if err := tx.DeleteReadsUntil(ctx, stored.Time{Time: now.Add(-time.Hour)}); err != nil {
			return err
		}
		reads, err := tx.ReadsOfUser(ctx, userID)
		if err != nil {
			return err
		}
		if len(reads) >= perHour {
			// Committed all the same: the old reads stay removed
			minutes := max(1, int(math.Floor(reads[0].Add(time.Hour).Sub(now).Seconds()/60))+1)
			refused = apierr.New(http.StatusTooManyRequests, messages.Plural(i18n.Of(ctx), key, minutes, nil))
			return nil
		}
		return tx.InsertRead(ctx, q.InsertReadParams{ID: db.NewID(), UserID: userID, ReadAt: stored.Time{Time: now}})
	})
	if err != nil {
		return err
	}
	return refused
}
