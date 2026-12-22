package api

// splits_api.py's /splits: how the parents share common costs. Parents only.

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/finance"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ownership"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
)

const maxSplits = 4

// splitShares is {parent's id: whole percent}, in the order given.
type splitShares struct{ finance.Shares }

// Schema implements huma.SchemaProvider.
func (splitShares) Schema(huma.Registry) *huma.Schema {
	lowest, highest := 0.0, 100.0
	percent := &huma.Schema{Type: huma.TypeInteger, Minimum: &lowest, Maximum: &highest}
	percent.PrecomputeMessages()
	return &huma.Schema{Type: huma.TypeObject, AdditionalProperties: percent}
}

// SplitIn is a split as sent.
type SplitIn struct {
	Name   splitName   `json:"name"`
	Shares splitShares `json:"shares"`
}

// Split is a split as answered.
type Split struct {
	Name   string      `json:"name"`
	Shares splitShares `json:"shares"`
	ID     string      `json:"id"`
}

func splitOf(s q.Split) Split {
	return Split{Name: s.Name.String, Shares: splitShares{s.Shares.V}, ID: s.ID}
}

// validateSplit: every parent has a percentage, they add up to 100, and no split but except has the name.
func validateSplit(ctx context.Context, tx *q.Queries, split SplitIn, except string) error {
	refused := func(key string) error { return messages.Error(ctx, http.StatusBadRequest, key, nil) }
	parents, err := privacy.ActiveParents(ctx, tx)
	if err != nil {
		return err
	}
	given := map[string]bool{}
	sum := 0
	for _, share := range split.Shares.Shares {
		given[share.UserID] = true
		sum += share.Percent
	}
	for _, p := range parents {
		if !given[p.ID] {
			return refused("split_every_parent")
		}
	}
	if len(given) != len(parents) {
		return refused("split_every_parent")
	}
	if sum != 100 {
		return refused("split_sum_100")
	}
	_, err = tx.SplitNamed(ctx, q.SplitNamedParams{
		Name: nullString{String: string(split.Name), Valid: true}, ExceptID: nullString{String: except, Valid: except != ""},
	})
	switch {
	case err == nil:
		return refused("split_name_taken")
	case errors.Is(err, sql.ErrNoRows):
		return nil
	}
	return err
}

// samePercents is == of two Python dicts of shares: the order doesn't count.
func samePercents(a, b finance.Shares) bool {
	percents := map[string]int{}
	for _, share := range a {
		percents[share.UserID] = share.Percent
	}
	return len(a) == len(b) && !slices.ContainsFunc(b, func(share finance.Share) bool {
		percent, ok := percents[share.UserID]
		return !ok || percent != share.Percent
	})
}

type splitBody struct{ Body Split }

// parentsOnly is an operation behind the login that only parents use (require_parent).
func (s *server) parentsOnly(id, method, path string) huma.Operation {
	op := s.loggedIn(id, method, path)
	op.Middlewares = append(op.Middlewares, s.Auth.Parent(s.api))
	return op
}

func (s *server) splitRoutes() {
	huma.Register(s.api, s.parentsOnly("list_splits", http.MethodGet, "/api/v1/splits"), s.listSplits)
	huma.Register(s.api, s.parentsOnly("create_split", http.MethodPost, "/api/v1/splits"), s.createSplit)
	huma.Register(s.api, s.parentsOnly("update_split", http.MethodPut, "/api/v1/splits/{split_id}"), s.updateSplit)
	huma.Register(s.api, s.parentsOnly("delete_split", http.MethodDelete, "/api/v1/splits/{split_id}"), s.deleteSplit)
}

func (s *server) listSplits(ctx context.Context, _ *struct{}) (*struct{ Body []Split }, error) {
	rows, err := q.New(s.DB).Splits(ctx)
	if err != nil {
		return nil, err
	}
	out := &struct{ Body []Split }{}
	for _, row := range rows {
		out.Body = append(out.Body, splitOf(row))
	}
	return out, nil
}

func (s *server) createSplit(ctx context.Context, in *struct{ Body SplitIn }) (*splitBody, error) {
	row := q.Split{
		ID: db.NewID(), Name: nullString{String: string(in.Body.Name), Valid: true},
		Shares: finance.StoredShares{V: in.Body.Shares.Shares},
	}
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		count, err := tx.CountSplits(ctx)
		if err != nil {
			return err
		}
		if count >= maxSplits {
			return messages.Error(ctx, http.StatusBadRequest, "max_splits", messages.Args{"count": maxSplits})
		}
		if err := validateSplit(ctx, tx, in.Body, ""); err != nil {
			return err
		}
		return tx.InsertSplit(ctx, q.InsertSplitParams(row))
	})
	return &splitBody{splitOf(row)}, err
}

func (s *server) updateSplit(ctx context.Context, in *struct {
	SplitID string `path:"split_id"`
	Body    SplitIn
}) (*splitBody, error) {
	out := &splitBody{}
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		split, err := ownership.GetSplit(ctx, tx, in.SplitID)
		if err != nil {
			return err
		}
		if err := validateSplit(ctx, tx, in.Body, split.ID); err != nil {
			return err
		}
		split.Name = nullString{String: string(in.Body.Name), Valid: true}
		// SQLAlchemy compares the dicts: the same percentages in another order are no change
		if !samePercents(split.Shares.V, in.Body.Shares.Shares) {
			split.Shares = finance.StoredShares{V: in.Body.Shares.Shares}
		}
		out.Body = splitOf(split)
		return tx.UpdateSplit(ctx, q.UpdateSplitParams{Name: split.Name, Shares: split.Shares, ID: split.ID})
	})
	return out, err
}

func (s *server) deleteSplit(ctx context.Context, in *struct {
	SplitID string `path:"split_id"`
}) (*splitBody, error) {
	out := &splitBody{}
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		split, err := ownership.GetSplit(ctx, tx, in.SplitID)
		if err != nil {
			return err
		}
		id := nullString{String: split.ID, Valid: true}
		used, err := tx.SplitInUse(ctx, id)
		if err != nil {
			return err
		}
		if used != 0 {
			return messages.Error(ctx, http.StatusConflict, "split_in_use", nil)
		}
		if err := tx.UnlinkSplit(ctx, id); err != nil {
			return err
		}
		out.Body = splitOf(split)
		return tx.DeleteSplit(ctx, split.ID)
	})
	return out, err
}
