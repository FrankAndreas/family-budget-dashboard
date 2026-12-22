package api

// inventory_api.py: what the household inventory reads (one booking or investment), and what it is asked.

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/inventory"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
)

func (s *server) inventoryRoutes() {
	const base = "/api/v1/inventory/"
	huma.Register(s.api, s.loggedIn("read_inventory_transaction", http.MethodGet, base+"transactions/{transaction_id}"),
		s.inventoryTransaction)
	huma.Register(s.api, s.parentsOnly("read_inventory_asset", http.MethodGet, base+"assets/{asset_id}"), s.inventoryAsset)
	huma.Register(s.api, s.loggedIn("read_inventory_links", http.MethodGet, base+"links"), s.inventoryLinks)
}

func (s *server) inventoryTransaction(ctx context.Context, in *struct {
	TransactionID string `path:"transaction_id"`
}) (*struct {
	Body inventory.InventoryTransaction
}, error) {
	out := &struct {
		Body inventory.InventoryTransaction
	}{}
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
		out.Body, err = inventory.TransactionView(ctx, tx, auth.From(ctx), in.TransactionID)
		return err
	})
	return out, err
}

func (s *server) inventoryAsset(ctx context.Context, in *struct {
	AssetID string `path:"asset_id"`
}) (*struct{ Body inventory.InventoryAsset }, error) {
	out := &struct{ Body inventory.InventoryAsset }{}
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
		out.Body, err = inventory.AssetView(ctx, tx, auth.From(ctx), in.AssetID)
		return err
	})
	return out, err
}

// linksQuery is the query as sent, and the hub token the request logged in with. One resolver for both: Huma finds only
// one of two embedded ones.
type linksQuery struct {
	rawQuery
	token string
}

// Resolve implements huma.Resolver.
func (l *linksQuery) Resolve(ctx huma.Context) []error {
	r, _ := humago.Unwrap(ctx)
	l.token, _ = auth.RequestToken(r)
	return l.rawQuery.Resolve(ctx)
}

func (s *server) inventoryLinks(ctx context.Context, in *struct {
	Transaction string `query:"transaction"`
	Asset       string `query:"asset"`
	linksQuery
}) (*struct{ Body inventory.InventoryLinks }, error) {
	sent := func(name string) *string {
		if value, ok := in.last(name); ok {
			return &value
		}
		return nil
	}
	transaction, asset := sent("transaction"), sent("asset")
	if (transaction == nil) == (asset == nil) {
		return nil, messages.Error(ctx, http.StatusUnprocessableEntity, "inventory_link_one_id", nil)
	}
	var ask inventory.Ask
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
		ask, err = inventory.AskFor(ctx, tx, auth.From(ctx), transaction, asset)
		return err
	})
	if err != nil {
		return nil, err
	}
	// The inventory is asked only once the budget's own check has passed, and outside the transaction
	client := inventory.Client{
		URL: s.Settings.InventoryURL, Transport: s.InventoryTransport, Timeout: s.InventoryTimeout,
	}
	return &struct{ Body inventory.InventoryLinks }{
		inventory.LinksFor(ctx, client, s.Settings.InventoryPublicURL, in.token, ask),
	}, nil
}
