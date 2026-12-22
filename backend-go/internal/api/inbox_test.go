package api_test

// tests/test_inbox.py: the receipt mail inbox (issue #57): parents see the forwarded mails, release them to the AI, and
// book them.

import (
	"context"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ai"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/inbox"
)

const inboxPath = base + "/inbox"

const inboxAnswer = `{"shop": "Migros", "date": "2026-10-20", "total": 3.5, ` +
	`"items": [{"name": "Brot", "amount": 3.5, "category": "Groceries"}]}`

type (
	ctxType     = context.Context
	prepareFunc = func(context.Context, string, []byte) ([]ai.Part, error)
)

// mailWorld takes mails, with the AI off.
func mailWorld(t *testing.T) *apitest.World { return apitest.New(t, receiving) }

// mailAIWorld takes mails, with the AI on and answering.
func mailAIWorld(t *testing.T, reads int) (*apitest.World, *scripted) {
	t.Helper()
	w, fake := aiWorld(t, receiving, aiOn(reads))
	fake.answer = inboxAnswer
	return w, fake
}

// received posts a mail and returns its entry's id.
func received(w *apitest.World, l apitest.Letter) string {
	w.T.Helper()
	if l.Sender == "" {
		l.Sender = "dad@example.ch"
	}
	return w.PostMail(apitest.WithPDF(l), secret).Want(http.StatusOK).JSON()["id"].(string)
}

func listing(w *apitest.World, headers apitest.Headers) []map[string]any {
	w.T.Helper()
	return w.Client(headers).Get(inboxPath).Want(http.StatusOK).List()
}

func release(w *apitest.World, headers apitest.Headers, id string) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Post(inboxPath+"/"+id+"/release", nil)
}

func bookAttached(w *apitest.World, headers apitest.Headers, account string, attachment any) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Post(base+"/transactions", M{
		"account_id": account, "items": []M{item("Brot", 3.5, w.CategoryID("Groceries"))},
		"attachment_ids": []any{attachment},
	})
}

func deleteEntry(w *apitest.World, headers apitest.Headers, id string) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Delete(inboxPath + "/" + id)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func ids(rows []map[string]any) []string {
	out := []string{}
	for _, row := range rows {
		out = append(out, row["id"].(string))
	}
	return out
}

func wantIDs(t *testing.T, rows []map[string]any, want ...string) {
	t.Helper()
	if got := ids(rows); !slices.Equal(got, want) {
		t.Errorf("listed %v, want %v", got, want)
	}
}

func TestParentsSeeTheInboxChildrenDont(t *testing.T) {
	w := mailWorld(t)
	mum := registered(w, "mum", "")
	registered(w, "dad", "dad@example.ch")
	kid := w.Register("kid", "CHILD").Headers
	entry := received(w, apitest.Letter{})
	wantIDs(t, listing(w, mum), entry)
	wantDetail(t, w.Client(kid).Get(inboxPath), http.StatusForbidden, "Only parents can see the receipt inbox")
	release(w, kid, entry).Want(http.StatusForbidden)
	deleteEntry(w, kid, entry).Want(http.StatusForbidden)
	// A dependent child is refused before that
	small := apitest.Bearer(w.AddToHub("small", "CHILD"))
	for _, r := range []*apitest.Response{
		w.Client(small).Get(inboxPath), release(w, small, entry), deleteEntry(w, small, entry),
	} {
		if r.Want(http.StatusForbidden).Code() != "read_only_child" {
			t.Errorf("%s", r.Body)
		}
	}
	wantIDs(t, listing(w, mum), entry)
}

func TestListingShowsHeadersOnly(t *testing.T) {
	w := mailWorld(t)
	mum := registered(w, "mum", "")
	dad := registered(w, "dad", "dad@example.ch")
	first := received(w, apitest.Letter{MessageID: "<1@example.ch>"})
	second := received(w, apitest.Letter{MessageID: "<2@example.ch>", Subject: "WG: Galaxus"})
	rows := listing(w, mum)
	wantIDs(t, rows, second, first)
	row := rows[0]
	if row["person_id"] != w.UserID(dad, "dad") || row["person_name"] != "dad" || row["from_addr"] != "dad@example.ch" ||
		row["subject"] != "WG: Galaxus" || row["size"].(float64) <= 0 || row["sent_at"] != "2026-10-22T16:30:00" {
		t.Errorf("%v", row)
	}
	if names := row["attachment_names"].([]any); len(names) != 1 || names[0] != "beleg.pdf" {
		t.Errorf("%v", names)
	}
	for _, key := range []string{"sent_at", "received_at", "suggested_account_id"} {
		if _, ok := row[key]; !ok {
			t.Errorf("no %s in %v", key, row)
		}
	}
}

func TestInboxDelete(t *testing.T) {
	w := mailWorld(t)
	mum := registered(w, "mum", "mum@example.ch")
	entry := received(w, apitest.Letter{Sender: "mum@example.ch"})
	if got := deleteEntry(w, mum, entry).Want(http.StatusOK).JSON(); got["deleted"] != entry {
		t.Errorf("%v", got)
	}
	if len(listing(w, mum)) != 0 || exists(inboxFile(w, entry)) {
		t.Error("the mail is still there")
	}
	deleteEntry(w, mum, entry).Want(http.StatusNotFound)
}

func TestReleaseReadsWithTheAi(t *testing.T) {
	w, fake := mailAIWorld(t, 1)
	mum := registered(w, "mum", "mum@example.ch")
	dad := registered(w, "dad", "")
	entry := received(w, apitest.Letter{Sender: "mum@example.ch"})
	body := release(w, mum, entry).Want(http.StatusOK).JSON()
	items := body["draft"].(map[string]any)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["name"] != "Brot" || fake.calls() != 1 {
		t.Errorf("%v, %d calls", items, fake.calls())
	}
	var booking, owner, kind string
	err := w.DB.QueryRow("SELECT coalesce(transaction_id, ''), owner_id, content_type FROM attachments WHERE id = ?",
		body["attachment_id"]).Scan(&booking, &owner, &kind)
	if err != nil || booking != "" || kind != "message/rfc822" || owner != w.UserID(mum, "mum") {
		t.Errorf("%q %q %q %v", booking, owner, kind, err)
	}
	// The reading counts for the parent who released it
	release(w, mum, entry).Want(http.StatusTooManyRequests)
	release(w, dad, entry).Want(http.StatusOK)
}

func TestReleaseWithoutAi(t *testing.T) {
	// The AI is off, but its client is there: it must not be asked
	fake := &scripted{}
	w := apitest.New(t, receiving, withAI(fake))
	mum := registered(w, "mum", "mum@example.ch")
	body := release(w, mum, received(w, apitest.Letter{Sender: "mum@example.ch"})).Want(http.StatusOK).JSON()
	if draft, sent := body["draft"]; !sent || draft != nil || body["attachment_id"] == "" || fake.calls() != 0 {
		t.Errorf("%v, %d calls", body, fake.calls())
	}
}

func TestBookingMarksTheEntryBooked(t *testing.T) {
	w, _ := mailAIWorld(t, 30)
	mum := registered(w, "mum", "mum@example.ch")
	account := w.CreateAccount(mum, "Migros")
	entry := received(w, apitest.Letter{Sender: "mum@example.ch"})
	attachment := release(w, mum, entry).Want(http.StatusOK).JSON()["attachment_id"]
	booked := bookAttached(w, mum, account, attachment).Want(http.StatusOK).JSON()
	if kinds := booked["attachments"].([]any); len(kinds) != 1 || kinds[0].(map[string]any)["content_type"] != "message/rfc822" {
		t.Errorf("%v", kinds)
	}
	if len(listing(w, mum)) != 0 || exists(inboxFile(w, entry)) {
		t.Error("the mail is still waiting")
	}
	// The same mail forwarded again is a duplicate, not a new entry
	mailStatus(t, w.PostMail(apitest.WithPDF(apitest.Letter{Sender: "mum@example.ch"}), secret), "duplicate")
}

func TestReleaseTwiceAndTwoParents(t *testing.T) {
	w, _ := mailAIWorld(t, 30)
	mum := registered(w, "mum", "mum@example.ch")
	dad := registered(w, "dad", "")
	account := w.CreateAccount(mum, "Migros")
	entry := received(w, apitest.Letter{Sender: "mum@example.ch"})
	of := func(headers apitest.Headers) any {
		return release(w, headers, entry).Want(http.StatusOK).JSON()["attachment_id"]
	}
	mine, again, dads := of(mum), of(mum), of(dad)
	if mine == again || mine == dads || again == dads {
		t.Errorf("%v %v %v", mine, again, dads)
	}
	// Booking the first release (not the latest) still clears the entry
	bookAttached(w, mum, account, mine).Want(http.StatusOK)
	if len(listing(w, mum)) != 0 {
		t.Error("the mail is still waiting")
	}
	w.Exec("UPDATE attachments SET created_at = ? WHERE id = ?",
		time.Now().UTC().Add(-25*time.Hour).Format("2006-01-02 15:04:05.000000"), dads)
	sweep(w)
	if n := count(w, "attachments WHERE id = '"+dads.(string)+"'"); n != 0 {
		t.Errorf("%d pending attachments left", n)
	}
}

func TestAccountSuggestion(t *testing.T) {
	w, _ := mailAIWorld(t, 30)
	mum := registered(w, "mum", "")
	dad := registered(w, "dad", "dad@example.ch")
	bank := w.CreateAccount(dad, "A Bank")
	card := w.CreateAccount(dad, "Kreditkarte")
	received(w, apitest.Letter{MessageID: "<1@example.ch>"})
	// No receipt booked yet: the forwarder's first account by name
	if got := listing(w, dad)[0]["suggested_account_id"]; got != bank {
		t.Errorf("%v, want the bank", got)
	}
	first := received(w, apitest.Letter{MessageID: "<2@example.ch>"})
	bookAttached(w, dad, card, release(w, dad, first).Want(http.StatusOK).JSON()["attachment_id"]).Want(http.StatusOK)
	if got := listing(w, dad)[0]["suggested_account_id"]; got != card {
		t.Errorf("%v, want the card", got)
	}
	// Mum may not write to dad's accounts (not shared): no suggestion for her
	if got := listing(w, mum)[0]["suggested_account_id"]; got != nil {
		t.Errorf("%v for mum", got)
	}
}

func TestForwarderRemovedKeepsTheEntry(t *testing.T) {
	w := mailWorld(t)
	mum := registered(w, "mum", "")
	registered(w, "dad", "dad@example.ch")
	w.CreateAccount(mum, "Bank")
	entry := received(w, apitest.Letter{})
	dad := w.UserID(mum, "dad")
	w.RemoveIDFromHub(dad)
	w.Client(mum).Delete(base + "/users/" + dad).Want(http.StatusOK)
	rows := listing(w, mum)
	wantIDs(t, rows, entry)
	if rows[0]["person_id"] != nil || rows[0]["suggested_account_id"] != nil || !exists(inboxFile(w, entry)) {
		t.Errorf("%v", rows[0])
	}
}

func sweepInbox(w *apitest.World) int {
	w.T.Helper()
	n, err := inbox.Service{DB: w.DB, Files: files(w)}.Sweep(w.T.Context(), time.Now())
	if err != nil {
		w.T.Fatal(err)
	}
	return n
}

func TestSweepAfter30Days(t *testing.T) {
	w := mailWorld(t)
	mum := registered(w, "mum", "mum@example.ch")
	old := received(w, apitest.Letter{Sender: "mum@example.ch", MessageID: "<old@example.ch>"})
	recent := received(w, apitest.Letter{Sender: "mum@example.ch", MessageID: "<recent@example.ch>"})
	for id, days := range map[string]int{old: 31, recent: 29} {
		w.Exec("UPDATE inbox_mails SET received_at = ? WHERE id = ?",
			time.Now().UTC().AddDate(0, 0, -days).Format("2006-01-02 15:04:05.000000"), id)
	}
	if n := sweepInbox(w); n != 1 {
		t.Errorf("%d swept", n)
	}
	wantIDs(t, listing(w, mum), recent)
	if exists(inboxFile(w, old)) || !exists(inboxFile(w, recent)) {
		t.Error("the wrong file went")
	}
}

// The file is written a moment before its entry is committed (issue #75).
func TestSweepKeepsAFreshInboxFileWithoutEntry(t *testing.T) {
	w := mailWorld(t)
	writeFile(w, "inbox/being-received", []byte("From: x"))
	sweepInbox(w)
	path := inboxFile(w, "being-received")
	if !exists(path) {
		t.Fatal("a fresh file went")
	}
	then := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(path, then, then); err != nil {
		t.Fatal(err)
	}
	sweepInbox(w)
	if exists(path) {
		t.Error("an old orphan stayed")
	}
}

// The inbox shows the attachment as stored, e.g. with "/" in the subject replaced (issue #75).
func TestReleaseAnswersWithTheStoredAttachment(t *testing.T) {
	w, _ := mailAIWorld(t, 30)
	mum := registered(w, "mum", "mum@example.ch")
	entry := received(w, apitest.Letter{Sender: "mum@example.ch", Subject: "WG: Rechnung 10/2026"})
	body := release(w, mum, entry).Want(http.StatusOK).JSON()
	attachment := body["attachment"].(map[string]any)
	if attachment["id"] != body["attachment_id"] || attachment["filename"] != "WG: Rechnung 10-2026.eml" ||
		attachment["content_type"] != "message/rfc822" || attachment["size"].(float64) <= 0 {
		t.Errorf("%v", body)
	}
}
