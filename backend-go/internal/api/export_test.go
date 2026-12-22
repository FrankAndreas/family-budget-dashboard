package api_test

// tests/test_export.py and the export's test of test_performance.py: a ZIP of CSV files plus a README, limited to what
// the user can see.

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/csv"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/api"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

const exportPath = base + "/export/analysis.zip"

var exportHeaders = map[string]string{
	"members.csv":    "member_id,name,role,has_allowance,is_active",
	"categories.csv": "category_id,name,type",
	"accounts.csv":   "account_id,name,type,iban,owner_id,owner,balance",
	"transactions.csv": "transaction_id,date,account_id,account,owner_id,owner,category_id,category,category_type," +
		"amount,description,for_member_id,for_member,split_id,split,investment_id,investment,reference,investment_purchase",
	"shared_expense_shares.csv": "transaction_id,date,payer_id,payer,amount,member_id,member,percent,share",
	"settlements.csv":           "settlement_id,date,from_id,from,to_id,to,amount",
	"budgets.csv":               "budget_id,owner_id,owner,category_id,category,tag_id,tag,limit,period",
	"items.csv":                 "item_id,transaction_id,position,name,amount,category_id,category,person_id,person,tags",
	"tags.csv":                  "tag_id,name,icon",
	"article_rules.csv":         "rule_id,name,category_id,category,tag_ids,tags",
	"splits.csv":                "split_id,name,member_id,member,percent",
	"investments.csv": "investment_id,name,owner_id,owner,split_id,split,price,purchase_date,lifespan_years," +
		"age_years,replacement_due,monthly_set_aside,follow_up_costs,total_cost,cost_per_year,notes,tag_ids,tags," +
		"archived_on,kind,lease_rate,lease_months,lease_final,lease_end,monthly_load",
	"planned_costs.csv": "planned_cost_id,name,category_id,category,amount,frequency,due_month,next_due,monthly," +
		"owner_id,owner,split_id,split,notes",
	"bank_rows.csv": "bank_row_id,account_id,account,booked_on,valuta_on,text,amount,balance,transaction_id,reference",
	"wishes.csv": "wish_id,name,owner_id,owner,split_id,split,estimate,best_price,best_shop,best_url,best_checked," +
		"price,position,family_position,bought_on,notes",
}

type exportZip struct {
	t     testing.TB
	names []string
	files map[string]string
}

func exported(w *apitest.World, headers apitest.Headers) exportZip {
	w.T.Helper()
	r := w.Client(headers).Get(exportPath).Want(200)
	if got := r.Header.Get("Content-Type"); got != "application/zip" {
		w.T.Fatalf("content type %q", got)
	}
	return unzipped(w.T, r.Body)
}

func unzipped(t testing.TB, body []byte) exportZip {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	a := exportZip{t: t, files: map[string]string{}}
	for _, f := range z.File {
		reader, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		// As Python writes them: deflated, mode 0600, no extra field (no second timestamp)
		if f.Method != zip.Deflate || f.ExternalAttrs != 0o600<<16 || f.CreatorVersion>>8 != 3 || len(f.Extra) != 0 {
			t.Errorf("%s: %+v", f.Name, f.FileHeader)
		}
		a.names = append(a.names, f.Name)
		a.files[f.Name] = string(content)
	}
	return a
}

// rows are the file's rows as column: value.
func (a exportZip) rows(name string) []map[string]string {
	a.t.Helper()
	records, err := csv.NewReader(strings.NewReader(a.files[name])).ReadAll()
	if err != nil || len(records) == 0 {
		a.t.Fatalf("%s: %v", name, err)
	}
	out := []map[string]string{}
	for _, record := range records[1:] {
		row := map[string]string{}
		for i, column := range records[0] {
			row[column] = record[i]
		}
		out = append(out, row)
	}
	return out
}

func (a exportZip) one(name string) map[string]string {
	a.t.Helper()
	rows := a.rows(name)
	if len(rows) != 1 {
		a.t.Fatalf("%s: %v", name, rows)
	}
	return rows[0]
}

// column is one column of the file, sorted.
func (a exportZip) column(name, column string) []string {
	a.t.Helper()
	out := []string{}
	for _, row := range a.rows(name) {
		out = append(out, row[column])
	}
	slices.Sort(out)
	return out
}

func (a exportZip) want(name string, row map[string]string, want map[string]string) {
	a.t.Helper()
	for column, value := range want {
		if row[column] != value {
			a.t.Errorf("%s: %s is %q, want %q", name, column, row[column], value)
		}
	}
}

type exportFamily struct {
	w                      *apitest.World
	mum, dad               apitest.Headers
	mumID, dadID           string
	mumAccount, dadAccount string
	split                  string
}

func newExportFamily(t *testing.T) exportFamily {
	t.Helper()
	w := apitest.New(t)
	w.Clock.Set(time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC))
	f := exportFamily{w: w, mum: w.Register("mum", "PARENT").Headers, dad: w.Register("dad", "PARENT").Headers}
	w.RemoveFromHub("Admin")
	f.mumID, f.dadID = w.UserID(f.mum, "mum"), w.UserID(f.mum, "dad")
	f.mumAccount, f.dadAccount = w.CreateAccount(f.mum, "Mum bank"), w.CreateAccount(f.dad, "Dad bank")
	f.split = w.CreateSplit(f.mum, "Equal", map[string]int{f.mumID: 50, f.dadID: 50}).Want(200).JSON()["id"].(string)
	return f
}

func TestExportFilesAndHeaders(t *testing.T) {
	f := newExportFamily(t)
	a := exported(f.w, f.mum)
	// Python's order
	want := []string{"members.csv", "categories.csv", "accounts.csv", "transactions.csv", "bank_rows.csv",
		"shared_expense_shares.csv", "settlements.csv", "tags.csv", "article_rules.csv", "items.csv", "budgets.csv",
		"splits.csv", "investments.csv", "planned_costs.csv", "wishes.csv", "README.md"}
	if !slices.Equal(a.names, want) {
		t.Errorf("%v", a.names)
	}
	if got := slices.Sorted(maps.Keys(exportHeaders)); len(got)+1 != len(want) {
		t.Errorf("%v", got)
	}
	for name, header := range exportHeaders {
		if first, _, _ := strings.Cut(a.files[name], "\n"); first != header {
			t.Errorf("%s: %q", name, first)
		}
	}
	r := f.w.Client(f.mum).Get(exportPath).Want(200)
	if got := r.Header.Get("Content-Disposition"); got != `attachment; filename="budget-analysis-2026-10-14.zip"` {
		t.Errorf("%q", got)
	}
	if got := r.Header.Get("Content-Length"); got != strconv.Itoa(len(r.Body)) {
		t.Errorf("length %q of %d", got, len(r.Body))
	}
}

func TestExportReadmeNamesUserAndDate(t *testing.T) {
	f := newExportFamily(t)
	readme := exported(f.w, f.mum).files["README.md"]
	for _, want := range []string{"mum", "2026-10-14", "TRANSFER"} {
		if !strings.Contains(readme, want) {
			t.Errorf("no %q", want)
		}
	}
}

func TestExportOnlyWhatTheUserCanSee(t *testing.T) {
	f := newExportFamily(t)
	w := f.w
	groceries := w.CategoryID("Groceries")
	w.AddTransaction(f.mum, f.mumAccount, groceries, 10, M{"date": "2026-10-01T08:00:00Z"}).Want(200)
	w.AddTransaction(f.dad, f.dadAccount, groceries, 20, nil).Want(200)
	a := exported(w, f.mum)
	if got := a.column("accounts.csv", "name"); !slices.Equal(got, []string{"Mum bank"}) {
		t.Errorf("%v", got)
	}
	a.want("transactions.csv", a.one("transactions.csv"), map[string]string{"account": "Mum bank", "owner": "mum",
		"category": "Groceries", "category_type": "EXPENSE", "amount": "-10.0", "date": "2026-10-01T08:00:00Z"})

	share(w, f.dad, f.mumID, "VIEW").Want(200)
	a = exported(w, f.mum)
	if got := a.column("accounts.csv", "name"); !slices.Equal(got, []string{"Dad bank", "Mum bank"}) {
		t.Errorf("%v", got)
	}
	if got := a.rows("transactions.csv"); len(got) != 2 {
		t.Errorf("%v", got)
	}
}

// Security review 2026-11-07: a booking text from outside (a bank statement, a receipt read by the AI) must not run as a
// formula when the CSV is opened in a spreadsheet; amounts stay plain numbers for pandas.
func TestExportTextsThatWouldStartAFormulaStayText(t *testing.T) {
	f := newExportFamily(t)
	groceries := f.w.CategoryID("Groceries")
	for _, text := range []string{`=HYPERLINK("http://example.invalid")`, "+41 Coop", "-5% Rabatt", "@SUM(A1)", "Coop"} {
		f.w.AddTransaction(f.mum, f.mumAccount, groceries, 10, M{"description": text}).Want(200)
	}
	a := exported(f.w, f.mum)
	want := []string{`'=HYPERLINK("http://example.invalid")`, "'+41 Coop", "'-5% Rabatt", "'@SUM(A1)", "Coop"}
	slices.Sort(want)
	if got := a.column("transactions.csv", "description"); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	if got := slices.Compact(a.column("transactions.csv", "amount")); !slices.Equal(got, []string{"-10.0"}) {
		t.Errorf("%v", got)
	}
}

func (f exportFamily) teen() (apitest.Headers, string) {
	f.w.T.Helper()
	teen := f.w.Register("teen", "CHILD").Headers
	return teen, f.w.CreateAccount(teen, "Teen bank")
}

var parentsFiles = []string{"shared_expense_shares.csv", "settlements.csv", "splits.csv", "investments.csv",
	"planned_costs.csv"}

func TestExportChildGetsOwnDataAndEmptyCommonFiles(t *testing.T) {
	f := newExportFamily(t)
	teen, account := f.teen()
	f.w.AddTransaction(teen, account, f.w.CategoryID("Entertainment"), 5, nil).Want(200)
	a := exported(f.w, teen)
	if got := a.column("accounts.csv", "name"); !slices.Equal(got, []string{"Teen bank"}) {
		t.Errorf("%v", got)
	}
	a.one("transactions.csv")
	for _, name := range parentsFiles {
		if got := a.rows(name); len(got) != 0 {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestExportDependentChildRefused(t *testing.T) {
	f := newExportFamily(t)
	f.w.AddMember("timmy", f.mum)
	r := f.w.Client(apitest.Bearer(apitest.Token("timmy"))).Get(exportPath).Want(403)
	if r.Code() != "read_only_child" {
		t.Errorf("%s", r.Body)
	}
}

func TestExportPrivateChildHiddenFromParents(t *testing.T) {
	f := newExportFamily(t)
	teen, _ := f.teen()
	f.w.Client(teen).Patch(base+"/me/privacy", M{"privacy_enabled": true}).Want(200)
	a := exported(f.w, f.mum)
	if slices.Contains(a.column("members.csv", "name"), "teen") ||
		slices.Contains(a.column("accounts.csv", "name"), "Teen bank") {
		t.Errorf("%s%s", a.files["members.csv"], a.files["accounts.csv"])
	}
}

func TestExportSharedExpenseSharesAndSettlement(t *testing.T) {
	f := newExportFamily(t)
	expense := f.w.AddTransaction(f.mum, f.mumAccount, f.w.CategoryID("Groceries"), 100, M{"split_id": f.split}).
		Want(200).JSON()
	f.w.Client(f.dad).Post(base+"/settlements", M{"from_user_id": f.dadID, "to_user_id": f.mumID, "amount": 50,
		"from_account_id": f.dadAccount, "to_account_id": f.mumAccount}).Want(200)
	a := exported(f.w, f.mum)
	shares := a.rows("shared_expense_shares.csv")
	got := []string{}
	for _, s := range shares {
		got = append(got, s["member"]+" "+s["percent"]+" "+s["share"])
		a.want("shared_expense_shares.csv", s, map[string]string{"transaction_id": expense["id"].(string), "payer": "mum"})
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"dad 50 50.0", "mum 50 50.0"}) {
		t.Errorf("%v", got)
	}
	a.want("settlements.csv", a.one("settlements.csv"), map[string]string{"from": "dad", "to": "mum", "amount": "50.0"})
	shared := []map[string]string{}
	for _, row := range a.rows("transactions.csv") {
		if row["category"] == "Settle up" && row["category_type"] != "TRANSFER" {
			t.Errorf("%v", row)
		}
		if row["split"] != "" {
			shared = append(shared, row)
		}
	}
	if !slices.Contains(a.column("transactions.csv", "category"), "Settle up") || len(shared) != 1 ||
		shared[0]["split"] != "Equal" {
		t.Errorf("%s", a.files["transactions.csv"])
	}
	got = []string{}
	for _, s := range a.rows("splits.csv") {
		got = append(got, s["name"]+" "+s["member"]+" "+s["percent"])
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"Equal dad 50", "Equal mum 50"}) {
		t.Errorf("%v", got)
	}
}

func TestExportInvestmentsAndPlannedCosts(t *testing.T) {
	f := newExportFamily(t)
	w := f.w
	mobility := newTag(w, f.mum, "Mobility")
	car := addAsset(w, f.mum, M{"name": "Car", "price": 24000, "purchase_date": "2022-10-14", "lifespan_years": 8,
		"split_id": f.split, "tag_ids": []string{mobility}}).Want(200).JSON()["id"].(string)
	w.AddTransaction(f.mum, f.mumAccount, w.CategoryID("Transportation"), 600, M{"asset_id": car}).Want(200)
	w.Client(f.mum).Post(assetsPath+"/"+car+"/archive", M{"archived_on": "2026-10-14"}).Want(200)
	addCost(w, f.mum, M{"owner_id": f.mumID}).Want(200)
	a := exported(w, f.mum)
	a.want("investments.csv", a.one("investments.csv"), map[string]string{"split": "Equal", "tags": "Mobility",
		"archived_on": "2026-10-14", "kind": "PURCHASE", "lease_end": "", "age_years": "4.0",
		"replacement_due": "2030-10-14", "follow_up_costs": "600.0", "total_cost": "24600.0"})
	linked := []string{}
	for _, row := range a.rows("transactions.csv") {
		if row["investment"] != "" {
			linked = append(linked, row["investment"]+" "+row["investment_purchase"])
		}
	}
	if !slices.Equal(linked, []string{"Car False"}) {
		t.Errorf("%v", linked)
	}
	a.want("planned_costs.csv", a.one("planned_costs.csv"),
		map[string]string{"name": "Insurance", "owner": "mum", "next_due": "2027-01-01", "monthly": "100.0"})
	// Dad can't see mum's personal bill
	if got := exported(w, f.dad).rows("planned_costs.csv"); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

func TestExportWishesFollowVisibility(t *testing.T) {
	w := apitest.New(t)
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	w.Client(mum).Post(wishesPath, M{"name": "Bike", "owner_id": w.UserID(mum, "mum"), "estimate": 800}).Want(200)
	w.Client(dad).Post(wishesPath, M{"name": "Drill", "owner_id": w.UserID(dad, "dad")}).Want(200)
	a := exported(w, mum)
	a.want("wishes.csv", a.one("wishes.csv"), map[string]string{"name": "Bike", "price": "800.0"})
}

func TestExportItemsAndTagsInTheZip(t *testing.T) {
	w := apitest.New(t)
	admin := w.AdminHeaders()
	velo := w.Client(admin).Post(base+"/tags", M{"name": "Velo", "icon": "🚲"}).Want(200).JSON()["id"].(string)
	sport := newTag(w, admin, "Sport")
	mum := w.Register("mum", "PARENT").Headers
	me := w.UserID(mum, "mum")
	receipt := w.Client(mum).Post(base+"/transactions", M{"account_id": w.CreateAccount(mum, "Bank"), "items": []M{
		{"name": "Brot", "amount": 3.5, "category_id": w.CategoryID("Groceries")},
		{"name": "Velo-Hose", "amount": 79.9, "category_id": w.CategoryID("Clothing"), "person_id": me,
			"tag_ids": []string{velo, sport}},
	}}).Want(200).JSON()["id"].(string)
	addBudget(w, mum, M{"tag_id": velo, "limit": 4000, "period": "YEARLY"}).Want(200)
	a := exported(w, mum)
	got := [][]string{}
	for _, i := range a.rows("items.csv") {
		got = append(got, []string{i["transaction_id"], i["position"], i["name"], i["amount"], i["category"], i["person"],
			i["tags"]})
	}
	want := [][]string{{receipt, "0", "Brot", "3.5", "Groceries", "", ""},
		{receipt, "1", "Velo-Hose", "79.9", "Clothing", "mum", "Sport;Velo"}}
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("%v", got)
	}
	icons := map[string]string{}
	for _, tag := range a.rows("tags.csv") {
		icons[tag["name"]] = tag["icon"]
	}
	if !maps.Equal(icons, map[string]string{"Velo": "🚲", "Sport": ""}) {
		t.Errorf("%v", icons)
	}
	if got := a.rows("budgets.csv"); got[0]["tag"] != "Velo" {
		t.Errorf("%v", got)
	}
	readme := a.files["README.md"]
	if !strings.Contains(readme, "`items.csv`") || !strings.Contains(readme, "`tags.csv`") {
		t.Error("the README misses a file")
	}
	// Someone who can't see mum's accounts doesn't get her items
	dad := w.Register("dad", "PARENT").Headers
	if got := exported(w, dad).rows("items.csv"); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

func TestExportBankRowsInTheZip(t *testing.T) {
	f := newExportFamily(t)
	// Invented text (the repository is public)
	household := ibanAccount(f.w, f.mum, "Household", householdCH)
	bankRun(f.w, f.mum, bankFile(bankCSVLine("Einkauf TWINT Muster", "-84.30", "2026-09-05", "", "915.70"))).Want(200)
	a := exported(f.w, f.mum)
	row := a.one("bank_rows.csv")
	a.want("bank_rows.csv", row, map[string]string{"account_id": household, "account": "Household",
		"booked_on": "2026-09-05", "valuta_on": "2026-09-05", "text": "Einkauf TWINT Muster", "amount": "-84.3",
		"balance": "915.7"})
	bookings := []map[string]string{}
	for _, t := range a.rows("transactions.csv") {
		if t["account"] == "Household" {
			bookings = append(bookings, t)
		}
	}
	if len(bookings) != 1 || !strings.HasPrefix(bookings[0]["reference"], "bank:") {
		f.w.T.Fatal(bookings)
	}
	a.want("bank_rows.csv", row, map[string]string{
		"transaction_id": bookings[0]["transaction_id"], "reference": bookings[0]["reference"]})
	// Dad can't see mum's accounts, so not their bank lines either
	if got := exported(f.w, f.dad).rows("bank_rows.csv"); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

func TestExportUsesThePersonsLanguage(t *testing.T) {
	w := apitest.New(t)
	names := exported(w, german(w, "mum")).column("categories.csv", "name")
	if !slices.Contains(names, "Lebensmittel") || !slices.Contains(names, "Unsortiert") || slices.Contains(names, "Groceries") {
		t.Errorf("%v", names)
	}
}

func TestExportHasIBAN(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	w.Client(mum).Post(base+"/accounts", M{"name": "Bank", "type": "BANK", "iban": iban}).Want(200)
	if got := exported(w, mum).rows("accounts.csv"); got[0]["iban"] != iban {
		t.Errorf("%v", got)
	}
}

// Performance review 2026-11-08: the export doesn't ask the database once per booking.
func TestExportQueriesDontGrow(t *testing.T) {
	var counted *sql.DB
	w := apitest.New(t, func(deps *api.Deps) {
		path, _ := strings.CutPrefix(deps.Settings.DatabaseURL, "sqlite:///")
		conn, err := sql.Open("sqlite3-counted", "file:"+path+"?_foreign_keys=on&_busy_timeout=5000&_txlock=immediate")
		if err != nil {
			t.Fatal(err)
		}
		conn.SetMaxOpenConns(1)
		counted, deps.DB = conn, conn
	})
	t.Cleanup(func() { counted.Close() })
	tag := newTag(w, w.AdminHeaders(), "Velo")
	mum := w.Register("mum", "PARENT").Headers
	w.Register("dad", "PARENT")
	ids := userIDs(w, mum)
	split := w.CreateSplit(mum, "Halb", map[string]int{ids["mum"]: 50, ids["dad"]: 50, ids["Admin"]: 0}).Want(200).JSON()["id"]
	account := w.CreateAccount(mum, "Bank")
	add := func(count int) {
		t.Helper()
		for n := range count {
			item := M{"name": "Brot " + strconv.Itoa(n), "amount": 3.5, "category_id": w.CategoryID("Groceries"),
				"tag_ids": []string{tag}}
			w.Client(mum).Post(base+"/transactions", M{"account_id": account, "items": []M{item, item}}).Want(200)
			w.AddTransaction(mum, account, w.CategoryID("Groceries"), 10, M{"split_id": split}).Want(200)
		}
	}
	queries := func() int64 {
		t.Helper()
		before := queriesRun.Load()
		w.Client(mum).Get(exportPath).Want(200)
		return queriesRun.Load() - before
	}
	add(3)
	few := queries()
	add(20)
	if got := queries(); got != few || few == 0 {
		t.Errorf("%d queries for 6 bookings, %d for 46", few, got)
	}
}
