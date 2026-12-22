package api_test

// tests/test_common.py: shared expenses, who owes whom, settling up (its tests of splits alone are in splits_test.go).

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

// commonSetup is test_common.py's fixture "setup".
type commonSetup struct {
	commonParents
	mumAccount, dadAccount, groceries, equal, income70 string
}

func newCommonSetup(t *testing.T) commonSetup {
	t.Helper()
	p := twoCommonParents(t)
	id := func(name string, mum int) string {
		return p.w.CreateSplit(p.mum, name, p.halves(mum)).Want(200).JSON()["id"].(string)
	}
	return commonSetup{
		commonParents: p, mumAccount: p.w.CreateAccount(p.mum, "Mum bank"),
		dadAccount: p.w.CreateAccount(p.dad, "Dad bank"), groceries: p.w.CategoryID("Groceries"),
		equal: id("Equal", 50), income70: id("By income", 70),
	}
}

// shared books an amount of groceries, shared by the split, on the payer's account.
func (s commonSetup) shared(amount float64, split string, payer string, extra ...M) *apitest.Response {
	s.w.T.Helper()
	headers, account := s.mum, s.mumAccount
	if payer == "dad" {
		headers, account = s.dad, s.dadAccount
	}
	body := M{"split_id": split}
	for _, more := range extra {
		for k, v := range more {
			body[k] = v
		}
	}
	return s.w.AddTransaction(headers, account, s.groceries, amount, body)
}

func (s commonSetup) settle(headers apitest.Headers, amount float64, dadAccount string) *apitest.Response {
	s.w.T.Helper()
	return s.w.Client(headers).Post(base+"/settlements", M{
		"from_user_id": s.dadID, "to_user_id": s.mumID, "amount": amount, "from_account_id": dadAccount,
		"to_account_id": s.mumAccount,
	})
}

func (s commonSetup) wantBalance(headers apitest.Headers, user string, want float64) {
	s.w.T.Helper()
	if got := s.w.BalanceOf(headers, user); got != want {
		s.w.T.Errorf("balance %v, want %v", got, want)
	}
}

func firstBalance(w *apitest.World, headers apitest.Headers) any {
	w.T.Helper()
	return w.Client(headers).Get(base + "/accounts").Want(200).List()[0]["balance"]
}

func TestSharedExpenseBalance(t *testing.T) {
	s := newCommonSetup(t)
	paid := s.shared(100, s.equal, "mum").Want(200).JSON()
	if !reflect.DeepEqual(paid["split_shares"], map[string]any{s.mumID: 50.0, s.dadID: 50.0}) {
		t.Errorf("%v", paid["split_shares"])
	}
	// Mum's account drops by the full amount
	if got := firstBalance(s.w, s.mum); got != -100.0 {
		t.Errorf("%v", got)
	}
	s.shared(40, s.income70, "dad").Want(200)
	s.wantBalance(s.mum, s.mumID, 22)
	s.wantBalance(s.dad, s.dadID, -22)
}

func TestEditingSplitKeepsPastBalances(t *testing.T) {
	s := newCommonSetup(t)
	s.shared(100, s.equal, "mum").Want(200)
	s.w.Client(s.mum).Put(splits+"/"+s.equal, M{"name": "Equal", "shares": s.halves(90)}).Want(200)
	s.wantBalance(s.mum, s.mumID, 50)
}

func TestSharedExpenseRules(t *testing.T) {
	s := newCommonSetup(t)
	w := s.w
	salary := w.CategoryID("Salary")
	w.AddTransaction(s.mum, s.mumAccount, salary, 100, M{"split_id": s.equal}).Want(400)
	w.AddTransaction(s.mum, s.mumAccount, s.groceries, 5, M{"split_id": "nope"}).Want(400)
	teen := w.Register("teen", "CHILD").Headers
	teenAccount := w.CreateAccount(teen, "Teen bank")
	w.AddTransaction(teen, teenAccount, s.groceries, 5, M{"split_id": s.equal}).Want(400)
	// Editing a shared expense into income is refused too
	expense := s.shared(10, s.equal, "mum").Want(200).JSON()
	putTx(w, s.mum, expense["id"], M{"category_id": salary}).Want(400)
}

func TestUnsharingAndDeletingUpdateBalance(t *testing.T) {
	s := newCommonSetup(t)
	id := s.shared(100, s.equal, "mum").Want(200).JSON()["id"]
	putTx(s.w, s.mum, id, M{"split_id": s.income70}).Want(200)
	s.wantBalance(s.mum, s.mumID, 30)
	putTx(s.w, s.mum, id, M{"split_id": nil}).Want(200)
	s.wantBalance(s.mum, s.mumID, 0)
	putTx(s.w, s.mum, id, M{"split_id": s.equal}).Want(200)
	deleteTx(s.w, s.mum, id).Want(200)
	s.wantBalance(s.mum, s.mumID, 0)
}

func TestSharedExpensesVisibleToBothParents(t *testing.T) {
	s := newCommonSetup(t)
	s.shared(100, s.equal, "mum", M{"description": "Migros"}).Want(200)
	rows := s.w.Client(s.dad).Get(base + "/common/expenses").Want(200).List()
	if len(rows) != 1 {
		t.Fatalf("%v", rows)
	}
	if rows[0]["description"] != "Migros" || rows[0]["payer_id"] != s.mumID || rows[0]["amount"] != 100.0 ||
		rows[0]["split_name"] != "Equal" {
		t.Errorf("%v", rows[0])
	}
	if !reflect.DeepEqual(rows[0]["shares"], map[string]any{s.mumID: 50.0, s.dadID: 50.0}) {
		t.Errorf("%v", rows[0]["shares"])
	}
	// Dad still can't open Mum's account
	s.w.Client(s.dad).Get(base + "/accounts/" + s.mumAccount + "/transactions").Want(403)
}

func TestThreeParents(t *testing.T) {
	s := newCommonSetup(t)
	s.shared(90, s.equal, "mum").Want(200)
	s.w.Register("grandma", "PARENT")
	s.wantBalance(s.mum, s.w.UserID(s.mum, "grandma"), 0)
	s.wantBalance(s.mum, s.mumID, 45)
}

func TestDeletedSplitKeepsBalance(t *testing.T) {
	s := newCommonSetup(t)
	id := s.shared(100, s.equal, "mum").Want(200).JSON()["id"]
	s.w.Client(s.mum).Delete(splits + "/" + s.equal).Want(200)
	s.wantBalance(s.mum, s.mumID, 50)
	// Still a shared expense, with the percentages it was booked with; the deleted split is no longer named
	listed := []map[string]any{}
	for _, e := range s.w.Client(s.mum).Get(base + "/common/expenses").Want(200).List() {
		if e["transaction_id"] == id {
			listed = append(listed, e)
		}
	}
	if len(listed) != 1 || listed[0]["split_name"] != nil || listed[0]["amount"] != 100.0 {
		t.Errorf("%v", listed)
	}
	putTx(s.w, s.mum, id, M{"description": "Coop"}).Want(200)
}

func TestSettleUp(t *testing.T) {
	s := newCommonSetup(t)
	s.shared(100, s.equal, "mum").Want(200)
	s.settle(s.dad, 50, s.dadAccount).Want(200)
	s.wantBalance(s.mum, s.mumID, 0)
	for _, headers := range []apitest.Headers{s.mum, s.dad} {
		if got := firstBalance(s.w, headers); got != -50.0 {
			t.Errorf("%v", got)
		}
	}
	settled := s.w.Client(s.mum).Get(base + "/settlements").Want(200).List()
	if len(settled) != 1 || settled[0]["amount"] != 50.0 {
		t.Errorf("%v", settled)
	}
	// The transfer can't be deleted on its own (it would unbalance the settlement)
	var transfer any
	for _, b := range listedTx(s.w, s.mum, s.mumAccount, "") {
		if b["description"] == "Settle up" {
			transfer = b["id"]
		}
	}
	deleteTx(s.w, s.mum, transfer).Want(400)
}

func TestDeleteSettlementUndoesIt(t *testing.T) {
	s := newCommonSetup(t)
	s.shared(100, s.equal, "mum").Want(200)
	id := s.settle(s.mum, 50, s.dadAccount).Want(200).JSON()["id"].(string)
	s.w.Client(s.mum).Delete(base + "/settlements/" + id).Want(200)
	s.wantBalance(s.mum, s.mumID, 50)
	if got := firstBalance(s.w, s.dad); got != 0.0 {
		t.Errorf("%v", got)
	}
}

func TestSettlementRules(t *testing.T) {
	s := newCommonSetup(t)
	s.settle(s.dad, 0, s.dadAccount).Want(422)
	s.settle(s.dad, 10, s.mumAccount).Want(400)
	teen := s.w.Register("teen", "CHILD").Headers
	s.settle(teen, 10, s.dadAccount).Want(403)
	s.w.Client(s.mum).Post(base+"/settlements", M{
		"from_user_id": s.mumID, "to_user_id": s.mumID, "amount": 5, "from_account_id": s.mumAccount,
		"to_account_id": s.mumAccount,
	}).Want(400)
}

func TestRemovedParentCanStillSettle(t *testing.T) {
	s := newCommonSetup(t)
	s.shared(100, s.equal, "mum").Want(200)
	s.w.RemoveFromHub("dad")
	// The open balance stays visible, and can be settled
	s.wantBalance(s.mum, s.dadID, -50)
	s.settle(s.mum, 50, s.dadAccount).Want(200)
	s.wantBalance(s.mum, s.mumID, 0)
}

// The amounts as Python's finance.balances answers them (testdata, scripts/python-values.py): three parents share
// amounts that don't divide evenly, settle as the balances say, and nobody owes anything.
func TestSettlingLeavesNothing(t *testing.T) {
	raw, err := os.ReadFile("testdata/settling.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Cases []struct {
			Shares   []int
			Expenses []struct {
				Payer  int
				Amount float64
			}
			Balances    []float64
			Settlements []struct {
				From, To int
				Amount   float64
			}
			After []float64
		}
	}
	if err := json.Unmarshal(raw, &table); err != nil || len(table.Cases) == 0 {
		t.Fatal(err)
	}
	for _, c := range table.Cases {
		w := apitest.New(t)
		people := []apitest.Headers{w.AdminHeaders(), w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers}
		ids, accounts, shares := []string{}, []string{}, map[string]int{}
		for i, name := range []string{apitest.Admin, "mum", "dad"} {
			ids = append(ids, w.UserID(people[0], name))
			accounts = append(accounts, w.CreateAccount(people[i], name))
			shares[ids[i]] = c.Shares[i]
		}
		split := w.CreateSplit(people[0], "Three", shares).Want(200).JSON()["id"]
		groceries := w.CategoryID("Groceries")
		for _, e := range c.Expenses {
			w.AddTransaction(people[e.Payer], accounts[e.Payer], groceries, e.Amount, M{"split_id": split}).Want(200)
		}
		balances := func(want []float64) {
			t.Helper()
			for i, id := range ids {
				if got := w.BalanceOf(people[0], id); got != want[i] {
					t.Errorf("%v: %d is at %v, want %v", c.Expenses, i, got, want[i])
				}
			}
		}
		balances(c.Balances)
		for _, s := range c.Settlements {
			w.Client(people[0]).Post(base+"/settlements", M{
				"from_user_id": ids[s.From], "to_user_id": ids[s.To], "amount": s.Amount,
				"from_account_id": accounts[s.From], "to_account_id": accounts[s.To],
			}).Want(200)
		}
		balances(c.After)
	}
}

// test_performance.py
func TestCommonTabGetsTheNewestSharedExpenses(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	w.Register("dad", "PARENT")
	ids := []string{w.UserID(mum, "mum"), w.UserID(mum, "dad"), w.UserID(mum, "Admin")}
	split := w.CreateSplit(mum, "Halb", map[string]int{ids[0]: 50, ids[1]: 50, ids[2]: 0}).Want(200).JSON()["id"].(string)
	account := w.CreateAccount(mum, "Mum bank")
	for day := 1; day <= 5; day++ {
		w.Client(mum).Post(base+"/transactions", M{
			"account_id": account, "category_id": w.CategoryID("Groceries"), "amount": 10 * day,
			"description": fmt.Sprintf("Einkauf %d", day), "split_id": split,
			"date": fmt.Sprintf("2026-10-0%dT12:00:00Z", day),
		}).Want(200)
	}
	var newest []string
	for _, e := range w.Client(mum).Get(base + "/common/expenses?limit=2").Want(200).List() {
		newest = append(newest, e["description"].(string))
	}
	if !slices.Equal(newest, []string{"Einkauf 5", "Einkauf 4"}) {
		t.Errorf("%v", newest)
	}
	if got := w.Client(mum).Get(base + "/common/expenses").Want(200).List(); len(got) != 5 {
		t.Errorf("%d expenses, want 5", len(got))
	}
	// The balance still counts every one of them
	for _, b := range w.Client(mum).Get(base + "/common/balance").Want(200).List() {
		if b["user_id"] == ids[1] && b["amount"] != -75.0 {
			t.Errorf("balance %v, want -75", b["amount"])
		}
	}
}
