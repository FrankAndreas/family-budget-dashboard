package attachments_test

// attachments.py below the routes: the type of a file, linking pending uploads to a booking (the routes of bookings come
// with task 6; test_attachments.py's tests of them wait in pending-tests.txt), and the files.

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/attachments"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
)

type detectCase struct {
	Data     string
	Filename string
	Type     *string
	Stored   string
}

func TestDetectAndStoredNameAsPython(t *testing.T) {
	raw, err := os.ReadFile("testdata/detect.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct{ Cases []detectCase }
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Cases) < 30 {
		t.Fatal(len(table.Cases))
	}
	for _, c := range table.Cases {
		data, err := base64.StdEncoding.DecodeString(c.Data)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := attachments.Detect(data, c.Filename)
		if ok != (c.Type != nil) || ok && got != *c.Type {
			t.Errorf("Detect(%q, %q) = %q %v", data, c.Filename, got, ok)
		}
		if name := attachments.StoredName(c.Filename); name != c.Stored {
			t.Errorf("StoredName(%q) = %q, want %q", c.Filename, name, c.Stored)
		}
	}
}

type world struct {
	*apitest.World
	me      *auth.User
	booking string
	service attachments.Service
}

func newWorld(t *testing.T) world {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	return world{
		World: w, me: auth.FromRow(w.Row("mum")), booking: w.Booking(w.CreateAccount(mum, "Bank")),
		service: attachments.Service{DB: w.DB, Files: attachments.Files{Dir: w.Settings.AttachmentsDir}},
	}
}

func (w world) pending(data []byte) string {
	w.T.Helper()
	row, err := w.service.Store(w.T.Context(), w.me, "beleg.png", data, nil)
	if err != nil {
		w.T.Fatal(err)
	}
	return row.ID
}

func (w world) link(ids ...string) (remove []string, err error) {
	err = db.InTx(w.T.Context(), w.DB, func(tx *q.Queries) error {
		remove, err = attachments.Link(w.T.Context(), tx, w.me, w.booking, ids)
		return err
	})
	return remove, err
}

func (w world) linked(id string) bool {
	w.T.Helper()
	var tx sql.NullString
	if err := w.DB.QueryRow("SELECT transaction_id FROM attachments WHERE id = ?", id).Scan(&tx); err != nil {
		w.T.Fatal(err)
	}
	return tx.String == w.booking
}

func refusal(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || err.Error() != want {
		t.Errorf("%v, want %s", err, want)
	}
}

func TestLinkTakesOnlyTheOwnPendingUploads(t *testing.T) {
	w := newWorld(t)
	id := w.pending(apitest.PNG)
	if _, err := w.link("nope"); err == nil {
		t.Error("linked nothing")
	}
	// Twice in one booking: the second is pending no more, and nothing is linked
	_, err := w.link(id, id)
	refusal(t, err, "Attachment not found")
	if w.linked(id) {
		t.Error("linked after a refusal")
	}
	w.Register("dad", "PARENT")
	dad := w
	dad.me = auth.FromRow(w.Row("dad"))
	_, err = dad.link(id)
	refusal(t, err, "Attachment not found")
	if remove, err := w.link(id); err != nil || len(remove) != 0 || !w.linked(id) {
		t.Error(remove, err)
	}
	_, err = w.link(id)
	refusal(t, err, "Attachment not found")
}

// The inbox's entry of the same content stays as booked, and its file goes after the commit; a content whose entries are
// all booked is not booked again.
func TestLinkBooksTheInboxEntries(t *testing.T) {
	w := newWorld(t)
	id := w.pending(apitest.PNG)
	var sum string
	if err := w.DB.QueryRow("SELECT sha256 FROM attachments").Scan(&sum); err != nil {
		t.Fatal(err)
	}
	const at = "2026-10-01 00:00:00.000000"
	w.Exec(`INSERT INTO inbox_mails (id, from_addr, subject, received_at, message_id, attachment_names, size, sha256)
		VALUES ('mail', 'a@example.ch', 's', ?, 'm1', '[]', 1, ?)`, at, sum)
	w.Exec(`INSERT INTO inbox_photos (id, taken_at, size, sha256, read_state) VALUES ('photo', ?, 1, ?, 'read'),
		('other', ?, 1, 'other', 'read')`, at, sum, at)
	// Booked already, and waiting a second time: it may be booked
	w.Exec(`INSERT INTO inbox_photos (id, taken_at, size, sha256, read_state, booked_at) VALUES
		('old', ?, 1, ?, 'read', ?)`, at, sum, at)
	remove, err := w.link(id)
	slices.Sort(remove)
	if err != nil || !slices.Equal(remove, []string{"inbox/mail", "inbox/photo"}) || !w.linked(id) {
		t.Fatal(remove, err)
	}
	var booked, kept int
	err = w.DB.QueryRow(`SELECT (SELECT count(*) FROM inbox_mails WHERE booked_at IS NOT NULL)
		+ (SELECT count(*) FROM inbox_photos WHERE booked_at IS NOT NULL AND sha256 = ?),
		(SELECT count(*) FROM inbox_photos WHERE booked_at IS NULL)`, sum).Scan(&booked, &kept)
	if err != nil || booked != 3 || kept != 1 {
		t.Error(booked, kept, err)
	}
	// Another parent's upload of the same photo, opened before this one was booked
	second := w.pending(apitest.PNG)
	_, err = w.link(second)
	refusal(t, err, "This receipt has already been booked")
	if w.linked(second) {
		t.Error("booked twice")
	}
}

// What Link returns is what Remove takes, the inbox's files too; a file already gone is no error.
func TestRemove(t *testing.T) {
	dir := t.TempDir()
	files := attachments.Files{Dir: filepath.Join(dir, "attachments")}
	for _, name := range []string{"attachments/inbox/photo", "attachments/a", "secret"} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := files.Remove("inbox/photo", "a", "gone"); err != nil {
		t.Error(err)
	}
	for _, name := range []string{"attachments/inbox/photo", "attachments/a"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Error(name, err)
		}
	}
	if err := files.Remove("../secret", "", "."); err == nil {
		t.Error("removed outside the folder")
	}
	if _, err := os.Stat(filepath.Join(dir, "secret")); err != nil {
		t.Error(err)
	}
	for _, id := range []string{"../secret", "inbox/photo", "", ".", ".."} {
		if _, err := files.Open(id); err == nil {
			t.Error("opened", id)
		}
		if err := files.Write(id, []byte("y")); err == nil {
			t.Error("wrote", id)
		}
	}
}

// Only regular files without a row, an hour old, go; folders stay with all that is in them.
func TestRemoveOrphans(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	old := now.Add(-61 * time.Minute)
	for name, at := range map[string]time.Time{
		"known": old, "orphan": old, "fresh": now.Add(-59 * time.Minute), "inbox/waiting": old, "folder/deep": old,
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("inbox", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	removed, err := attachments.RemoveOrphans(dir, map[string]bool{"known": true}, now)
	if err != nil || removed != 1 {
		t.Error(removed, err)
	}
	for _, name := range []string{"known", "fresh", "inbox/waiting", "folder/deep", "link"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
			t.Error(err)
		}
	}
}

// Without the list of rows nothing is an orphan.
func TestASweepThatCannotReadRemovesNothing(t *testing.T) {
	w := newWorld(t)
	id := w.pending(apitest.PNG)
	w.AgeFiles(2 * time.Hour)
	w.Exec("ALTER TABLE attachments RENAME TO elsewhere")
	if _, err := w.service.Sweep(context.Background(), time.Now()); err == nil {
		t.Error("swept")
	}
	if got := w.Files(); !slices.Equal(got, []string{id}) {
		t.Error(got)
	}
}

// The access is asked again where the row is written: a share may end, or the booking be deleted, while the file is
// read and written.
func TestStoreAsksTheAccessAgainWithItsRow(t *testing.T) {
	w := newWorld(t)
	w.Register("dad", "PARENT")
	dad := auth.FromRow(w.Row("dad"))
	gone := "gone"
	for _, c := range []struct {
		me      *auth.User
		booking *string
	}{{dad, &w.booking}, {w.me, &gone}} {
		_, err := w.service.Store(t.Context(), c.me, "beleg.png", apitest.PNG, c.booking)
		refusal(t, err, "Transaction not found")
	}
	var rows int
	if err := w.DB.QueryRow("SELECT count(*) FROM attachments").Scan(&rows); err != nil || rows != 0 {
		t.Error(rows, err)
	}
	if got := w.Files(); len(got) != 0 {
		t.Error(got)
	}
	if _, err := w.service.Store(t.Context(), w.me, "beleg.png", apitest.PNG, &w.booking); err != nil {
		t.Error(err)
	}
}
