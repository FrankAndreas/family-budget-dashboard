package api_test

// tests/test_attachments.py (issue #56): photos, PDFs and e-mails, stored under an id, served only to people who may see
// the booking. The bookings are rows put into the database: their routes come later, and so do the tests whose
// assertions need them (pending-tests.txt).

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

const attachmentsPath = base + "/attachments"

// booked is a booking of the person's own new account.
func booked(w *apitest.World, headers apitest.Headers) (accountID, transactionID string) {
	w.T.Helper()
	accountID = w.CreateAccount(headers, "Bank")
	return accountID, w.Booking(accountID)
}

func uploadTo(w *apitest.World, headers apitest.Headers, transactionID, name string, data []byte) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Upload(base+"/transactions/"+transactionID+"/attachments", name, data)
}

func stored(w *apitest.World, headers apitest.Headers, transactionID, name string, data []byte) string {
	w.T.Helper()
	return uploadTo(w, headers, transactionID, name, data).Want(200).JSON()["id"].(string)
}

func rowsOfAttachments(w *apitest.World) []string {
	w.T.Helper()
	rows, err := w.DB.Query("SELECT id FROM attachments ORDER BY id")
	if err != nil {
		w.T.Fatal(err)
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			w.T.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

func wantFiles(w *apitest.World, names ...string) {
	w.T.Helper()
	slices.Sort(names)
	if got := w.Files(); !slices.Equal(got, names) {
		w.T.Errorf("files %v, want %v", got, names)
	}
}

// Storing and serving a photo (test_store_and_fetch_a_photo, with the booking's list of attachments, is
// TestStoreAndFetchAPhoto).
func TestStoreAndServeAPhoto(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	_, tx := booked(w, mum)
	got := uploadTo(w, mum, tx, "beleg.png", apitest.PNG).Want(200)
	id := got.JSON()["id"].(string)
	want := `{"id":"` + id + `","filename":"beleg.png","content_type":"image/png","size":` +
		itoa(len(apitest.PNG)) + "}\n"
	if string(got.Body) != want {
		t.Errorf("%s, want %s", got.Body, want)
	}
	// Stored under its id, never under the uploaded name
	wantFiles(w, id)
	response := w.Client(mum).Get(attachmentsPath + "/" + id).Want(200)
	if !bytes.Equal(response.Body, apitest.PNG) {
		t.Errorf("%q", response.Body)
	}
	for name, value := range map[string]string{
		"Content-Type": "image/png", "Content-Disposition": `inline; filename="beleg.png"`,
		"X-Content-Type-Options": "nosniff",
	} {
		if response.Header.Get(name) != value {
			t.Errorf("%s: %q, want %q", name, response.Header.Get(name), value)
		}
	}
	var transaction, owner, filename, sum, created string
	err := w.DB.QueryRow(`SELECT transaction_id, owner_id, filename, sha256, CAST(created_at AS TEXT) FROM attachments`).
		Scan(&transaction, &owner, &filename, &sum, &created)
	if err != nil || transaction != tx || owner != w.Row("mum").ID || filename != "beleg.png" || len(sum) != 64 ||
		len(created) != len("2026-10-01 00:00:00.000000") {
		t.Errorf("%s %s %s %s %q %v", transaction, owner, filename, sum, created, err)
	}
}

func TestTheTypeComesFromTheContent(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	_, tx := booked(w, mum)
	response := uploadTo(w, mum, tx, "beleg.jpg", []byte("not an image at all"))
	if response.Status != 400 || response.Detail() != "This file can't be read" {
		t.Errorf("%d %s", response.Status, response.Body)
	}
	got := uploadTo(w, mum, tx, "quittung.pdf", apitest.PDF).Want(200)
	if got.JSON()["content_type"] != "application/pdf" {
		t.Errorf("%s", got.Body)
	}
}

func TestAnEmailIsOnlyDownloaded(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	_, tx := booked(w, mum)
	got := uploadTo(w, mum, tx, "quittung.eml", apitest.EML).Want(200).JSON()
	if got["content_type"] != "message/rfc822" {
		t.Errorf("%v", got)
	}
	response := w.Client(mum).Get(attachmentsPath + "/" + got["id"].(string)).Want(200)
	if !strings.HasPrefix(response.Header.Get("Content-Disposition"), "attachment") ||
		!strings.HasPrefix(response.Header.Get("Content-Type"), "message/rfc822") {
		t.Errorf("%v", response.Header)
	}
}

func TestTooLarge(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	_, tx := booked(w, mum)
	const limit = 10 * 1024 * 1024
	big := append(slices.Clone(apitest.PNG), make([]byte, limit)...)
	for _, size := range []int{len(big), limit + 1} {
		response := uploadTo(w, mum, tx, "beleg.png", big[:size])
		if response.Status != 400 || response.Detail() != "The file is larger than 10 MB" {
			t.Errorf("%d: %d %s", size, response.Status, response.Body)
		}
	}
	wantFiles(w)
	id := stored(w, mum, tx, "beleg.png", big[:limit])
	if got := w.Client(mum).Get(attachmentsPath + "/" + id).Want(200); len(got.Body) != limit {
		t.Errorf("%d bytes", len(got.Body))
	}
}

func TestOthersCannotSeeOrDeleteIt(t *testing.T) {
	w := apitest.New(t)
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	_, tx := booked(w, mum)
	id := stored(w, mum, tx, "beleg.png", apitest.PNG)
	w.Client(dad).Get(attachmentsPath + "/" + id).Want(404)
	w.Client(dad).Delete(attachmentsPath + "/" + id).Want(404)
	uploadTo(w, dad, "nope", "x.png", apitest.PNG).Want(404)
	response := uploadTo(w, dad, tx, "x.png", apitest.PNG)
	if response.Status != 404 || response.Detail() != "Transaction not found" {
		t.Errorf("%d %s", response.Status, response.Body)
	}
	// Shared to view: they see it, and neither add nor delete
	share(w, mum, w.UserID(mum, "dad"), "VIEW").Want(200)
	w.Client(dad).Get(attachmentsPath + "/" + id).Want(200)
	w.Client(dad).Delete(attachmentsPath + "/" + id).Want(404)
	uploadTo(w, dad, tx, "x.png", apitest.PNG).Want(404)
	wantFiles(w, id)
	// Shared to manage: they do both
	share(w, mum, w.UserID(mum, "dad"), "EDIT").Want(200)
	more := stored(w, dad, tx, "x.png", apitest.PNG)
	w.Client(dad).Delete(attachmentsPath + "/" + id).Want(200)
	wantFiles(w, more)
}

func TestSomeoneElsesPendingUploadIsNotSeen(t *testing.T) {
	w := apitest.New(t)
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	id := w.Client(mum).Upload(attachmentsPath, "beleg.png", apitest.PNG).Want(200).JSON()["id"].(string)
	share(w, mum, w.UserID(mum, "dad"), "EDIT").Want(200)
	w.Client(mum).Get(attachmentsPath + "/" + id).Want(200)
	w.Client(dad).Get(attachmentsPath + "/" + id).Want(404)
	w.Client(dad).Delete(attachmentsPath + "/" + id).Want(404)
	w.Client(mum).Delete(attachmentsPath + "/" + id).Want(200)
	wantFiles(w)
}

func TestDeleteAnAttachment(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	_, tx := booked(w, mum)
	id := stored(w, mum, tx, "beleg.png", apitest.PNG)
	got := w.Client(mum).Delete(attachmentsPath + "/" + id).Want(200)
	if string(got.Body) != `{"deleted":true}`+"\n" {
		t.Errorf("%s", got.Body)
	}
	wantFiles(w)
	if rows := rowsOfAttachments(w); len(rows) != 0 {
		t.Errorf("%v", rows)
	}
}

func TestUploadAPendingAttachmentChecksTheFile(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	response := w.Client(mum).Upload(attachmentsPath, "beleg.txt", []byte("hello"))
	if response.Status != 400 || response.Detail() != "This file can't be read" {
		t.Errorf("%d %s", response.Status, response.Body)
	}
	wantFiles(w)
}

// The folder's file and no row: the write of the row failed, and nothing is left behind.
func TestAFailedRowLeavesNoFile(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	w.Exec(`CREATE TRIGGER no_attachments BEFORE INSERT ON attachments BEGIN SELECT RAISE(ABORT, 'no'); END`)
	w.Client(mum).Upload(attachmentsPath, "beleg.png", apitest.PNG).Want(http.StatusInternalServerError)
	wantFiles(w)
}

func TestAMissingFileIsAServerError(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	id := w.Client(mum).Upload(attachmentsPath, "beleg.png", apitest.PNG).Want(200).JSON()["id"].(string)
	if err := os.Remove(w.Settings.AttachmentsDir + "/" + id); err != nil {
		t.Fatal(err)
	}
	got := w.Client(mum).Get(attachmentsPath + "/" + id).Want(500)
	if string(got.Body) != "Internal Server Error" || got.Header.Get("Content-Disposition") != "" {
		t.Errorf("%s %v", got.Body, got.Header)
	}
}

func TestDeletingAnAccountAndSweep(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	account, tx := booked(w, mum)
	stored(w, mum, tx, "beleg.png", apitest.PNG)
	w.Client(mum).Delete(base + "/accounts/" + account).Want(200)
	if rows := rowsOfAttachments(w); len(rows) != 0 {
		t.Errorf("%v", rows)
	}
	// The bulk delete leaves the file; the sweep removes files without a row (once they are an hour old)
	w.AgeFiles(2 * time.Hour)
	if n := sweep(w); n != 1 {
		t.Errorf("swept %d", n)
	}
	wantFiles(w)
}

// pending is the person's upload not booked yet, taken that long ago.
func pending(w *apitest.World, headers apitest.Headers, age time.Duration) string {
	w.T.Helper()
	id := w.Client(headers).Upload(attachmentsPath, "beleg.png", apitest.PNG).Want(200).JSON()["id"].(string)
	w.Exec("UPDATE attachments SET created_at = ? WHERE id = ?",
		time.Now().UTC().Add(-age).Format("2006-01-02 15:04:05.000000"), id)
	return id
}

func TestSweepRemovesOldPendingAttachments(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	pending(w, mum, 25*time.Hour)
	recent := pending(w, mum, 23*time.Hour)
	_, tx := booked(w, mum)
	kept := stored(w, mum, tx, "beleg.png", apitest.PNG)
	w.Exec("UPDATE attachments SET created_at = '2020-01-01 00:00:00.000000' WHERE id = ?", kept)
	if n := sweep(w); n != 1 {
		t.Errorf("swept %d", n)
	}
	want := []string{recent, kept}
	slices.Sort(want)
	if rows := rowsOfAttachments(w); !slices.Equal(rows, want) {
		t.Errorf("%v, want %v", rows, want)
	}
	wantFiles(w, recent, kept)
}

// A file is written a moment before its row is committed; the sweep must not take it in between (issue #75).
func TestSweepKeepsAFreshFileWithoutRow(t *testing.T) {
	w := apitest.New(t)
	writeFile(w, "being-stored", apitest.PNG)
	if n := sweep(w); n != 0 {
		t.Errorf("swept %d", n)
	}
	wantFiles(w, "being-stored")
	w.AgeFiles(2 * time.Hour)
	if n := sweep(w); n != 1 {
		t.Errorf("swept %d", n)
	}
	wantFiles(w)
}

// Waiting receipt mails and photos are in the inbox folder, which the attachments' sweep never touches.
func TestSweepNeverTouchesTheInbox(t *testing.T) {
	w := apitest.New(t)
	writeFile(w, "inbox/photo", apitest.PNG)
	w.AgeFiles(1000 * time.Hour)
	if n := sweep(w); n != 0 {
		t.Errorf("swept %d", n)
	}
	wantFiles(w, "inbox/photo")
}

// Each person's files and names are served as FastAPI's FileResponse does; names with umlauts and quotes (a browser
// sends a quote as %22, which stays) are percent-encoded.
func TestAttachmentHeaders(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	for _, c := range []struct {
		name, filename, disposition, contentType string
		data                                     []byte
	}{
		{`Zürich "Beleg".png`, "Zürich %22Beleg%22.png",
			"inline; filename*=utf-8''Z%C3%BCrich%20%2522Beleg%2522.png", "image/png", apitest.PNG},
		{"x'y(1).pdf", "x'y(1).pdf", "inline; filename*=utf-8''x%27y%281%29.pdf", "application/pdf", apitest.PDF},
		{"Quittung März.eml", "Quittung März.eml", "attachment; filename*=utf-8''Quittung%20M%C3%A4rz.eml",
			"message/rfc822", apitest.EML},
		{"a_b-1.2~.eml", "a_b-1.2~.eml", `attachment; filename="a_b-1.2~.eml"`, "message/rfc822", apitest.EML},
		{"some/where/b.pdf", "b.pdf", `inline; filename="b.pdf"`, "application/pdf", apitest.PDF},
		{"", "beleg", `inline; filename="beleg"`, "application/pdf", apitest.PDF},
		{strings.Repeat("ä", 205), strings.Repeat("ä", 200), "inline; filename*=utf-8''" + strings.Repeat("%C3%A4", 200),
			"application/pdf", apitest.PDF},
	} {
		got := w.Client(mum).Upload(attachmentsPath, c.name, c.data).Want(200).JSON()
		if got["filename"] != c.filename {
			t.Errorf("%q: stored as %q", c.name, got["filename"])
		}
		path := attachmentsPath + "/" + got["id"].(string)
		response := w.Client(mum).Get(path).Want(200)
		h := response.Header
		if h.Get("Content-Disposition") != c.disposition || h.Get("Content-Type") != c.contentType ||
			h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Length") != itoa(len(c.data)) ||
			h.Get("Accept-Ranges") != "bytes" || h.Get("Etag") == "" || h.Get("Last-Modified") == "" {
			t.Errorf("%q: %v", c.name, h)
		}
		// Python answers whole again whatever the browser says it has; a part when asked for one
		again := w.Client(mum).Get(path, apitest.Headers{
			"If-None-Match": h.Get("Etag"), "If-Modified-Since": h.Get("Last-Modified"),
		}).Want(200)
		if !bytes.Equal(again.Body, c.data) {
			t.Errorf("%q: %q", c.name, again.Body)
		}
		part := w.Client(mum).Get(path, apitest.Headers{"Range": "bytes=0-3"}).Want(206)
		if !bytes.Equal(part.Body, c.data[:4]) || part.Header.Get("Content-Range") != "bytes 0-3/"+itoa(len(c.data)) {
			t.Errorf("%q: %q %v", c.name, part.Body, part.Header)
		}
	}
}

func TestIdsAreNoPaths(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	// Even a row whose id is a path serves and deletes nothing outside the folder
	writeFile(w, "../secret", []byte("secret"))
	w.Exec(`INSERT INTO attachments (id, owner_id, filename, content_type, size, sha256, created_at) VALUES
		('../secret', ?, 'x', 'application/pdf', 6, 'x', '2026-10-01 00:00:00.000000')`, w.Row("mum").ID)
	for _, path := range []string{"..%2Ftest.db", "..%2Fbudget.db", "%2e%2e%2ftest.db"} {
		w.Client(mum).Get(attachmentsPath + "/" + path).Want(404)
		w.Client(mum).Delete(attachmentsPath + "/" + path).Want(404)
	}
	w.Client(mum).Get(attachmentsPath + "/..%2Fsecret").Want(500)
	w.Client(mum).Delete(attachmentsPath + "/..%2Fsecret").Want(500)
	if _, err := os.Stat(filepath.Join(w.Settings.AttachmentsDir, "..", "secret")); err != nil {
		t.Error(err)
	}
}

// What Python's form parser does with forms that are not a file upload as a browser sends it.
func TestOddForms(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	const multipart = "multipart/form-data; boundary=X"
	part := func(head, data string) string { return "--X\r\n" + head + "\r\n\r\n" + data + "\r\n" }
	form := func(head, data string) string { return part(head, data) + "--X--\r\n" }
	const file = `Content-Disposition: form-data; name="file"; filename="a.pdf"`
	missing := `{"detail":[{"type":"missing","loc":["body","file"],"msg":"Field required"}]}`
	noFile := `{"detail":[{"type":"value_error","loc":["body","file"],` +
		`"msg":"Value error, Expected UploadFile, received: <class 'str'>"}]}`
	for _, c := range []struct {
		body, contentType string
		status            int
		answer            string
	}{
		{"", multipart, 422, missing},
		{"{}", "application/json", 422, missing},
		{form(`Content-Disposition: form-data; name="other"; filename="a.pdf"`, "%PDF-1"), multipart, 422, missing},
		{form(`Content-Disposition: form-data; name="file"`, "%PDF-1"), multipart, 422, noFile},
		{form(`Content-Disposition: form-data; name="file"; filename*=utf-8''a.pdf`, "%PDF-1"), multipart, 422, noFile},
		// A file that didn't arrive whole is none
		{"--X\r\n" + file + "\r\n\r\n%PDF-truncated", multipart, 422, missing},
		{"--X\r\n" + file + "\r\n\r\n%PDF-" + strings.Repeat("x", 11<<20), multipart, 422, missing},
		{form(`Content-Disposition: form-data; filename="a.pdf"`, "%PDF-1"), multipart, 400,
			`{"detail":"The Content-Disposition header field \"name\" must be provided."}`},
		{form(`Content-Disposition: form-data; name="x"`, strings.Repeat("x", 1<<20+1)), multipart, 400,
			`{"detail":"Part exceeded maximum size of 1024KB."}`},
		{"abc", "multipart/form-data", 400, `{"detail":"Missing boundary in multipart."}`},
	} {
		got := w.Client(mum).Do("POST", attachmentsPath, apitest.Raw(c.body), apitest.Headers{"Content-Type": c.contentType})
		if got.Status != c.status || strings.TrimSpace(string(got.Body)) != c.answer {
			t.Errorf("%.90q: %d %s, want %d %s", c.body, got.Status, got.Body, c.status, c.answer)
		}
	}
	wantFiles(w)
	// Of two files the last counts
	two := part(file, "%PDF-one") + form(`Content-Disposition: form-data; name="file"; filename="b.pdf"`, "%PDF-second")
	got := w.Client(mum).Do("POST", attachmentsPath, apitest.Raw(two), apitest.Headers{"Content-Type": multipart})
	if got.Want(200).JSON()["filename"] != "b.pdf" || got.JSON()["size"] != 11.0 {
		t.Errorf("%s", got.Body)
	}
}

// A transaction that isn't there is said after a form without a file, as in Python.
func TestAFormWithoutAFileComesBeforeTheBooking(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	w.Client(mum).Post(base+"/transactions/nope/attachments", nil).Want(422)
}

// Once booked, the uploader has no right of their own: the receipt follows the booking's account.
func TestAnUploaderLosesABookedReceiptWithTheShare(t *testing.T) {
	w := apitest.New(t)
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	_, tx := booked(w, mum)
	dadID := w.UserID(mum, "dad")
	share(w, mum, dadID, "EDIT").Want(200)
	id := stored(w, dad, tx, "x.png", apitest.PNG)
	w.Client(dad).Get(attachmentsPath + "/" + id).Want(200)
	share(w, mum, dadID, "NONE").Want(200)
	w.Client(dad).Get(attachmentsPath + "/" + id).Want(404)
	w.Client(dad).Delete(attachmentsPath + "/" + id).Want(404)
	w.Client(mum).Get(attachmentsPath + "/" + id).Want(200)
	wantFiles(w, id)
}

func TestARemovedPersonsReceiptsAreHidden(t *testing.T) {
	w := apitest.New(t)
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	_, tx := booked(w, dad)
	id := stored(w, dad, tx, "x.png", apitest.PNG)
	share(w, dad, w.UserID(dad, "mum"), "EDIT").Want(200)
	w.Client(mum).Get(attachmentsPath + "/" + id).Want(200)
	w.RemoveFromHub("dad")
	w.Client(mum).Get(base + "/users").Want(200)
	w.Client(mum).Get(attachmentsPath + "/" + id).Want(404)
	w.Client(mum).Delete(attachmentsPath + "/" + id).Want(404)
	wantFiles(w, id)
}

func TestRemovingTheUploaderKeepsTheReceiptOnSomeoneElsesBooking(t *testing.T) {
	w := apitest.New(t)
	admin := w.AdminHeaders()
	mum := w.Register("mum", "PARENT").Headers
	// Admin shares their finances with mum ("view and manage"), so mum can attach to admin's booking
	share(w, admin, w.UserID(admin, "mum"), "EDIT").Want(200)
	account, tx := booked(w, admin)
	id := stored(w, mum, tx, "beleg.png", apitest.PNG)
	mumID := w.UserID(admin, "mum")
	w.RemoveIDFromHub(mumID)
	w.Client(admin).Do("DELETE", base+"/users/"+mumID, M{"items": []M{}}).Want(200)
	files := sub(listedTx(w, admin, account, "")[0], "attachments")
	if len(files) != 1 || files[0]["id"] != id {
		t.Errorf("%v", files)
	}
	if got := w.Client(admin).Get(attachmentsPath + "/" + id).Want(200).Body; !bytes.Equal(got, apitest.PNG) {
		t.Errorf("%q", got)
	}
}
