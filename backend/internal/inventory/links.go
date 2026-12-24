package inventory

import (
	"context"
	"log/slog"
	"strings"
)

// InventoryThing is a thing with the address of its page.
type InventoryThing struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

// InventoryLinks is what the app shows of a booking's or investment's things.
type InventoryLinks struct {
	Configured bool             `json:"configured"`
	Reachable  bool             `json:"reachable"`
	NewURL     *string          `json:"new_url" nullable:"true"`
	ListURL    *string          `json:"list_url" nullable:"true"`
	Visible    []InventoryThing `json:"visible"`
	Hidden     int64            `json:"hidden"`
}

// LinksFor asks the inventory what AskFor found; publicURL is the browser's address of it. An inventory that is off or
// down is never an error. It calls another server: never inside a transaction.
func LinksFor(ctx context.Context, client Client, publicURL, token string, ask Ask) InventoryLinks {
	out := InventoryLinks{Visible: []InventoryThing{}}
	if client.URL == "" || publicURL == "" {
		return out
	}
	base := strings.TrimRight(publicURL, "/")
	newURL := base + "/neu?" + ask.Param + "=" + Quote(ask.ID)
	out.Configured, out.NewURL = true, &newURL
	// A purchase known under both ids is found under either in the list, as the count does
	var query []string
	for _, p := range [][2]string{{"budget_transaction", ask.TransactionID}, {"budget_asset", ask.AssetID}} {
		if p[1] != "" {
			query = append(query, p[0]+"="+Quote(p[1]))
		}
	}
	answer, err := client.Links(ctx, token, ask.TransactionID, ask.AssetID)
	if err != nil {
		// Only the kind of failure (Unavailable)
		slog.Warn("The inventory could not be asked for links: " + err.Error())
		return out
	}
	listURL := base + "/sachen?" + strings.Join(query, "&")
	out.Reachable, out.ListURL, out.Hidden = true, &listURL, answer.Hidden
	for _, thing := range answer.Visible {
		out.Visible = append(out.Visible, InventoryThing{thing.ID, thing.Name, base + "/sachen/" + Quote(thing.ID)})
	}
	return out
}
