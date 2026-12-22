package api_test

// tests/test_scans.py: receipts photographed on the phone wait in the inbox until a parent books them (receipt scan).
// Invented images.

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ai"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/api"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/inbox"
)

const photosPath = base + "/inbox/photos"

const photoAnswer = `{"shop": "Migros", "date": "2026-10-20", "total": 3.5, "items": [{"name": "Brot", "amount": 3.5}]}`

func withAI(client ai.Client) apitest.Option {
	return func(deps *api.Deps) { deps.AI = client }
}

// scan uploads a photo and waits for the reading that follows.
func scan(w *apitest.World, headers apitest.Headers, data []byte, name string, fields ...map[string]string) *apitest.Response {
	w.T.Helper()
	r := w.Client(headers).Upload(photosPath, name, data, fields...)
	w.Scans.Wait()
	return r
}

func scanned(w *apitest.World, headers apitest.Headers, text string) map[string]any {
	w.T.Helper()
	return scan(w, headers, apitest.Labeled(text), "scan.jpg").Want(http.StatusOK).JSON()
}

func photos(w *apitest.World, headers apitest.Headers) []map[string]any {
	w.T.Helper()
	return w.Client(headers).Get(photosPath).Want(http.StatusOK).List()
}

func opened(w *apitest.World, headers apitest.Headers, id any) map[string]any {
	w.T.Helper()
	return w.Client(headers).Post(photosPath+"/"+id.(string)+"/open", nil).Want(http.StatusOK).JSON()
}

func states(w *apitest.World, headers apitest.Headers) []string {
	w.T.Helper()
	out := []string{}
	for _, p := range photos(w, headers) {
		out = append(out, p["read_state"].(string))
	}
	return out
}

func wantStates(w *apitest.World, headers apitest.Headers, want ...string) {
	w.T.Helper()
	if got := states(w, headers); !slices.Equal(got, want) {
		w.T.Errorf("states %v, want %v", got, want)
	}
}

// photoWorld is a world with the AI on and answering.
func photoWorld(t *testing.T, options ...apitest.Option) (*apitest.World, *scripted) {
	t.Helper()
	w, fake := aiWorld(t, options...)
	fake.answer = photoAnswer
	return w, fake
}

func (s *scripted) down(down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = nil
	if down {
		s.err = ai.ErrUnavailable
	}
}

func draftShop(body map[string]any) any {
	if d, ok := body["draft"].(map[string]any); ok {
		return d["shop"]
	}
	return nil
}

func TestParentsScanChildrenDont(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	photo := scanned(w, mum, "MIGROS 12.50")
	if photo["read_state"] != "waiting" || photo["person_name"] != "mum" {
		t.Errorf("%v", photo)
	}
	teen := w.Register("teen", "CHILD").Headers
	scan(w, teen, apitest.Labeled("x"), "scan.jpg").Want(http.StatusForbidden)
	w.Client(teen).Get(photosPath).Want(http.StatusForbidden)
	// Nor may they open, see or remove one; a dependent child is refused before that
	small := apitest.Bearer(w.AddToHub("small", "CHILD"))
	one := photosPath + "/" + photo["id"].(string)
	for _, headers := range []apitest.Headers{teen, small} {
		for _, r := range []*apitest.Response{
			w.Client(headers).Post(one+"/open", nil), w.Client(headers).Get(one + "/thumbnail"),
			w.Client(headers).Delete(one), scan(w, headers, apitest.Labeled("y"), "scan.jpg"),
		} {
			r.Want(http.StatusForbidden)
		}
	}
	if len(photos(w, mum)) != 1 || len(inboxFiles(w)) != 1 {
		t.Error("a child changed the inbox")
	}
}

func TestOnlyImages(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	scan(w, mum, apitest.PDFWithText("x"), "scan.pdf").Want(http.StatusBadRequest)
	tooBig := append(apitest.Labeled("x"), make([]byte, 10*1024*1024+1)...)
	wantDetail(t, scan(w, mum, tooBig, "scan.jpg"), http.StatusBadRequest, "The file is larger than 10 MB")
	if len(photos(w, mum)) != 0 || len(inboxFiles(w)) != 0 {
		t.Error("something was kept")
	}
}

func TestListingOldestFirstAndBothParentsSeeIt(t *testing.T) {
	w := apitest.New(t)
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	first, second := scanned(w, mum, "ONE"), scanned(w, mum, "TWO")
	wantIDs(t, photos(w, mum), first["id"].(string), second["id"].(string))
	wantIDs(t, photos(w, dad), first["id"].(string), second["id"].(string))
}

func TestDeleteRemovesFile(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	id := scanned(w, mum, "x")["id"].(string)
	if !exists(inboxFile(w, id)) {
		t.Fatal("no file")
	}
	if got := w.Client(mum).Delete(photosPath + "/" + id).Want(http.StatusOK).JSON(); got["deleted"] != id {
		t.Errorf("%v", got)
	}
	if len(photos(w, mum)) != 0 || exists(inboxFile(w, id)) {
		t.Error("the photo is still there")
	}
	w.Client(mum).Delete(photosPath + "/" + id).Want(http.StatusNotFound)
}

func TestOpenWithoutAiThenBookMarksPhotoBooked(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	account := w.CreateAccount(mum, "Bank")
	id := scanned(w, mum, "x")["id"].(string)
	result := opened(w, mum, id)
	if result["draft"] != nil || result["attachment"].(map[string]any)["content_type"] != "image/png" {
		t.Errorf("%v", result)
	}
	bookAttached(w, mum, account, result["attachment_id"]).Want(http.StatusOK)
	if len(photos(w, mum)) != 0 || count(w, "inbox_photos WHERE booked_at IS NOT NULL") != 1 || exists(inboxFile(w, id)) {
		t.Error("not booked")
	}
}

func TestBookingOntoExistingBookingMarksPhotoBooked(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	account := w.CreateAccount(mum, "Bank")
	existing := w.AddTransaction(mum, account, w.CategoryID("Groceries"), 3.5, nil).Want(http.StatusOK).JSON()["id"]
	result := opened(w, mum, scanned(w, mum, "x")["id"])
	putTx(w, mum, existing, M{
		"items":          []M{item("Brot", 3.5, w.CategoryID("Groceries"))},
		"attachment_ids": []any{result["attachment_id"]},
	}).Want(http.StatusOK)
	if len(photos(w, mum)) != 0 {
		t.Error("the photo is still waiting")
	}
}

func TestSweepKeepsPhotos(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	id := scanned(w, mum, "x")["id"].(string)
	path := inboxFile(w, id)
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	service := inbox.Service{DB: w.DB, Files: files(w)}
	if _, err := service.Sweep(t.Context(), time.Now().AddDate(0, 0, 40)); err != nil {
		t.Fatal(err)
	}
	sweep(w)
	if !exists(path) {
		t.Fatal("the photo's file is gone")
	}
	wantIDs(t, photos(w, mum), id)
}

func TestSuggestedAccount(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	w.CreateAccount(mum, "Cash")
	bank := w.CreateAccount(mum, "Mum bank")
	receiptOf(w, mum, bank, []M{item("Brot", 3.5, w.CategoryID("Groceries"))}).Want(http.StatusOK)
	if got := scanned(w, mum, "x")["suggested_account_id"]; got != bank {
		t.Errorf("%v, want %s", got, bank)
	}
}

func TestUploadReadsInBackground(t *testing.T) {
	w, fake := photoWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	photo := scanned(w, mum, "x")
	listed := photos(w, mum)[0]
	if listed["read_state"] != "read" || listed["shop"] != "Migros" || listed["total"] != 3.5 || fake.calls() != 1 {
		t.Errorf("%v, %d calls", listed, fake.calls())
	}
	if got := draftShop(opened(w, mum, photo["id"])); got != "Migros" || fake.calls() != 1 {
		t.Errorf("%v, %d calls", got, fake.calls())
	}
}

// question is the first part of the i-th call.
func (s *scripted) question(i int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sent[i][0].Text
}

func TestReadsInTakersLanguage(t *testing.T) {
	w, fake := photoWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	w.SetLanguage(mum, "de")
	scanned(w, mum, "x")
	if german := ai.Prompt(nil, nil, i18n.DE)[:40]; !strings.HasPrefix(fake.question(0), german) {
		t.Errorf("%q", fake.question(0))
	}
}

func TestAiDownMarksFailedAndOpenStillWorks(t *testing.T) {
	w, fake := photoWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	fake.down(true)
	photo := scanned(w, mum, "x")
	wantStates(w, mum, "failed")
	result := opened(w, mum, photo["id"])
	if fake.calls() != 2 || result["draft"] != nil || result["attachment_id"] == "" {
		t.Errorf("%d calls, %v", fake.calls(), result)
	}
	fake.down(false)
	if got := draftShop(opened(w, mum, photo["id"])); got != "Migros" {
		t.Errorf("%v", got)
	}
	wantStates(w, mum, "read")
}

func TestOverTheLimitWaits(t *testing.T) {
	w, _ := photoWorld(t, aiOn(1))
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	scanned(w, mum, "ONE")
	second := scanned(w, mum, "TWO")
	wantStates(w, mum, "read", "waiting")
	if n := w.Scans.ReadWaiting(t.Context()); n != 0 {
		t.Errorf("%d read", n)
	}
	// Opening it uses the opener's reads
	if got := draftShop(opened(w, dad, second["id"])); got != "Migros" {
		t.Errorf("%v", got)
	}
	wantStates(w, mum, "read", "read")
}

func TestResumeAfterRestart(t *testing.T) {
	w, fake := photoWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	fake.down(true)
	photo := scanned(w, mum, "x")
	fake.down(false)
	w.Exec("UPDATE inbox_photos SET read_state = 'reading' WHERE id = ?", photo["id"])
	if err := w.Scans.Resume(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := w.Scans.ReadWaiting(t.Context()); n != 1 {
		t.Errorf("%d read", n)
	}
	wantStates(w, mum, "read")
}

func TestReceiptsReadUnchanged(t *testing.T) {
	w, _ := photoWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	body := w.Client(mum).Upload(readPath, "beleg.png", apitest.Labeled("x")).Want(http.StatusOK).JSON()
	if draftShop(body) != "Migros" || body["attachment_id"] == "" || count(w, "receipt_reads") != 1 {
		t.Errorf("%v", body)
	}
}

func TestUnexpectedErrorMarksFailedNotReading(t *testing.T) {
	for name, broken := range map[string]func(*scripted){
		"error": func(s *scripted) { s.err = errors.New("disk") },
		// Go only: a panic on one photo is that photo's failure, not the app's end
		"panic": func(s *scripted) { s.during = func(context.Context) { panic("broken") } },
	} {
		t.Run(name, func(t *testing.T) {
			w, fake := photoWorld(t)
			mum := w.Register("mum", "PARENT").Headers
			broken(fake)
			photo := scanned(w, mum, "x")
			wantStates(w, mum, "failed")
			// Opening still works: the form gets the photo without a draft
			if got := opened(w, mum, photo["id"]); got["draft"] != nil {
				t.Errorf("%v", got)
			}
		})
	}
}

func TestReceiptFilePreparedOnce(t *testing.T) {
	w, _ := photoWorld(t)
	calls := 0
	real := w.Scans.AI.Prepare
	w.Scans.AI.Prepare = func(ctx context.Context, name string, data []byte) ([]ai.Part, error) {
		calls++
		return real(ctx, name, data)
	}
	mum := w.Register("mum", "PARENT").Headers
	w.Client(mum).Upload(readPath, "beleg.png", apitest.Labeled("x")).Want(http.StatusOK)
	if calls != 1 {
		t.Errorf("prepared %d times", calls)
	}
}

func TestOpeningAgainReusesTheAttachment(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	photo := scanned(w, mum, "x")
	first := opened(w, mum, photo["id"])["attachment_id"]
	if got := opened(w, mum, photo["id"])["attachment_id"]; got != first || count(w, "attachments") != 1 {
		t.Errorf("%v and %v", first, got)
	}
}

func TestPhotoBookedOnceOnly(t *testing.T) {
	w := apitest.New(t)
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	mumAccount, dadAccount := w.CreateAccount(mum, "Mum bank"), w.CreateAccount(dad, "Dad bank")
	photo := scanned(w, mum, "x")
	mine, theirs := opened(w, mum, photo["id"]), opened(w, dad, photo["id"])
	bookAttached(w, mum, mumAccount, mine["attachment_id"]).Want(http.StatusOK)
	wantDetail(t, bookAttached(w, dad, dadAccount, theirs["attachment_id"]), http.StatusConflict,
		"This receipt has already been booked")
	if n := count(w, "transactions"); n != 1 {
		t.Errorf("%d bookings", n)
	}
}

func TestPhotoNotFoundMessage(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	wantDetail(t, w.Client(mum).Post(photosPath+"/nope/open", nil), http.StatusNotFound, "Photo not found in the inbox")
}

// A pile scanned with "Read with AI" off (2026-10-24 review): the photos never go to the AI, not even on opening.
func TestScannedWithoutAiIsNeverRead(t *testing.T) {
	w, fake := photoWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	photo := scan(w, mum, apitest.Labeled("x"), "scan.jpg", map[string]string{"ai": "0"}).Want(http.StatusOK).JSON()
	if photo["read_state"] != "manual" {
		t.Errorf("%v", photo)
	}
	if n := w.Scans.ReadWaiting(t.Context()); n != 0 {
		t.Errorf("%d read", n)
	}
	result := opened(w, mum, photo["id"])
	if result["draft"] != nil || result["attachment_id"] == "" || fake.calls() != 0 {
		t.Errorf("%v, %d calls", result, fake.calls())
	}
	wantStates(w, mum, "manual")
}

// Nothing booked from a receipt yet: a bank account, not the cash one that comes first by name.
func TestSuggestedAccountPrefersABankAccount(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	w.Client(mum).Post(base+"/accounts", M{"name": "Bargeld", "type": "CASH"}).Want(http.StatusOK)
	bank := w.CreateAccount(mum, "Zürcher Bank")
	if got := scanned(w, mum, "x")["suggested_account_id"]; got != bank {
		t.Errorf("%v, want %s", got, bank)
	}
}

func TestThumbnail(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	id := scanned(w, mum, "x")["id"].(string)
	r := w.Client(mum).Get(photosPath + "/" + id + "/thumbnail").Want(http.StatusOK)
	if r.Header.Get("Content-Type") != "image/jpeg" || r.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("%v", r.Header)
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(r.Body))
	if err != nil || max(config.Width, config.Height) != 160 {
		t.Errorf("%dx%d %v", config.Width, config.Height, err)
	}
	teen := w.Register("teen", "CHILD").Headers
	w.Client(teen).Get(photosPath + "/" + id + "/thumbnail").Want(http.StatusForbidden)
	w.Client(mum).Get(photosPath + "/no-such-photo/thumbnail").Want(http.StatusNotFound)
}

func TestThumbnailsAreCached(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	// A small picture keeps its size, upright by its rotation mark, without where it was taken
	sent := apitest.Photo(120, 80, 6, "Musterweg 1")
	id := scan(w, mum, sent, "scan.jpg").Want(http.StatusOK).JSON()["id"].(string)
	r := w.Client(mum).Get(photosPath + "/" + id + "/thumbnail").Want(http.StatusOK)
	if got := r.Header.Get("Cache-Control"); got != "private, max-age=3600" {
		t.Errorf("%q", got)
	}
	small, _, err := image.Decode(bytes.NewReader(r.Body))
	if err != nil || small.Bounds().Dx() != 80 || small.Bounds().Dy() != 120 || bytes.Contains(r.Body, []byte("Muster")) {
		t.Errorf("%v %v", err, small.Bounds())
	}
}

func listedDuplicates(w *apitest.World, headers apitest.Headers) map[string]bool {
	w.T.Helper()
	out := map[string]bool{}
	for _, p := range photos(w, headers) {
		out[p["id"].(string)] = p["duplicate"].(bool)
	}
	return out
}

func TestSamePhotoTwiceIsALikelyDuplicate(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	first, second := scanned(w, mum, "MIGROS 12.50"), scanned(w, mum, "MIGROS 12.50")
	// The earlier one is the original; only the later one is flagged
	got := listedDuplicates(w, mum)
	if len(got) != 2 || got[first["id"].(string)] || !got[second["id"].(string)] {
		t.Errorf("%v", got)
	}
}

func TestSameShopTotalAndDateIsALikelyDuplicate(t *testing.T) {
	w, _ := photoWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	first, second := scanned(w, mum, "ONE"), scanned(w, mum, "TWO")
	got := listedDuplicates(w, mum)
	if len(got) != 2 || got[first["id"].(string)] || !got[second["id"].(string)] {
		t.Errorf("%v", got)
	}
}

func TestABookedPhotoStillCountsForDuplicates(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	bank := w.CreateAccount(mum, "Bank")
	first := scanned(w, mum, "MIGROS 12.50")
	bookAttached(w, mum, bank, opened(w, mum, first["id"])["attachment_id"]).Want(http.StatusOK)
	again := scanned(w, mum, "MIGROS 12.50")
	if got := listedDuplicates(w, mum); len(got) != 1 || !got[again["id"].(string)] {
		t.Errorf("%v", got)
	}
}

func TestDifferentReceiptsAreNotDuplicates(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	scanned(w, mum, "ONE")
	scanned(w, mum, "TWO")
	for _, p := range photos(w, mum) {
		if p["duplicate"] != false {
			t.Errorf("%v", p)
		}
	}
}

// Removed on the scan screen while the AI reads it: the reader goes on with the next photo.
func TestPhotoDeletedWhileReadDoesntStopTheOthers(t *testing.T) {
	w, fake := photoWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	fake.down(true)
	first, second := scanned(w, mum, "ONE"), scanned(w, mum, "TWO")
	fake.down(false)
	w.Exec("UPDATE inbox_photos SET read_state = 'waiting'")
	removed := []int{}
	fake.during = func(context.Context) {
		if len(removed) == 0 {
			removed = append(removed, w.Client(mum).Delete(photosPath+"/"+first["id"].(string)).Status)
		}
	}
	if n := w.Scans.ReadWaiting(t.Context()); n != 1 {
		t.Errorf("%d read", n)
	}
	if !slices.Equal(removed, []int{http.StatusOK}) {
		t.Errorf("%v", removed)
	}
	rows := photos(w, mum)
	wantIDs(t, rows, second["id"].(string))
	wantStates(w, mum, "read")
}

// busy is the reader's lock, with something happening just before it is let go.
type busy struct {
	sync.Mutex
	before func()
}

func (b *busy) Unlock() {
	b.before()
	b.Mutex.Unlock()
}

// A photo that arrives just as the running reader lets go: its own run found the reader busy, so the running one looks
// again after letting go, instead of the photo waiting for the next run.
func TestPhotoUploadedWhileTheReaderFinishesIsRead(t *testing.T) {
	w, fake := photoWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	fake.down(true)
	late := scanned(w, mum, "LATE")
	fake.down(false)
	arrived := []any{}
	w.Scans.Lock = &busy{before: func() {
		if len(arrived) > 0 {
			return
		}
		arrived = append(arrived, late["id"])
		w.Exec("UPDATE inbox_photos SET read_state = 'waiting' WHERE id = ?", late["id"])
		// Its own run: the reader is still busy
		if n := w.Scans.ReadWaiting(t.Context()); n != 0 {
			t.Errorf("%d read beside the reader", n)
		}
	}}
	scanned(w, mum, "FIRST")
	if len(arrived) != 1 {
		t.Errorf("%v", arrived)
	}
	wantStates(w, mum, "read", "read")
}

// The paper is thrown away: a photo that can't be kept is refused, and nothing of it stays.
func TestPhotoThatCannotBeStoredLeavesNothing(t *testing.T) {
	log := logged(t)
	t.Run("the folder can't be written", func(t *testing.T) {
		w := apitest.New(t, receiving)
		mum := registered(w, "mum", "mum@example.ch")
		// A file stands where the inbox's folder would be
		writeFile(w, "inbox", []byte("in the way"))
		scan(w, mum, apitest.Labeled("x"), "scan.jpg").Want(http.StatusInternalServerError)
		w.PostMail(apitest.WithPDF(apitest.Letter{}), secret).Want(http.StatusInternalServerError)
		kept, err := os.ReadDir(w.Settings.AttachmentsDir)
		if count(w, "inbox_photos") != 0 || count(w, "inbox_mails") != 0 || err != nil || len(kept) != 1 {
			t.Errorf("%d photos, %d mails, %v %v", count(w, "inbox_photos"), count(w, "inbox_mails"), kept, err)
		}
	})
	t.Run("the row can't be written", func(t *testing.T) {
		w := apitest.New(t, receiving)
		mum := registered(w, "mum", "mum@example.ch")
		for _, table := range []string{"inbox_photos", "inbox_mails"} {
			w.Exec("CREATE TRIGGER full_" + table + " BEFORE INSERT ON " + table +
				" BEGIN SELECT RAISE(ABORT, 'full'); END")
		}
		scan(w, mum, apitest.Labeled("x"), "scan.jpg").Want(http.StatusInternalServerError)
		w.PostMail(apitest.WithPDF(apitest.Letter{}), secret).Want(http.StatusInternalServerError)
		if len(inboxFiles(w)) != 0 {
			t.Errorf("%v", inboxFiles(w))
		}
	})
	if strings.Contains(log.String(), "mum@example.ch") {
		t.Errorf("an address in the log: %s", log)
	}
}

// The app stops while a photo is read: it is read again after the start.
func TestStopDuringAReading(t *testing.T) {
	w, fake := photoWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	asked := make(chan struct{})
	fake.during = func(ctx context.Context) {
		close(asked)
		<-ctx.Done()
	}
	// The AI's answer is then an error, as of a call cut off
	fake.err = context.Canceled
	id := w.Client(mum).Upload(photosPath, "scan.jpg", apitest.Labeled("x")).Want(http.StatusOK).JSON()["id"].(string)
	<-asked
	w.Scans.Cancel()
	w.Scans.Wait()
	wantStates(w, mum, "reading")
	if !exists(inboxFile(w, id)) {
		t.Fatal("the photo is gone")
	}
	// The next start
	fake.during, fake.err = nil, nil
	settings := w.Settings
	settings.AIToken, settings.AIProductID, settings.AIReadsPerHour = secretToken, secretProduct, 30
	next := api.NewScans(api.Deps{DB: w.DB, Settings: settings, AI: fake})
	if err := next.Resume(t.Context()); err != nil {
		t.Fatal(err)
	}
	next.Start(t.Context())
	for range 500 {
		if states(w, mum)[0] == "read" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	next.Cancel()
	next.Wait()
	wantStates(w, mum, "read")
}

// Go only: a photo that can't be read fails once and doesn't block those behind it.
func TestABrokenPhotoDoesNotBlockTheNext(t *testing.T) {
	w, _ := photoWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	broken := scan(w, mum, []byte("\x89PNG\r\n\x1a\nbroken"), "scan.png").Want(http.StatusOK).JSON()
	lost := scanned(w, mum, "LOST")
	scanned(w, mum, "GOOD")
	w.Exec("UPDATE inbox_photos SET read_state = 'waiting', draft = NULL")
	if err := os.Remove(filepath.Join(w.Settings.AttachmentsDir, "inbox", lost["id"].(string))); err != nil {
		t.Fatal(err)
	}
	if n := w.Scans.ReadWaiting(t.Context()); n != 1 {
		t.Errorf("%d read", n)
	}
	wantStates(w, mum, "failed", "failed", "read")
	w.Client(mum).Get(photosPath + "/" + broken["id"].(string) + "/thumbnail").Want(http.StatusInternalServerError)
}

// Go only: an upload is answered while the reader waits for the AI, and nothing of it holds the database.
func TestAnUploadDoesNotWaitForTheReader(t *testing.T) {
	w, fake := photoWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	answer := make(chan struct{})
	fake.during = func(context.Context) { <-answer }
	for _, text := range []string{"ONE", "TWO", "THREE"} {
		w.Client(mum).Upload(photosPath, "scan.jpg", apitest.Labeled(text)).Want(http.StatusOK)
	}
	id := photos(w, mum)[2]["id"].(string)
	w.Client(mum).Get(photosPath + "/" + id + "/thumbnail").Want(http.StatusOK)
	close(answer)
	w.Scans.Wait()
	wantStates(w, mum, "read", "read", "read")
}

// Go only: a removed person's photos stay and are listed; they are read on that person's reads.
func TestPhotosOfARemovedPerson(t *testing.T) {
	w := apitest.New(t)
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	id := scanned(w, dad, "x")["id"].(string)
	name := w.UserID(mum, "dad")
	w.RemoveIDFromHub(name)
	w.Client(mum).Delete(base + "/users/" + name).Want(http.StatusOK)
	rows := photos(w, mum)
	wantIDs(t, rows, id)
	if rows[0]["person_id"] != nil || rows[0]["person_name"] != nil || rows[0]["suggested_account_id"] != nil {
		t.Errorf("%v", rows[0])
	}
	if opened(w, mum, id)["attachment_id"] == "" {
		t.Error("can't be opened")
	}
}

// The draft in the database is the one Python stores, byte for byte: the two backends share it.
func TestTheStoredDraftIsPythons(t *testing.T) {
	w, fake := photoWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	fake.answer = `{"shop": "Bäckerei \"Zopf\"", "total": "4,00", "items": [` +
		`{"name": "Gipfeli", "amount": 1}, {"name": "Zopf", "amount": "CHF 2.95"}]}`
	scanned(w, mum, "x")
	var stored string
	if err := w.DB.QueryRow("SELECT draft FROM inbox_photos").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	// Printed by Python's receipt_ai.parse and json.dumps of this answer
	other := w.CategoryID("Unsorted")
	want := `{"shop": "B\u00e4ckerei \"Zopf\"", "date": "", "total": 4.0, "items": [` +
		`{"name": "Gipfeli", "amount": 1.0, "category_id": "` + other + `", "tag_ids": []}, ` +
		`{"name": "Zopf", "amount": 2.95, "category_id": "` + other + `", "tag_ids": []}], "difference": 0.05}`
	if stored != want {
		t.Errorf("%s\nwant %s", stored, want)
	}
}

// Python stores a draft with NaN or Infinity when the AI answers them. Such a row is shown without what was read; the
// others are listed as ever.
func TestAnUnreadableDraftDoesNotBreakTheList(t *testing.T) {
	w, _ := photoWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	broken, good := scanned(w, mum, "ONE")["id"].(string), scanned(w, mum, "TWO")["id"].(string)
	for _, total := range []string{"NaN", "Infinity"} {
		w.Exec("UPDATE inbox_photos SET draft = ? WHERE id = ?",
			`{"shop": "Migros", "date": "2026-10-20", "total": `+total+`, "items": [], "difference": 0}`, broken)
		rows := photos(w, mum)
		wantIDs(t, rows, broken, good)
		if rows[0]["shop"] != nil || rows[0]["total"] != nil || rows[1]["shop"] != "Migros" {
			t.Errorf("%s: %v", total, rows)
		}
		if got := opened(w, mum, broken); got["draft"] != nil {
			t.Errorf("%v", got)
		}
	}
	// The list reads a draft twice (duplicates, then the row), and says once that it can't
	var log bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(before)
	photos(w, mum)
	if n := strings.Count(log.String(), "draft can't be read"); n != 1 {
		t.Errorf("logged %d times: %s", n, log.String())
	}
	// Also when it was booked long ago: the list reads it to find duplicates
	w.Exec("UPDATE inbox_photos SET booked_at = taken_at WHERE id = ?", broken)
	wantIDs(t, photos(w, mum), good)
}

// A person's upload that needs the picture slot (reading a receipt) waits for the picture being worked on, not for the
// row of photos behind it.
func TestAnUploadDoesNotWaitForARowOfPhotos(t *testing.T) {
	w, fake := photoWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	large, mine := apitest.Picture(3000, 2000), apitest.Labeled("mine")
	fake.down(true)
	for range 6 {
		scan(w, mum, large, "scan.jpg").Want(http.StatusOK)
	}
	fake.down(false)
	w.Exec("UPDATE inbox_photos SET read_state = 'waiting'")
	// The photos prepared by the reader
	var prepared atomic.Int32
	begun, once := make(chan struct{}), sync.Once{}
	real := w.Scans.AI.Prepare
	w.Scans.AI.Prepare = func(ctx context.Context, name string, data []byte) ([]ai.Part, error) {
		if name == "mine.png" {
			return real(ctx, name, data)
		}
		once.Do(func() { close(begun) })
		defer prepared.Add(1)
		return real(ctx, name, data)
	}
	w.Scans.Wake()
	<-begun
	w.Client(mum).Upload(readPath, "mine.png", mine).Want(http.StatusOK)
	// The one in work, and one more if it ended before the upload had arrived; one more again may have been prepared
	// while the AI's answer to the upload was on its way
	if n := prepared.Load(); n > 3 {
		t.Errorf("%d photos were prepared first", n)
	}
	w.Scans.Wait()
	if n := prepared.Load(); n != 6 {
		t.Errorf("%d photos prepared", n)
	}
}
