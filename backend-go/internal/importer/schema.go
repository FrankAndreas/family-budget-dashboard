package importer

import (
	"cmp"
	"context"
	"slices"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/importrules"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pyjson"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/seed"
)

// Template is the CSV to start a file of one's own from.
const Template = "date,account,category,amount,description,for,shared,item,reference\n" +
	"2026-10-12,Bank,Groceries,84.30,Migros,,Equal 50/50,,receipt-0001.jpg\n" +
	"2026-10-13,Bank,Healthcare,120.00,Dentist,Timmy,,,receipt-0002.jpg\n"

// object is a JSON object with its members in this order.
func object(members ...any) *pyjson.Object {
	out := &pyjson.Object{}
	for i := 0; i < len(members); i += 2 {
		out.Set(members[i].(string), members[i+1])
	}
	return out
}

// byName sorts by casefold; Python's order of names that differ in case only is left to chance.
func byName(a, b string) int {
	return cmp.Or(cmp.Compare(pytext.Casefold(a), pytext.Casefold(b)), cmp.Compare(a, b))
}

// unique is each name once, sorted.
func unique(names []string) []string {
	slices.SortFunc(names, byName)
	return slices.Compact(names)
}

// Schema is a JSON Schema of the import file for this user, listing the names that are valid for them: the bytes Python
// answers.
func (s Service) Schema(ctx context.Context, me *auth.User) (out []byte, err error) {
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		out, err = schema(ctx, tx, me)
		return err
	})
	return out, err
}

func schema(ctx context.Context, tx *q.Queries, me *auth.User) ([]byte, error) {
	l, err := load(ctx, tx, me)
	if err != nil {
		return nil, err
	}
	// Each category once (the locked ones are known under several names); the schema uses the stored names
	seen := map[string]bool{}
	importable := []q.Category{}
	for _, key := range l.keys {
		c := l.categories[key]
		if !seen[c.ID] && c.SystemKey.String != seed.SettleUp {
			importable = append(importable, c)
		}
		seen[c.ID] = true
	}
	var accounts, owners, categories, children, splits, assets []string
	for _, a := range l.writable {
		accounts = append(accounts, a.Name.String)
		owners = append(owners, l.names[a.UserID.String])
	}
	for _, c := range importable {
		categories = append(categories, c.Name.String)
	}
	for _, c := range l.children {
		children = append(children, c.name)
	}
	for _, split := range l.splits {
		splits = append(splits, split.Name.String)
	}
	for _, a := range l.assets {
		assets = append(assets, a.Name.String)
	}
	properties := &pyjson.Object{}
	add := func(name string, property *pyjson.Object) { properties.Set(name, property) }
	// A field with nothing to choose from can't be used at all
	choice := func(name string, names []string, description string) {
		if len(names) > 0 {
			add(name, object("type", "string", "enum", unique(names), "description", description))
		}
	}
	add("date", object("type", "string", "pattern", `^\d{4}-\d{2}-\d{2}(T.+)?$`,
		"description", "Date of the purchase, YYYY-MM-DD (or ISO 8601 with time and offset)"))
	choice("account", accounts, "The account the money left (or arrived on)")
	choice("owner", owners, "Whose account it is; only needed when two accounts have the same name")
	choice("category", categories, "Category; it decides whether this is income or an expense (Transfer: see direction)")
	add("amount", object("type", "number", "exclusiveMinimum", 0, "description", "Amount in CHF, always positive"))
	choice("direction", []string{"in", "out"}, "For the category Transfer: out = money leaves this account, "+
		"in = it arrives. For an expense category, in = money back (a refund), which lowers that category's spending")
	add("description", object("type", "string", "maxLength", maxText, "description", "Shop or what was bought"))
	choice("for", children, "The child this expense was for")
	choice("shared", splits, "Split, if the cost is shared between the parents")
	choice("item", assets, "The investment this expense belongs to (purchase, repair, service)")
	add("reference", object("type", "string", "maxLength", maxText, "description",
		"Your own ID for the source, e.g. the receipt's file name; recognises repeated imports"))

	sorted := slices.Clone(importable)
	slices.SortStableFunc(sorted, func(a, b q.Category) int {
		return cmp.Compare(pytext.Casefold(a.Name.String), pytext.Casefold(b.Name.String))
	})
	types := &pyjson.Object{}
	for _, c := range sorted {
		types.Set(c.Name.String, c.Type.String)
	}
	rules, err := importrules.Load(ctx, tx)
	if err != nil {
		return nil, err
	}
	learnt := []any{}
	for _, r := range rules {
		learnt = append(learnt, object("contains", r.Text.String, "category", r.Category.Name.String))
	}
	return pyjson.Compact(object(
		"$schema", "https://json-schema.org/draft/2020-12/schema",
		"title", "Family Budget transaction import",
		"type", "object",
		"required", []string{"transactions"},
		"additionalProperties", false,
		// Lets a tool check that a credit doesn't land in an expense category
		"x-category-types", types,
		// Rules learnt in the import preview; the bank converter applies them to lines its own rules miss
		"x-rules", learnt,
		"properties", object("transactions", object(
			"type", "array", "maxItems", MaxRows,
			"items", object(
				"type", "object", "required", []string{"date", "account", "category", "amount"},
				"additionalProperties", false, "properties", properties,
			),
		)),
	)), nil
}
