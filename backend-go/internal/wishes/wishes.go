// Package wishes is wishes.py and wishes_api.py: things to buy, in each owner's own order, and the parents' family plan
// (one ranking, running total). Who sees and changes a wish follows the rules for its owner's money; common wishes belong
// to all parents. The functions run in the caller's transaction.
package wishes

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ownership"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reconcile"
)

// Wish is schemas.Wish: a wish as answered.
type Wish struct {
	Name           string   `json:"name"`
	Estimate       *float64 `json:"estimate" nullable:"true"`
	Notes          *string  `json:"notes" nullable:"true"`
	OwnerID        *string  `json:"owner_id" nullable:"true"`
	SplitID        *string  `json:"split_id" nullable:"true"`
	BestPrice      *float64 `json:"best_price" nullable:"true"`
	BestShop       *string  `json:"best_shop" nullable:"true"`
	BestURL        *string  `json:"best_url" nullable:"true"`
	BestChecked    *string  `json:"best_checked" format:"date" nullable:"true"`
	ID             string   `json:"id"`
	Position       int64    `json:"position"`
	FamilyPosition *int64   `json:"family_position" nullable:"true"`
	BoughtOn       *string  `json:"bought_on" format:"date" nullable:"true"`
	// Price is best_price, else estimate.
	Price        *float64 `json:"price" nullable:"true"`
	CanEdit      bool     `json:"can_edit"`
	InFamilyPlan bool     `json:"in_family_plan"`
}

// FamilyPlanRow is a wish of the family plan, with the total up to it.
type FamilyPlanRow struct {
	Wish
	RunningTotal float64 `json:"running_total"`
}

// CanSee says whether me may see (with write: change) a wish of this owner or split.
func CanSee(ctx context.Context, tx *q.Queries, me *auth.User, ownerID, splitID string, write bool) (bool, error) {
	if splitID != "" {
		return me.IsParent(), nil
	}
	return ownership.Visible(ctx, tx, me, ownerID, "", write)
}

func canSee(ctx context.Context, tx *q.Queries, me *auth.User, w q.Wish, write bool) (bool, error) {
	return CanSee(ctx, tx, me, w.OwnerID.String, w.SplitID.String, write)
}

func visibleOf(ctx context.Context, tx *q.Queries, me *auth.User, all []q.Wish) ([]q.Wish, error) {
	out := []q.Wish{}
	for _, w := range all {
		ok, err := canSee(ctx, tx, me, w, false)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, w)
		}
	}
	return out, nil
}

// Visible are the wishes me may see, by split (the personal ones first), owner and position.
func Visible(ctx context.Context, tx *q.Queries, me *auth.User) ([]q.Wish, error) {
	all, err := tx.Wishes(ctx)
	if err != nil {
		return nil, err
	}
	out, err := visibleOf(ctx, tx, me, all)
	slices.SortStableFunc(out, func(a, b q.Wish) int {
		return cmp.Or(cmp.Compare(a.SplitID.String, b.SplitID.String), cmp.Compare(a.OwnerID.String, b.OwnerID.String),
			cmp.Compare(a.Position.Int64, b.Position.Int64))
	})
	return out, err
}

func pointer(s sql.NullString) *string {
	if !s.Valid {
		return nil
	}
	return &s.String
}

func francs(n sql.NullInt64) *float64 {
	if !n.Valid {
		return nil
	}
	v := money.FromStored(n.Int64)
	return &v
}

func dayText(d stored.NullDate) *string {
	if !d.Valid {
		return nil
	}
	text := d.V.Format("2006-01-02")
	return &text
}

// Out is wish_out. A wish without name or position is a fault, as in Python.
func Out(ctx context.Context, tx *q.Queries, me *auth.User, w q.Wish) (Wish, error) {
	if !w.Name.Valid || !w.Position.Valid {
		return Wish{}, errors.New("a wish without name or position")
	}
	out := Wish{
		Name: w.Name.String, Estimate: francs(w.Estimate), Notes: pointer(w.Notes), OwnerID: pointer(w.OwnerID),
		SplitID: pointer(w.SplitID), BestPrice: francs(w.BestPrice), BestShop: pointer(w.BestShop),
		BestURL: pointer(w.BestUrl), BestChecked: dayText(w.BestChecked), ID: w.ID, Position: w.Position.Int64,
		BoughtOn: dayText(w.BoughtOn), InFamilyPlan: w.FamilyPosition.Valid,
	}
	if w.FamilyPosition.Valid {
		out.FamilyPosition = &w.FamilyPosition.Int64
	}
	if out.Price = out.BestPrice; out.Price == nil {
		out.Price = out.Estimate
	}
	var err error
	out.CanEdit, err = canSee(ctx, tx, me, w, true)
	return out, err
}

// List is every wish me may see, as answered.
func List(ctx context.Context, tx *q.Queries, me *auth.User) ([]Wish, error) {
	found, err := Visible(ctx, tx, me)
	if err != nil {
		return nil, err
	}
	out := []Wish{}
	for _, w := range found {
		row, err := Out(ctx, tx, me, w)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

// get is get_wish: the wish if me may see it, else 404; with write, 403 if me may not change it.
func get(ctx context.Context, tx *q.Queries, me *auth.User, id string, write bool) (q.Wish, error) {
	notFound := messages.Error(ctx, http.StatusNotFound, "wish_not_found", nil)
	w, err := tx.WishByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return w, notFound
	}
	if err != nil {
		return w, err
	}
	ok, err := canSee(ctx, tx, me, w, false)
	if err != nil || !ok {
		return w, cmp.Or(err, notFound)
	}
	if write {
		ok, err = canSee(ctx, tx, me, w, true)
		if err == nil && !ok {
			err = messages.Error(ctx, http.StatusForbidden, "cant_change_wish", nil)
		}
	}
	return w, err
}

// In is a wish as sent (schemas.WishIn), its name stripped.
type In struct {
	Name        string
	Estimate    *float64
	Notes       *string
	OwnerID     *string
	SplitID     *string
	BestPrice   *float64
	BestShop    *string
	BestURL     *string
	BestChecked *stored.Date
}

func text(s *string) string { return db.Null(s).String }

func checkOwner(ctx context.Context, tx *q.Queries, me *auth.User, in In) error {
	ownerID, splitID := text(in.OwnerID), text(in.SplitID)
	if (ownerID != "") == (splitID != "") {
		return messages.Error(ctx, http.StatusBadRequest, "owner_or_split", nil)
	}
	if splitID != "" {
		if !me.IsParent() {
			return messages.Error(ctx, http.StatusForbidden, "common_wish_parents_only", nil)
		}
		_, err := ownership.GetSplit(ctx, tx, splitID)
		return err
	}
	ok, err := CanSee(ctx, tx, me, ownerID, "", true)
	if err == nil && !ok {
		err = messages.Error(ctx, http.StatusForbidden, "cant_manage_wishes", nil)
	}
	return err
}

func number(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: true} }

// nextPosition is the place after the last of the split's, or else the owner's, wishes.
func nextPosition(ctx context.Context, tx *q.Queries, ownerID, splitID sql.NullString) (sql.NullInt64, error) {
	var last int64
	var err error
	if splitID.String != "" {
		last, err = tx.LastWishPositionOfSplit(ctx, splitID)
	} else {
		last, err = tx.LastWishPositionOfOwner(ctx, ownerID)
	}
	return number(last + 1), err
}

func nextFamilyPosition(ctx context.Context, tx *q.Queries) (sql.NullInt64, error) {
	last, err := tx.LastFamilyPosition(ctx)
	return number(last + 1), err
}

func amount(value *float64) (sql.NullInt64, error) {
	if value == nil {
		return sql.NullInt64{}, nil
	}
	cents, err := reconcile.Cents(*value)
	return number(cents), err
}

// put sets every value sent on the row.
func put(w *q.Wish, in In) (err error) {
	w.Name = sql.NullString{String: in.Name, Valid: true}
	if w.Estimate, err = amount(in.Estimate); err != nil {
		return err
	}
	if w.BestPrice, err = amount(in.BestPrice); err != nil {
		return err
	}
	w.Notes, w.OwnerID, w.SplitID = db.Null(in.Notes), db.Null(in.OwnerID), db.Null(in.SplitID)
	w.BestShop, w.BestUrl = db.Null(in.BestShop), db.Null(in.BestURL)
	w.BestChecked = stored.NullDate{}
	if in.BestChecked != nil {
		w.BestChecked = stored.NullDate{V: *in.BestChecked, Valid: true}
	}
	return nil
}

func update(ctx context.Context, tx *q.Queries, w q.Wish) error {
	return tx.UpdateWish(ctx, q.UpdateWishParams{
		Name: w.Name, Estimate: w.Estimate, Notes: w.Notes, OwnerID: w.OwnerID, SplitID: w.SplitID,
		BestPrice: w.BestPrice, BestShop: w.BestShop, BestUrl: w.BestUrl, BestChecked: w.BestChecked,
		Position: w.Position, FamilyPosition: w.FamilyPosition, BoughtOn: w.BoughtOn, ID: w.ID,
	})
}

// written writes the changed wish and answers it as stored.
func written(ctx context.Context, tx *q.Queries, me *auth.User, w q.Wish) (Wish, error) {
	if err := update(ctx, tx, w); err != nil {
		return Wish{}, err
	}
	return Out(ctx, tx, me, w)
}

// Create writes a new wish at the end of its list; a common one is always in the family plan.
func Create(ctx context.Context, tx *q.Queries, me *auth.User, in In) (Wish, error) {
	if err := checkOwner(ctx, tx, me, in); err != nil {
		return Wish{}, err
	}
	w := q.Wish{ID: db.NewID(), CreatedAt: stored.NullTime{V: stored.Time{Time: time.Now()}, Valid: true}}
	err := put(&w, in)
	if err != nil {
		return Wish{}, err
	}
	if w.Position, err = nextPosition(ctx, tx, w.OwnerID, w.SplitID); err != nil {
		return Wish{}, err
	}
	if w.SplitID.String != "" {
		if w.FamilyPosition, err = nextFamilyPosition(ctx, tx); err != nil {
			return Wish{}, err
		}
	}
	if err := tx.InsertWish(ctx, q.InsertWishParams(w)); err != nil {
		return Wish{}, err
	}
	return Out(ctx, tx, me, w)
}

// Update changes every value; a wish with a new owner goes to the end of that list.
func Update(ctx context.Context, tx *q.Queries, me *auth.User, id string, in In) (Wish, error) {
	w, err := get(ctx, tx, me, id, true)
	if err != nil {
		return Wish{}, err
	}
	if err := checkOwner(ctx, tx, me, in); err != nil {
		return Wish{}, err
	}
	moved := w.OwnerID != db.Null(in.OwnerID) || w.SplitID != db.Null(in.SplitID)
	if moved {
		if w.Position, err = nextPosition(ctx, tx, db.Null(in.OwnerID), db.Null(in.SplitID)); err != nil {
			return Wish{}, err
		}
	}
	if err := put(&w, in); err != nil {
		return Wish{}, err
	}
	if w.SplitID.String != "" && !w.FamilyPosition.Valid {
		if w.FamilyPosition, err = nextFamilyPosition(ctx, tx); err != nil {
			return Wish{}, err
		}
	}
	return written(ctx, tx, me, w)
}

// Delete deletes the wish.
func Delete(ctx context.Context, tx *q.Queries, me *auth.User, id string) error {
	if _, err := get(ctx, tx, me, id, true); err != nil {
		return err
	}
	return tx.DeleteWish(ctx, id)
}

func parentsOnly(ctx context.Context, me *auth.User) error {
	return privacy.ParentsOnly(ctx, me, "family_plan_parents_only")
}

// Plan is the family plan: the open wishes in it that me may see, with the running total.
func Plan(ctx context.Context, tx *q.Queries, me *auth.User) ([]FamilyPlanRow, error) {
	if err := parentsOnly(ctx, me); err != nil {
		return nil, err
	}
	// As found, not as listed: of equal family positions the first found comes first
	all, err := tx.Wishes(ctx)
	if err != nil {
		return nil, err
	}
	planned, err := visibleOf(ctx, tx, me, all)
	if err != nil {
		return nil, err
	}
	planned = slices.DeleteFunc(planned, func(w q.Wish) bool { return !w.FamilyPosition.Valid || w.BoughtOn.Valid })
	slices.SortStableFunc(planned, func(a, b q.Wish) int { return cmp.Compare(a.FamilyPosition.Int64, b.FamilyPosition.Int64) })
	rows, total := []FamilyPlanRow{}, 0.0
	for _, w := range planned {
		out, err := Out(ctx, tx, me, w)
		if err != nil {
			return nil, err
		}
		if out.Price != nil {
			total = money.Cents(total + *out.Price)
		}
		rows = append(rows, FamilyPlanRow{out, total})
	}
	return rows, nil
}

// Move swaps the wish with its neighbour up or down, in its owner's list or (family) in the family plan.
func Move(ctx context.Context, tx *q.Queries, me *auth.User, id string, family, up bool) (Wish, error) {
	if family {
		if err := parentsOnly(ctx, me); err != nil {
			return Wish{}, err
		}
	}
	// The own list needs the right to change the owner's wishes; the family plan is decided by all parents
	w, err := get(ctx, tx, me, id, !family)
	if err != nil {
		return Wish{}, err
	}
	bad := func(key string) error { return messages.Error(ctx, http.StatusBadRequest, key, nil) }
	if w.BoughtOn.Valid {
		return Wish{}, bad("bought_wish_fixed")
	}
	if family && !w.FamilyPosition.Valid {
		return Wish{}, bad("not_in_family_plan")
	}
	var others []q.Wish
	switch {
	case family:
		others, err = tx.OtherPlannedWishes(ctx, w.ID)
	case w.SplitID.String != "":
		others, err = tx.OtherWishesOfSplit(ctx, q.OtherWishesOfSplitParams{ID: w.ID, SplitID: w.SplitID})
	default:
		others, err = tx.OtherWishesOfOwner(ctx, q.OtherWishesOfOwnerParams{ID: w.ID, OwnerID: w.OwnerID})
	}
	if err != nil {
		return Wish{}, err
	}
	// Only wishes me can see: hidden ones keep their place
	if others, err = visibleOf(ctx, tx, me, others); err != nil {
		return Wish{}, err
	}
	place := func(w *q.Wish) *sql.NullInt64 {
		if family {
			return &w.FamilyPosition
		}
		return &w.Position
	}
	mine := place(&w).Int64
	var neighbour *q.Wish
	for i := range others {
		at := place(&others[i]).Int64
		if up && at < mine && (neighbour == nil || at > place(neighbour).Int64) ||
			!up && at > mine && (neighbour == nil || at < place(neighbour).Int64) {
			neighbour = &others[i]
		}
	}
	if neighbour == nil {
		return Out(ctx, tx, me, w)
	}
	*place(&w), *place(neighbour) = *place(neighbour), *place(&w)
	if err := update(ctx, tx, *neighbour); err != nil {
		return Wish{}, err
	}
	return written(ctx, tx, me, w)
}

// Pin adds the wish to the end of the family plan, if it isn't in it.
func Pin(ctx context.Context, tx *q.Queries, me *auth.User, id string) (Wish, error) {
	if err := parentsOnly(ctx, me); err != nil {
		return Wish{}, err
	}
	w, err := get(ctx, tx, me, id, true)
	if err != nil {
		return Wish{}, err
	}
	if !w.FamilyPosition.Valid {
		if w.FamilyPosition, err = nextFamilyPosition(ctx, tx); err != nil {
			return Wish{}, err
		}
	}
	return written(ctx, tx, me, w)
}

// Unpin takes a personal wish out of the family plan.
func Unpin(ctx context.Context, tx *q.Queries, me *auth.User, id string) (Wish, error) {
	if err := parentsOnly(ctx, me); err != nil {
		return Wish{}, err
	}
	w, err := get(ctx, tx, me, id, true)
	if err != nil {
		return Wish{}, err
	}
	if w.SplitID.String != "" {
		return Wish{}, messages.Error(ctx, http.StatusBadRequest, "common_wish_in_plan", nil)
	}
	w.FamilyPosition = sql.NullInt64{}
	return written(ctx, tx, me, w)
}

// Bought marks the wish bought on a day, or (nil) open again. Positions are kept, so it returns to its old place.
func Bought(ctx context.Context, tx *q.Queries, me *auth.User, id string, on *stored.Date) (Wish, error) {
	w, err := get(ctx, tx, me, id, true)
	if err != nil {
		return Wish{}, err
	}
	w.BoughtOn = stored.NullDate{}
	if on != nil {
		w.BoughtOn = stored.NullDate{V: *on, Valid: true}
	}
	return written(ctx, tx, me, w)
}
