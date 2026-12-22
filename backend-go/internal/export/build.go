// Package export is export_api.py: a ZIP of CSV files plus a README for analysis, limited to what the person can see in
// the app. Build reads everything in the caller's transaction; Write makes the ZIP from it, without the database.
package export

import (
	"cmp"
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"slices"
	"strings"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/amounts"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/assets"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/common"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/finance"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ownership"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/plannedcosts"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/wishes"
)

// readme is export_readme.md, with {user} and {date} to fill in.
//
//go:embed export_readme.md
var readme string

// File is one file of the export: a CSV file of Header and Rows, or (without a header) the Text.
type File struct {
	Name   string
	Header []string
	Rows   func(yield func([]any) bool)
	Text   string
}

func text(s sql.NullString) any {
	if !s.Valid {
		return nil
	}
	return s.String
}

func francs(n sql.NullInt64) any {
	if !n.Valid {
		return nil
	}
	return money.FromStored(n.Int64)
}

func whole(n sql.NullInt64) any {
	if !n.Valid {
		return nil
	}
	return n.Int64
}

func truth(b sql.NullBool) any {
	if !b.Valid {
		return nil
	}
	return b.Bool
}

func moment(t stored.NullTime) any {
	if !t.Valid {
		return nil
	}
	return t.V.Time
}

func day(d stored.NullDate) any {
	if !d.Valid {
		return nil
	}
	return d.V
}

func optionalDay(d *stored.Date) any {
	if d == nil {
		return nil
	}
	return *d
}

func csvFile(name, header string, rows func(yield func([]any) bool)) File {
	return File{Name: name, Header: strings.Split(header, ","), Rows: rows}
}

// each makes the rows of a CSV file from the items, one row per item.
func each[T any](items []T, row func(T) []any) func(func([]any) bool) {
	return func(yield func([]any) bool) {
		for _, item := range items {
			if !yield(row(item)) {
				return
			}
		}
	}
}

func listed(rows [][]any) func(func([]any) bool) {
	return each(rows, func(row []any) []any { return row })
}

// data is what the export reads of the database, and the names it shows with the ids.
type data struct {
	ctx        context.Context
	tx         *q.Queries
	me         *auth.User
	names      map[string]sql.NullString
	categories map[string]q.Category
	tags       map[string]q.Tag
	splits     []q.Split
}

// name is the person's name, empty for nobody.
func (d *data) name(id sql.NullString) any {
	if id.String == "" {
		return nil
	}
	return text(d.names[id.String])
}

func (d *data) splitName(id sql.NullString) any {
	i := slices.IndexFunc(d.splits, func(s q.Split) bool { return id.Valid && s.ID == id.String })
	if i < 0 {
		return nil
	}
	return text(d.splits[i].Name)
}

func (d *data) categoryNameOf(c q.Category) string {
	return i18n.CategoryName(i18n.Of(d.ctx), i18n.Category{
		Name: c.Name.String, SystemKey: c.SystemKey.String, DefaultKey: c.DefaultKey.String,
	})
}

func (d *data) categoryName(id sql.NullString) any {
	c, ok := d.categories[id.String]
	if !id.Valid || !ok {
		return nil
	}
	return d.categoryNameOf(c)
}

// Build reads what me can see and returns the export's files, in their order.
func Build(ctx context.Context, tx *q.Queries, me *auth.User, today stored.Date) ([]File, error) {
	d := &data{
		ctx: ctx, tx: tx, me: me,
		names: map[string]sql.NullString{}, categories: map[string]q.Category{}, tags: map[string]q.Tag{},
	}
	users, err := tx.AllUsers(ctx)
	if err != nil {
		return nil, err
	}
	var visible []sql.NullString
	var members [][]any
	for _, row := range users {
		d.names[row.ID] = row.Username
		u := auth.FromRow(row)
		level, err := privacy.Access(ctx, tx, me, u)
		if err != nil {
			return nil, err
		}
		if level != privacy.None {
			visible = append(visible, sql.NullString{String: u.ID, Valid: true})
		}
		if privacy.CanList(me, u) {
			members = append(members, []any{
				row.ID, text(row.Username), text(row.Role), truth(row.HasAllowance), truth(row.IsActive),
			})
		}
	}
	categories, err := tx.Categories(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range categories {
		d.categories[c.ID] = c
	}
	if d.splits, err = tx.AllSplits(ctx); err != nil {
		return nil, err
	}
	tags, err := tx.Tags(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range tags {
		d.tags[t.ID] = t
	}

	files := []File{
		csvFile("members.csv", "member_id,name,role,has_allowance,is_active", listed(members)),
		csvFile("categories.csv", "category_id,name,type", each(categories, func(c q.Category) []any {
			return []any{c.ID, d.categoryNameOf(c), text(c.Type)}
		})),
	}
	booked, err := d.bookings(visible)
	if err != nil {
		return nil, err
	}
	shared, err := d.common(tags)
	if err != nil {
		return nil, err
	}
	rules, err := d.rules()
	if err != nil {
		return nil, err
	}
	files = append(files, booked.accounts, booked.transactions, booked.bankRows, shared.shares, shared.settlements,
		shared.tags, rules, booked.items, booked.budgets, shared.splits)
	planned, err := d.planned(today)
	if err != nil {
		return nil, err
	}
	files = append(files, planned...)
	filled := strings.NewReplacer("{user}", me.Username, "{date}", today.Format("2006-01-02")).Replace(readme)
	return append(files, File{Name: "README.md", Text: filled}), nil
}

type bookingFiles struct{ accounts, transactions, bankRows, items, budgets File }

type commonFiles struct{ shares, settlements, tags, splits File }

// bookings are the accounts the person sees, with their bookings, receipt items, bank lines and budgets.
func (d *data) bookings(visible []sql.NullString) (bookingFiles, error) {
	var none bookingFiles
	ctx, tx := d.ctx, d.tx
	accounts, err := tx.AccountsOfUsers(ctx, visible)
	if err != nil {
		return none, err
	}
	byID := map[string]q.Account{}
	var ids []string
	var nullable []sql.NullString
	var accountRows [][]any
	for _, a := range accounts {
		byID[a.ID] = a
		ids = append(ids, a.ID)
		nullable = append(nullable, sql.NullString{String: a.ID, Valid: true})
		balance, err := tx.AccountBalance(ctx, sql.NullString{String: a.ID, Valid: true})
		if err != nil {
			return none, err
		}
		accountRows = append(accountRows, []any{
			a.ID, text(a.Name), text(a.Type), text(a.Iban), text(a.UserID), d.name(a.UserID), money.FromStored(balance),
		})
	}
	// A family has a few accounts: one query, which keeps Python's order of equal dates
	transactions, err := tx.TransactionsOfAccountsByDate(ctx, nullable)
	if err != nil {
		return none, err
	}
	assetRows, err := tx.Assets(ctx)
	if err != nil {
		return none, err
	}
	assetNames := map[string]sql.NullString{}
	for _, a := range assetRows {
		assetNames[a.ID] = a.Name
	}
	items := map[string][]q.TransactionItem{}
	itemTags := map[string][]string{}
	for part := range slices.Chunk(transactions, db.Chunk) {
		of := make([]string, len(part))
		for i, t := range part {
			of[i] = t.ID
		}
		found, err := tx.ItemsOfTransactions(ctx, of)
		if err != nil {
			return none, err
		}
		for _, item := range found {
			items[item.TransactionID] = append(items[item.TransactionID], item)
		}
		links, err := tx.ItemTagsOfTransactions(ctx, of)
		if err != nil {
			return none, err
		}
		for _, l := range links {
			itemTags[l.ItemID] = append(itemTags[l.ItemID], d.tags[l.TagID].Name)
		}
	}
	bankRows, err := tx.BankRowsOfAccounts(ctx, ids)
	if err != nil {
		return none, err
	}
	budgets, err := tx.BudgetsOfUsers(ctx, visible)
	if err != nil {
		return none, err
	}
	return bookingFiles{
		accounts: csvFile("accounts.csv", "account_id,name,type,iban,owner_id,owner,balance", listed(accountRows)),
		transactions: csvFile("transactions.csv",
			"transaction_id,date,account_id,account,owner_id,owner,category_id,category,category_type,amount,description,"+
				"for_member_id,for_member,split_id,split,investment_id,investment,reference,investment_purchase",
			each(transactions, func(t q.Transaction) []any {
				account := byID[t.AccountID.String]
				category := d.categories[t.CategoryID.String]
				var asset any
				if t.AssetID.String != "" {
					asset = text(assetNames[t.AssetID.String])
				}
				return []any{
					t.ID, moment(t.Date), account.ID, text(account.Name), text(account.UserID), d.name(account.UserID),
					text(t.CategoryID), d.categoryName(t.CategoryID), text(category.Type), francs(t.Amount),
					text(t.Description), text(t.MemberID), d.name(t.MemberID), text(t.SplitID), d.splitName(t.SplitID),
					text(t.AssetID), asset, text(t.Reference), t.AssetPurchase,
				}
			})),
		bankRows: csvFile("bank_rows.csv",
			"bank_row_id,account_id,account,booked_on,valuta_on,text,amount,balance,transaction_id,reference",
			each(bankRows, func(r q.BankRow) []any {
				return []any{
					r.ID, r.AccountID, text(byID[r.AccountID].Name), r.BookedOn, day(r.ValutaOn), r.Text,
					money.FromStored(r.Amount), francs(r.Balance), text(r.TransactionID), r.Reference,
				}
			})),
		items: csvFile("items.csv", "item_id,transaction_id,position,name,amount,category_id,category,person_id,person,tags",
			func(yield func([]any) bool) {
				for _, t := range transactions {
					for _, i := range items[t.ID] {
						// Sorted by name already (the query)
						row := []any{
							i.ID, t.ID, i.Position, i.Name, money.FromStored(i.Amount), i.CategoryID,
							d.categoryName(sql.NullString{String: i.CategoryID, Valid: true}), text(i.PersonID),
							d.name(i.PersonID), strings.Join(itemTags[i.ID], ";"),
						}
						if !yield(row) {
							return
						}
					}
				}
			}),
		budgets: csvFile("budgets.csv", "budget_id,owner_id,owner,category_id,category,tag_id,tag,limit,period",
			each(budgets, func(b q.Budget) []any {
				var tag any
				if t, ok := d.tags[b.TagID.String]; ok && b.TagID.Valid {
					tag = t.Name
				}
				return []any{
					b.ID, text(b.UserID), d.name(b.UserID), text(b.CategoryID), d.categoryName(b.CategoryID),
					text(b.TagID), tag, francs(b.Limit), text(b.Period),
				}
			})),
	}, nil
}

// common is the common budget (parents only, else headers alone) and the tags.
func (d *data) common(all []q.Tag) (commonFiles, error) {
	var none commonFiles
	ctx, tx := d.ctx, d.tx
	var shared []q.SharedTransactionsRow
	var settlements []q.Settlement
	var splits []q.Split
	if d.me.IsParent() {
		var err error
		if shared, err = common.SharedTransactions(ctx, tx, common.NoLimit); err != nil {
			return none, err
		}
		// The oldest first
		slices.Reverse(shared)
		if settlements, err = tx.SettlementsOldestFirst(ctx); err != nil {
			return none, err
		}
		splits = d.splits
	}
	tags := slices.Clone(all)
	slices.SortStableFunc(tags, func(a, b q.Tag) int { return cmp.Compare(a.Name, b.Name) })
	return commonFiles{
		shares: csvFile("shared_expense_shares.csv", "transaction_id,date,payer_id,payer,amount,member_id,member,percent,share",
			func(yield func([]any) bool) {
				for _, row := range shared {
					t := row.Transaction
					amount := amounts.Cost(money.FromStored(t.Amount.Int64))
					percents := t.SplitShares.V
					parts := finance.SplitAmount(amount, percents)
					for _, p := range percents {
						member := sql.NullString{String: p.UserID, Valid: true}
						if !yield([]any{
							t.ID, moment(t.Date), text(row.PayerID), d.name(row.PayerID), amount, p.UserID, d.name(member),
							p.Percent, parts.Of(p.UserID),
						}) {
							return
						}
					}
				}
			}),
		settlements: csvFile("settlements.csv", "settlement_id,date,from_id,from,to_id,to,amount",
			each(settlements, func(s q.Settlement) []any {
				return []any{
					s.ID, moment(s.Date), text(s.FromUserID), d.name(s.FromUserID), text(s.ToUserID), d.name(s.ToUserID),
					francs(s.Amount),
				}
			})),
		tags: csvFile("tags.csv", "tag_id,name,icon", each(tags, func(t q.Tag) []any {
			return []any{t.ID, t.Name, text(t.Icon)}
		})),
		splits: csvFile("splits.csv", "split_id,name,member_id,member,percent", func(yield func([]any) bool) {
			for _, s := range splits {
				for _, p := range s.Shares.V {
					member := sql.NullString{String: p.UserID, Valid: true}
					if !yield([]any{s.ID, text(s.Name), p.UserID, d.name(member), p.Percent}) {
						return
					}
				}
			}
		}),
	}, nil
}

// rules are what receipt articles are booked as; parents' rules, like the import rules.
func (d *data) rules() (File, error) {
	var rules []q.ArticleRule
	tagIDs := map[string][]string{}
	if d.me.IsParent() {
		var err error
		if rules, err = d.tx.ArticleRules(d.ctx); err != nil {
			return File{}, err
		}
		links, err := d.tx.ArticleRuleTags(d.ctx)
		if err != nil {
			return File{}, err
		}
		for _, l := range links {
			tagIDs[l.RuleID] = append(tagIDs[l.RuleID], l.TagID)
		}
		slices.SortStableFunc(rules, func(a, b q.ArticleRule) int {
			return cmp.Compare(pytext.Casefold(a.Name), pytext.Casefold(b.Name))
		})
	}
	return csvFile("article_rules.csv", "rule_id,name,category_id,category,tag_ids,tags",
		each(rules, func(r q.ArticleRule) []any {
			names := make([]string, len(tagIDs[r.ID]))
			for i, id := range tagIDs[r.ID] {
				names[i] = d.tags[id].Name
			}
			return []any{
				r.ID, r.Name, r.CategoryID, d.categoryName(sql.NullString{String: r.CategoryID, Valid: true}),
				strings.Join(tagIDs[r.ID], ";"), strings.Join(names, ";"),
			}
		})), nil
}

// planned are the investments, planned costs and wishes, with what is calculated from them.
func (d *data) planned(today stored.Date) ([]File, error) {
	ctx, tx, me := d.ctx, d.tx, d.me
	var investments, costs, wished [][]any
	var owned []q.Asset
	var bills []q.PlannedCost
	if me.IsParent() {
		var err error
		if owned, err = tx.Assets(ctx); err != nil {
			return nil, err
		}
		if bills, err = tx.PlannedCosts(ctx); err != nil {
			return nil, err
		}
	}
	for _, a := range owned {
		ok, err := ownership.Visible(ctx, tx, me, a.OwnerID.String, a.SplitID.String, false)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		out, err := assets.Out(ctx, tx, a, today)
		if err != nil {
			return nil, err
		}
		names := make([]string, len(out.TagIDs))
		for i, id := range out.TagIDs {
			names[i] = d.tags[id].Name
		}
		price := money.FromStored(a.Price.Int64)
		investments = append(investments, []any{
			a.ID, text(a.Name), text(a.OwnerID), d.name(a.OwnerID), text(a.SplitID), d.splitName(a.SplitID), price,
			day(a.PurchaseDate), whole(a.LifespanYears), out.AgeYears, out.ReplacementDue, out.MonthlySetAside,
			money.Cents(out.TotalCost - price), out.TotalCost, out.CostPerYear, text(a.Notes),
			strings.Join(out.TagIDs, ";"), strings.Join(names, ";"), day(a.ArchivedOn), a.Kind, francs(a.LeaseRate),
			whole(a.LeaseMonths), francs(a.LeaseFinal), optionalDay(out.LeaseEnd), out.MonthlyLoad,
		})
	}
	for _, c := range bills {
		ok, err := ownership.Visible(ctx, tx, me, c.OwnerID.String, c.SplitID.String, false)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if !c.Frequency.Valid || !c.Amount.Valid {
			return nil, errors.New("a planned cost without amount or frequency")
		}
		out, err := plannedcosts.Out(ctx, tx, c, today)
		if err != nil {
			return nil, err
		}
		costs = append(costs, []any{
			c.ID, text(c.Name), text(c.CategoryID), d.categoryName(c.CategoryID), francs(c.Amount), text(c.Frequency),
			whole(c.DueMonth), optionalDay(out.NextDue), out.Monthly, text(c.OwnerID), d.name(c.OwnerID), text(c.SplitID),
			d.splitName(c.SplitID), text(c.Notes),
		})
	}
	visible, err := wishes.Visible(ctx, tx, me)
	if err != nil {
		return nil, err
	}
	for _, w := range visible {
		out, err := wishes.Out(ctx, tx, me, w)
		if err != nil {
			return nil, err
		}
		var price any
		if out.Price != nil {
			price = *out.Price
		}
		wished = append(wished, []any{
			w.ID, text(w.Name), text(w.OwnerID), d.name(w.OwnerID), text(w.SplitID), d.splitName(w.SplitID),
			francs(w.Estimate), francs(w.BestPrice), text(w.BestShop), text(w.BestUrl), day(w.BestChecked), price,
			whole(w.Position), whole(w.FamilyPosition), day(w.BoughtOn), text(w.Notes),
		})
	}
	return []File{
		csvFile("investments.csv",
			"investment_id,name,owner_id,owner,split_id,split,price,purchase_date,lifespan_years,age_years,replacement_due,"+
				"monthly_set_aside,follow_up_costs,total_cost,cost_per_year,notes,tag_ids,tags,archived_on,kind,lease_rate,"+
				"lease_months,lease_final,lease_end,monthly_load", listed(investments)),
		csvFile("planned_costs.csv",
			"planned_cost_id,name,category_id,category,amount,frequency,due_month,next_due,monthly,"+
				"owner_id,owner,split_id,split,notes", listed(costs)),
		csvFile("wishes.csv",
			"wish_id,name,owner_id,owner,split_id,split,estimate,best_price,best_shop,best_url,best_checked,price,"+
				"position,family_position,bought_on,notes", listed(wished)),
	}, nil
}
