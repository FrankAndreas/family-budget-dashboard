package ownership

// Removing a family member: their investments and yearly bills need a new home first.

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
)

// The kinds of owned items.
const (
	KindAsset   = "asset"
	KindPlanned = "planned"
)

// OwnedItem is an investment or yearly bill of one person.
type OwnedItem struct {
	Kind string `json:"kind" enum:"asset,planned"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Decision is where an item goes: "owner:<user id>", "split:<split id>" or "delete".
type Decision struct {
	Kind string
	ID   string
	To   string
}

// undecided is the detail of the refusal that lists what is left to decide.
type undecided struct {
	Message string      `json:"message"`
	Items   []OwnedItem `json:"items"`
}

func text(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }

// OwnedItems are what the person owns: the investments, then the planned costs.
func OwnedItems(ctx context.Context, tx *q.Queries, userID string) ([]OwnedItem, error) {
	assets, err := tx.AssetsOfOwner(ctx, text(userID))
	if err != nil {
		return nil, err
	}
	costs, err := tx.PlannedCostsOfOwner(ctx, text(userID))
	if err != nil {
		return nil, err
	}
	out := []OwnedItem{}
	for _, a := range assets {
		out = append(out, OwnedItem{KindAsset, a.ID, a.Name.String})
	}
	for _, c := range costs {
		out = append(out, OwnedItem{KindPlanned, c.ID, c.Name.String})
	}
	return out, nil
}

// ApplyDecisions moves or deletes every item the person owns, as decided. It refuses (409 while one is undecided, 400
// for a target that isn't there) before it changes anything. Decisions about other items don't count; of two about one
// item, the last one does.
func ApplyDecisions(ctx context.Context, tx *q.Queries, userID string, decisions []Decision) error {
	items, err := OwnedItems(ctx, tx, userID)
	if err != nil {
		return err
	}
	type key struct{ kind, id string }
	owned := map[key]bool{}
	for _, item := range items {
		owned[key{item.Kind, item.ID}] = true
	}
	decided := map[key]string{}
	order := []key{} // as first decided (Python's dict)
	for _, d := range decisions {
		k := key{d.Kind, d.ID}
		if !owned[k] {
			continue
		}
		if _, seen := decided[k]; !seen {
			order = append(order, k)
		}
		decided[k] = d.To
	}
	left := []OwnedItem{}
	for _, item := range items {
		if _, ok := decided[key{item.Kind, item.ID}]; !ok {
			left = append(left, item)
		}
	}
	if len(left) > 0 {
		return &apierr.Error{
			Status: http.StatusConflict, Detail: undecided{messages.Text(i18n.Of(ctx), "decide_items", nil), left},
		}
	}
	for _, k := range order {
		ok, err := validTarget(ctx, tx, userID, decided[k])
		if err != nil {
			return err
		}
		if !ok {
			return messages.Error(ctx, http.StatusBadRequest, "cant_move_item", messages.Args{"target": decided[k]})
		}
	}
	for _, k := range order {
		if err := move(ctx, tx, k.kind, k.id, decided[k]); err != nil {
			return err
		}
	}
	return nil
}

func validTarget(ctx context.Context, tx *q.Queries, userID, target string) (bool, error) {
	if target == "delete" {
		return true, nil
	}
	kind, id, _ := strings.Cut(target, ":")
	var err error
	switch {
	case kind == "split":
		_, err = tx.SplitByID(ctx, id)
	case kind == "owner" && id != userID:
		_, err = tx.UserByID(ctx, id)
	default:
		return false, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// move applies a valid decision.
func move(ctx context.Context, tx *q.Queries, kind, id, target string) error {
	if target == "delete" {
		if kind == KindAsset {
			return UnlinkAndDeleteAsset(ctx, tx, id)
		}
		return tx.DeletePlannedCost(ctx, id)
	}
	targetKind, targetID, _ := strings.Cut(target, ":")
	var owner, split sql.NullString
	if targetKind == "owner" {
		owner = text(targetID)
	} else {
		split = text(targetID)
	}
	if kind == KindAsset {
		return tx.SetAssetOwner(ctx, q.SetAssetOwnerParams{OwnerID: owner, SplitID: split, ID: id})
	}
	return tx.SetPlannedCostOwner(ctx, q.SetPlannedCostOwnerParams{OwnerID: owner, SplitID: split, ID: id})
}
