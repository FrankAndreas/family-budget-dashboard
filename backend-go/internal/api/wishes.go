package api

// wishes_api.py: things to buy, and the parents' family plan.

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/wishes"
)

// wishName is the name of a wish: 1 to 120 characters once stripped.
type wishName string

// Resolve implements huma.ResolverWithPath.
func (n *wishName) Resolve(_ huma.Context, path *huma.PathBuffer) []error {
	return stripped((*string)(n), 120, path)
}

// WishIn is a wish as sent; a change replaces every value.
type WishIn struct {
	Name        wishName `json:"name"`
	Estimate    *float64 `json:"estimate,omitempty" nullable:"true" minimum:"0"`
	Notes       *string  `json:"notes,omitempty" nullable:"true" maxLength:"1000"`
	OwnerID     *string  `json:"owner_id,omitempty" nullable:"true"`
	SplitID     *string  `json:"split_id,omitempty" nullable:"true"`
	BestPrice   *float64 `json:"best_price,omitempty" nullable:"true" minimum:"0"`
	BestShop    *string  `json:"best_shop,omitempty" nullable:"true" maxLength:"120"`
	BestURL     *string  `json:"best_url,omitempty" nullable:"true" maxLength:"1000" pattern:"^https?://"`
	BestChecked *dayText `json:"best_checked,omitempty" nullable:"true"`
}

func (w WishIn) in() wishes.In {
	return wishes.In{
		Name: string(w.Name), Estimate: w.Estimate, Notes: w.Notes, OwnerID: w.OwnerID, SplitID: w.SplitID,
		BestPrice: w.BestPrice, BestShop: w.BestShop, BestURL: w.BestURL, BestChecked: w.BestChecked.day(),
	}
}

// day is the day sent, nil for none.
func (d *dayText) day() *stored.Date {
	if d == nil {
		return nil
	}
	return &d.Date
}

// WishMove is one step up or down in the own list or the family plan.
type WishMove struct {
	List      string `json:"list" enum:"own,family"`
	Direction string `json:"direction" enum:"up,down"`
}

// WishBought is the day a wish was bought; none: today.
type WishBought struct {
	BoughtOn *dayText `json:"bought_on,omitempty" nullable:"true"`
}

type wishBody struct{ Body wishes.Wish }

// WishPath names a wish; exported, as Huma sets no fields of an unexported embedded struct.
type WishPath struct {
	WishID string `path:"wish_id"`
}

func (s *server) wishRoutes() {
	const all, one = "/api/v1/wishes", "/api/v1/wishes/{wish_id}"
	const pinned, bought = one + "/family-plan", one + "/bought"
	huma.Register(s.api, s.loggedIn("list_wishes", http.MethodGet, all), s.listWishes)
	huma.Register(s.api, s.loggedIn("create_wish", http.MethodPost, all), s.createWish)
	huma.Register(s.api, s.loggedIn("update_wish", http.MethodPut, one), s.updateWish)
	huma.Register(s.api, s.loggedIn("delete_wish", http.MethodDelete, one), s.deleteWish)
	huma.Register(s.api, s.loggedIn("family_plan", http.MethodGet, all+"/family-plan"), s.familyPlan)
	huma.Register(s.api, s.loggedIn("move_wish", http.MethodPost, one+"/move"), s.moveWish)
	huma.Register(s.api, s.loggedIn("add_to_family_plan", http.MethodPost, pinned), s.addToFamilyPlan)
	huma.Register(s.api, s.loggedIn("remove_from_family_plan", http.MethodDelete, pinned), s.removeFromFamilyPlan)
	huma.Register(s.api, s.loggedIn("mark_bought", http.MethodPost, bought), s.markBought)
	huma.Register(s.api, s.loggedIn("mark_open", http.MethodDelete, bought), s.markOpen)
}

func (s *server) listWishes(ctx context.Context, _ *struct{}) (*struct{ Body []wishes.Wish }, error) {
	out := &struct{ Body []wishes.Wish }{}
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
		out.Body, err = wishes.List(ctx, tx, auth.From(ctx))
		return err
	})
	return out, err
}

func (s *server) familyPlan(ctx context.Context, _ *struct{}) (*struct{ Body []wishes.FamilyPlanRow }, error) {
	out := &struct{ Body []wishes.FamilyPlanRow }{}
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
		out.Body, err = wishes.Plan(ctx, tx, auth.From(ctx))
		return err
	})
	return out, err
}

// writtenWish runs a change and answers the wish as it is then.
func (s *server) writtenWish(
	ctx context.Context, change func(ctx context.Context, tx *q.Queries, me *auth.User) (wishes.Wish, error),
) (*wishBody, error) {
	me, out := auth.From(ctx), &wishBody{}
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) (err error) {
		out.Body, err = change(ctx, tx, me)
		return err
	})
	return out, err
}

func (s *server) createWish(ctx context.Context, in *struct{ Body WishIn }) (*wishBody, error) {
	return s.writtenWish(ctx, func(ctx context.Context, tx *q.Queries, me *auth.User) (wishes.Wish, error) {
		return wishes.Create(ctx, tx, me, in.Body.in())
	})
}

func (s *server) updateWish(ctx context.Context, in *struct {
	WishPath
	Body WishIn
}) (*wishBody, error) {
	return s.writtenWish(ctx, func(ctx context.Context, tx *q.Queries, me *auth.User) (wishes.Wish, error) {
		return wishes.Update(ctx, tx, me, in.WishID, in.Body.in())
	})
}

func (s *server) deleteWish(ctx context.Context, in *WishPath) (*deletedBody, error) {
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		return wishes.Delete(ctx, tx, auth.From(ctx), in.WishID)
	})
	return deleted(in.WishID), err
}

func (s *server) moveWish(ctx context.Context, in *struct {
	WishPath
	Body WishMove
}) (*wishBody, error) {
	return s.writtenWish(ctx, func(ctx context.Context, tx *q.Queries, me *auth.User) (wishes.Wish, error) {
		return wishes.Move(ctx, tx, me, in.WishID, in.Body.List == "family", in.Body.Direction == "up")
	})
}

func (s *server) addToFamilyPlan(ctx context.Context, in *WishPath) (*wishBody, error) {
	return s.writtenWish(ctx, func(ctx context.Context, tx *q.Queries, me *auth.User) (wishes.Wish, error) {
		return wishes.Pin(ctx, tx, me, in.WishID)
	})
}

func (s *server) removeFromFamilyPlan(ctx context.Context, in *WishPath) (*wishBody, error) {
	return s.writtenWish(ctx, func(ctx context.Context, tx *q.Queries, me *auth.User) (wishes.Wish, error) {
		return wishes.Unpin(ctx, tx, me, in.WishID)
	})
}

func (s *server) markBought(ctx context.Context, in *struct {
	WishPath
	Body WishBought
}) (*wishBody, error) {
	on := in.Body.BoughtOn.day()
	if on == nil {
		today := s.today()
		on = &today
	}
	return s.writtenWish(ctx, func(ctx context.Context, tx *q.Queries, me *auth.User) (wishes.Wish, error) {
		return wishes.Bought(ctx, tx, me, in.WishID, on)
	})
}

func (s *server) markOpen(ctx context.Context, in *WishPath) (*wishBody, error) {
	return s.writtenWish(ctx, func(ctx context.Context, tx *q.Queries, me *auth.User) (wishes.Wish, error) {
		return wishes.Bought(ctx, tx, me, in.WishID, nil)
	})
}
