package api_test

// tests/test_receipt_model.py (issue #56): what goes when a booking, account or person goes.

import (
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
)

// itemizedBooking is a booking with two items (one with two tags) and one attachment row, as rows.
func itemizedBooking(w *apitest.World, accountID string) string {
	w.T.Helper()
	tx := w.Booking(accountID)
	velo, sport := db.NewID(), db.NewID()
	w.Exec("INSERT INTO tags (id, name) VALUES (?, 'Velo'), (?, 'Sport')", velo, sport)
	bread, trousers := db.NewID(), db.NewID()
	w.Exec(`INSERT INTO transaction_items (id, transaction_id, position, name, amount, category_id) VALUES
		(?, ?, 0, 'Brot', 350, ?), (?, ?, 1, 'Velo-Hose', 7990, ?)`,
		bread, tx, w.CategoryID("Groceries"), trousers, tx, w.CategoryID("Clothing"))
	w.Exec("INSERT INTO transaction_item_tags (item_id, tag_id) VALUES (?, ?), (?, ?)", trousers, velo, trousers, sport)
	w.Exec(`INSERT INTO attachments (id, transaction_id, owner_id, filename, content_type, size, sha256, created_at)
		SELECT ?, ?, user_id, 'beleg.jpg', 'image/jpeg', 3, 'x', '2026-10-01 00:00:00.000000' FROM accounts WHERE id = ?`,
		db.NewID(), tx, accountID)
	return tx
}

func receiptCounts(w *apitest.World) (counts [4]int) {
	w.T.Helper()
	err := w.DB.QueryRow(`SELECT (SELECT count(*) FROM transaction_items), (SELECT count(*) FROM transaction_item_tags),
		(SELECT count(*) FROM attachments), (SELECT count(*) FROM tags)`).
		Scan(&counts[0], &counts[1], &counts[2], &counts[3])
	if err != nil {
		w.T.Fatal(err)
	}
	return counts
}

func TestDeletingAnAccountWithItemizedBookings(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	account := w.CreateAccount(mum, "Bank")
	itemizedBooking(w, account)
	if got := receiptCounts(w); got != [4]int{2, 2, 1, 2} {
		t.Fatal(got)
	}
	w.Client(mum).Delete(base + "/accounts/" + account).Want(200)
	if got := receiptCounts(w); got != [4]int{0, 0, 0, 2} {
		t.Error(got)
	}
}

func TestRemovingAPersonClearsTheirItems(t *testing.T) {
	w := apitest.New(t)
	admin := w.AdminHeaders()
	w.AddMember("kid")
	kid := w.UserID(admin, "kid")
	tx := itemizedBooking(w, w.CreateAccount(admin, "Bank"))
	w.Exec("UPDATE transaction_items SET person_id = ? WHERE transaction_id = ? AND name = 'Velo-Hose'", kid, tx)
	w.RemoveIDFromHub(kid)
	w.Client(admin).Do("DELETE", base+"/users/"+kid, M{"items": []M{}}).Want(200)
	if count(w, "transaction_items") != 2 || count(w, "transaction_items WHERE person_id IS NOT NULL") != 0 {
		t.Error("items")
	}
}
