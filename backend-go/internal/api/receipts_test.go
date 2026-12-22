package api_test

// tests/test_receipt_ai.py and test_receipt_concurrency.py: reading a receipt with the AI. The tests never call the real
// service: a scripted AI, or a fake transport under the real client.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ai"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/api"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pdf"
)

const (
	readPath      = base + "/receipts/read"
	statusPath    = base + "/receipts/status"
	secretToken   = "tok-SECRET-123"
	secretProduct = "pid-SECRET-456"
)

// scripted answers with a fixed text (or error) and remembers what it was sent; during runs while it "thinks".
type scripted struct {
	mu      sync.Mutex
	answer  string
	err     error
	sent    [][]ai.Part
	schemas []*ai.Schema
	during  func(context.Context)
}

func (s *scripted) Complete(ctx context.Context, parts []ai.Part, schema *ai.Schema) (string, error) {
	s.mu.Lock()
	s.sent, s.schemas = append(s.sent, parts), append(s.schemas, schema)
	during, answer, err := s.during, s.answer, s.err
	s.mu.Unlock()
	if during != nil {
		during(ctx)
	}
	return answer, err
}

func (s *scripted) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sent)
}

// text is all the texts the AI was sent.
func (s *scripted) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out strings.Builder
	for _, call := range s.sent {
		for _, part := range call {
			out.WriteString(part.Text + part.ImageURL + "\n")
		}
	}
	return out.String()
}

// aiOn switches the AI on with these secrets and reads per hour.
func aiOn(reads int) apitest.Option {
	return func(deps *api.Deps) {
		deps.Settings.AIToken, deps.Settings.AIProductID = secretToken, secretProduct
		deps.Settings.AIReadsPerHour = reads
	}
}

// aiWorld is a world with the AI on and scripted.
func aiWorld(t *testing.T, options ...apitest.Option) (*apitest.World, *scripted) {
	t.Helper()
	fake := &scripted{}
	with := append([]apitest.Option{aiOn(30), func(deps *api.Deps) { deps.AI = fake }}, options...)
	return apitest.New(t, with...), fake
}

func receiptAnswer(fields M) string {
	raw, err := json.Marshal(fields)
	if err != nil {
		panic(err)
	}
	return "Hier ist der Beleg:\n```json\n" + string(raw) + "\n```"
}

var small = apitest.Picture(240, 120)

func readFile(w *apitest.World, headers apitest.Headers, name string, data []byte) *apitest.Response {
	return w.Client(headers).Upload(readPath, name, data)
}

func readSmall(w *apitest.World, headers apitest.Headers) *apitest.Response {
	return readFile(w, headers, "beleg.png", small)
}

func rowCount(w *apitest.World, table string) (n int) {
	w.T.Helper()
	if err := w.DB.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil {
		w.T.Fatal(err)
	}
	return n
}

func detail(t *testing.T, r *apitest.Response, status int, want string) {
	t.Helper()
	r.Want(status)
	if got := r.Detail(); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestReceiptStatus(t *testing.T) {
	for _, c := range []struct {
		options []apitest.Option
		enabled bool
	}{
		{nil, false},
		{[]apitest.Option{aiOn(30)}, true},
		{[]apitest.Option{aiOn(0)}, false},
	} {
		w := apitest.New(t, c.options...)
		mum := w.Register("mum", "PARENT").Headers
		wantValues(t, w.Client(mum).Get(statusPath).Want(200).JSON(), M{"enabled": c.enabled})
	}
}

func TestReadingIsOffWithoutConfig(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	detail(t, readSmall(w, mum), 400, "Reading receipts is not set up")
}

func items(t *testing.T, body map[string]any) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, item := range body["draft"].(map[string]any)["items"].([]any) {
		out = append(out, item.(map[string]any))
	}
	return out
}

func TestDraftWithIds(t *testing.T) {
	w, fake := aiWorld(t)
	admin := w.AdminHeaders()
	velo := addTag(w, admin, "Velo", nil).Want(200).JSON()["id"]
	fake.answer = receiptAnswer(M{"shop": "Migros", "date": "2026-10-20", "total": 83.40, "items": []M{
		{"name": "Brot", "amount": "3,50", "category": "groceries", "tags": []string{}},
		{"name": "Velo-Hose", "amount": "CHF 79.90", "category": "Clothing", "tags": []string{"velo", "Erfunden"}},
	}})
	body := readSmall(w, admin).Want(200).JSON()
	if body["attachment_id"] == "" || body["attachment_id"] != body["attachment"].(map[string]any)["id"] {
		t.Error(body)
	}
	draft := body["draft"].(map[string]any)
	wantValues(t, draft, M{"shop": "Migros", "date": "2026-10-20", "total": 83.4, "difference": 0.0})
	lines := items(t, body)
	wantValues(t, lines[0], M{"name": "Brot", "amount": 3.5, "category_id": w.CategoryID("Groceries"), "tag_ids": []any{}})
	wantValues(t, lines[1], M{"name": "Velo-Hose", "amount": 79.9, "category_id": w.CategoryID("Clothing"),
		"tag_ids": []any{velo}})
}

func TestUnknownCategoryBecomesUnsortedAndDifference(t *testing.T) {
	w, fake := aiWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	fake.answer = receiptAnswer(M{"shop": "Coop", "date": "2026-10-20", "total": 10, "items": []M{
		{"name": "Ding", "amount": 7, "category": "Erfunden"},
		{"name": "Rabatt", "amount": -1.5, "category": "Groceries"},
		{"name": "Kaputt", "amount": "viel", "category": "Groceries"},
	}})
	body := readSmall(w, mum).Want(200).JSON()
	var unsorted any
	for _, c := range w.Client().Get(base + "/categories").Want(200).List() {
		if c["system_key"] == "UNSORTED" {
			unsorted = c["id"]
		}
	}
	lines := items(t, body)
	if lines[0]["category_id"] != unsorted || unsorted == nil {
		t.Error(lines[0])
	}
	for i, want := range []float64{7, -1.5, 0} {
		if lines[i]["amount"] != want {
			t.Error(i, lines[i])
		}
	}
	wantValues(t, body["draft"].(map[string]any), M{"difference": 4.5})
}

func TestMalformedAnswer(t *testing.T) {
	w, fake := aiWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	fake.answer = "Ich kann das nicht lesen."
	detail(t, readSmall(w, mum), 502, "The AI's answer could not be read")
}

func TestAiUnavailable(t *testing.T) {
	w, fake := aiWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	fake.err = ai.ErrUnavailable
	detail(t, readSmall(w, mum), 502, "The AI service can't be reached right now")
	// The read is counted and the file kept, as in Python
	if rowCount(w, "receipt_reads") != 1 || rowCount(w, "attachments") != 1 || len(w.Files()) != 1 {
		t.Error(rowCount(w, "receipt_reads"), rowCount(w, "attachments"), w.Files())
	}
}

func TestUnsupportedFile(t *testing.T) {
	w, fake := aiWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	detail(t, readFile(w, mum, "beleg.txt", []byte("hello")), 400, "This file can't be read")
	if fake.calls() != 0 {
		t.Error(fake.calls())
	}
}

var oneLine = receiptAnswer(M{"shop": "x", "date": "2026-10-20", "total": 1, "items": []M{
	{"name": "a", "amount": 1, "category": "Groceries"}}})

func TestRateLimit(t *testing.T) {
	w, fake := aiWorld(t, aiOn(2))
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	fake.answer = oneLine
	readSmall(w, mum).Want(200)
	readSmall(w, mum).Want(200)
	r := readSmall(w, mum).Want(429)
	if !strings.HasPrefix(fmt.Sprint(r.Detail()), "You have used up your receipt reads") {
		t.Error(r.Detail())
	}
	// Every person has their own allowance
	readSmall(w, dad).Want(200)
}

func TestReadsOverTheLimitStoreNothing(t *testing.T) {
	w, fake := aiWorld(t, aiOn(1))
	mum := w.Register("mum", "PARENT").Headers
	fake.answer = oneLine
	readSmall(w, mum).Want(200)
	if rowCount(w, "attachments") != 1 {
		t.Fatal(rowCount(w, "attachments"))
	}
	readSmall(w, mum).Want(429)
	if rowCount(w, "attachments") != 1 || fake.calls() != 1 || len(w.Files()) != 1 {
		t.Error(rowCount(w, "attachments"), fake.calls(), w.Files())
	}
}

// As take_read: a refusal removes the reads that are over an hour old all the same.
func TestARefusedReadStillRemovesOldReads(t *testing.T) {
	w, fake := aiWorld(t, aiOn(1))
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	fake.answer = oneLine
	start := w.Clock.Now()
	readSmall(w, mum).Want(200)
	w.Clock.Set(start.Add(30 * time.Minute))
	readSmall(w, dad).Want(200)
	w.Clock.Set(start.Add(70 * time.Minute))
	readSmall(w, dad).Want(429)
	if n := rowCount(w, "receipt_reads"); n != 1 {
		t.Error(n)
	}
}

func TestAnUnreadableFileUsesNoReadAndStoresNothing(t *testing.T) {
	w, fake := aiWorld(t, aiOn(1))
	mum := w.Register("mum", "PARENT").Headers
	readFile(w, mum, "beleg.txt", []byte("hello")).Want(400)
	// A receipt type, but nothing in it to read
	readFile(w, mum, "beleg.pdf", []byte("%PDF-1.4\n%fake but starts like a PDF\n")).Want(400)
	if rowCount(w, "attachments") != 0 || rowCount(w, "receipt_reads") != 0 {
		t.Error(rowCount(w, "attachments"), rowCount(w, "receipt_reads"))
	}
	fake.answer = oneLine
	readSmall(w, mum).Want(200)
}

// Reads are counted in the database, so a restart of the app doesn't reset them; reads older than an hour don't count.
func TestTheLimitIsKeptInTheDatabase(t *testing.T) {
	w, fake := aiWorld(t, aiOn(2))
	mum := w.Register("mum", "PARENT").Headers
	now := time.Now()
	for i, ago := range []time.Duration{50 * time.Minute, 61 * time.Minute} {
		w.Exec("INSERT INTO receipt_reads (id, user_id, read_at) VALUES (?, ?, ?)", strconv.Itoa(i), w.Row("mum").ID,
			now.Add(-ago).UTC().Format("2006-01-02 15:04:05.000000"))
	}
	fake.answer = oneLine
	readSmall(w, mum).Want(200)
	r := readSmall(w, mum).Want(429)
	// The oldest counting read (50 minutes ago) frees up in about 10 minutes
	if !strings.Contains(string(r.Body), "11 minutes") && !strings.Contains(string(r.Body), "10 minutes") {
		t.Error(r.Detail())
	}
	// Reads older than an hour are cleaned up
	if n := rowCount(w, "receipt_reads"); n != 2 {
		t.Error(n)
	}
}

func TestOnlyCategoriesAndTagsGoToTheAi(t *testing.T) {
	w, fake := aiWorld(t)
	admin := w.AdminHeaders()
	addTag(w, admin, "Velo", nil).Want(200)
	w.Client(admin).Post(base+"/accounts", M{"name": "Geheimkonto", "type": "BANK"}).Want(200)
	fake.answer = oneLine
	readFile(w, admin, "quittung.pdf", apitest.PDFWithText("Brot 3.50")).Want(200)
	sent := fake.text()
	for _, wanted := range []string{"Groceries", "Velo", "Brot 3.50"} {
		if !strings.Contains(sent, wanted) {
			t.Errorf("%q lacks %q", sent, wanted)
		}
	}
	for _, private := range []string{"Geheimkonto", "Admin", "Salary", "quittung", admin["Authorization"]} {
		if strings.Contains(sent, private) {
			t.Errorf("%q has %q", sent, private)
		}
	}
}

type aiTransport func(*http.Request) (*http.Response, error)

func (f aiTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func aiAnswer(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

// serviceWorld is a world with the real client, on a fake transport.
func serviceWorld(t *testing.T, serve aiTransport) *apitest.World {
	t.Helper()
	return apitest.New(t, aiOn(30), func(deps *api.Deps) { deps.AITransport = serve })
}

// noSecrets fails if the token or the product ID shows in a text.
func noSecrets(t *testing.T, texts ...string) {
	t.Helper()
	for _, text := range texts {
		for _, secret := range []string{secretToken, secretProduct} {
			if strings.Contains(text, secret) {
				t.Errorf("a secret in %q", text)
			}
		}
	}
}

// debugLog is everything logged from here to the test's end, debug lines too.
func debugLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	out, old := &bytes.Buffer{}, slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return out
}

func TestNoSecretInErrorsOrLogs(t *testing.T) {
	w := serviceWorld(t, func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer "+secretToken || !strings.Contains(r.URL.String(), secretProduct) {
			t.Error("not asked with the settings")
		}
		return aiAnswer(401, "Unauthorized "+secretToken), nil
	})
	mum := w.Register("mum", "PARENT").Headers
	logs := debugLog(t)
	r := readSmall(w, mum).Want(502)
	noSecrets(t, string(r.Body), logs.String())
	if !strings.Contains(logs.String(), "/chat/completions") {
		t.Errorf("%q", logs)
	}
}

// Go only: whatever goes wrong with the service, neither the token nor the product ID is told, and nothing of its answer.
func TestNoSecretsInLogs(t *testing.T) {
	leak := "leak " + secretToken + " " + secretProduct + " Muster"
	for name, serve := range map[string]aiTransport{
		"400":     func(*http.Request) (*http.Response, error) { return aiAnswer(400, leak), nil },
		"401":     func(*http.Request) (*http.Response, error) { return aiAnswer(401, leak), nil },
		"500":     func(*http.Request) (*http.Response, error) { return aiAnswer(500, leak), nil },
		"garbage": func(*http.Request) (*http.Response, error) { return aiAnswer(200, leak), nil },
		"no JSON": func(*http.Request) (*http.Response, error) {
			return aiAnswer(200, `{"choices": [{"message": {"content": "`+leak+`"}}]}`), nil
		},
		"timeout":  func(*http.Request) (*http.Response, error) { return nil, context.DeadlineExceeded },
		"no route": func(r *http.Request) (*http.Response, error) { return nil, errors.New("dial " + r.URL.String() + leak) },
		"cut off": func(*http.Request) (*http.Response, error) {
			response := aiAnswer(200, "")
			response.Body = io.NopCloser(io.MultiReader(strings.NewReader("{"), brokenReader{errors.New(leak)}))
			return response, nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := serviceWorld(t, serve)
			mum := w.Register("mum", "PARENT").Headers
			logs := debugLog(t)
			r := readSmall(w, mum).Want(502)
			// A question the service answers with no query is "unclear", as in Python
			status := 502
			if name == "no JSON" {
				status = 200
			}
			ask := w.Client(mum).Post(base+"/reports/ask", M{"question": "Groceries?"}).Want(status)
			noSecrets(t, string(r.Body), string(ask.Body), logs.String())
			for _, text := range []string{string(r.Body), string(ask.Body), logs.String()} {
				if strings.Contains(text, "Muster") {
					t.Errorf("the service's answer in %q", text)
				}
			}
		})
	}
}

type brokenReader struct{ err error }

func (b brokenReader) Read([]byte) (int, error) { return 0, b.err }

func TestAIRedirectIsNotFollowed(t *testing.T) {
	var asked []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Header.Get("Authorization"))
	}))
	defer other.Close()
	calls := 0
	w := serviceWorld(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.infomaniak.com" {
			asked = append(asked, r.URL.String())
		}
		calls++
		response := aiAnswer(302, "")
		response.Header.Set("Location", other.URL+"/elsewhere")
		return response, nil
	})
	mum := w.Register("mum", "PARENT").Headers
	readSmall(w, mum).Want(502)
	if calls != 1 || len(asked) != 0 {
		t.Error(calls, asked)
	}
}

// Go only: once the service refuses a schema, it is left out for as long as the app runs.
func TestASchemaRefusedOnceIsNotSentAgain(t *testing.T) {
	var bodies []string
	w := serviceWorld(t, func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(body))
		if strings.Contains(string(body), "response_format") {
			return aiAnswer(422, "{}"), nil
		}
		return aiAnswer(200, `{"choices": [{"message": {"content": "{}"}}]}`), nil
	})
	mum := w.Register("mum", "PARENT").Headers
	for range 2 {
		w.Client(mum).Post(base+"/reports/ask", M{"question": "Groceries?"}).Want(200)
	}
	if len(bodies) != 3 || strings.Contains(bodies[2], "response_format") {
		t.Error(len(bodies), bodies)
	}
}

func client(serve aiTransport) *ai.Infomaniak {
	return &ai.Infomaniak{
		Settings: ai.Settings{Token: "t", ProductID: "p", Model: "m", ReadsPerHour: 30}, Transport: serve,
	}
}

var question = []ai.Part{{Text: "q"}}

// service remembers the request bodies, and optionally refuses response_format.
func service(refuse bool, bodies *[]map[string]any) aiTransport {
	return func(r *http.Request) (*http.Response, error) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			return nil, err
		}
		*bodies = append(*bodies, body)
		if _, asked := body["response_format"]; asked && refuse {
			return aiAnswer(400, ""), nil
		}
		return aiAnswer(200, `{"choices": [{"message": {"content": "{}"}}]}`), nil
	}
}

var objectSchema = ai.Schema(`{"type": "object"}`)

func complete(t *testing.T, c *ai.Infomaniak, schema *ai.Schema) {
	t.Helper()
	if got, err := c.Complete(t.Context(), question, schema); got != "{}" || err != nil {
		t.Fatal(got, err)
	}
}

func TestSchemaIsSentAsResponseFormat(t *testing.T) {
	var bodies []map[string]any
	complete(t, client(service(false, &bodies)), &objectSchema)
	wantValues(t, bodies[0], M{"response_format": map[string]any{
		"type": "json_schema", "json_schema": map[string]any{"name": "answer", "schema": map[string]any{"type": "object"},
			"strict": true},
	}})
}

func TestSchemaRefusedIsDroppedForGood(t *testing.T) {
	var bodies []map[string]any
	c := client(service(true, &bodies))
	complete(t, c, &objectSchema)
	if len(bodies) != 2 || bodies[1]["response_format"] != nil {
		t.Fatal(bodies)
	}
	complete(t, c, &objectSchema)
	if len(bodies) != 3 || bodies[2]["response_format"] != nil {
		t.Error(bodies)
	}
}

func TestNoSchemaNoResponseFormat(t *testing.T) {
	var bodies []map[string]any
	complete(t, client(service(false, &bodies)), nil)
	if _, sent := bodies[0]["response_format"]; sent {
		t.Error(bodies)
	}
}

func TestLimitMessagePerUse(t *testing.T) {
	w := apitest.New(t)
	w.Register("mum", "PARENT")
	id, ctx := w.Row("mum").ID, t.Context()
	if err := ai.TakeRead(ctx, w.DB, id, 1, time.Now(), ai.ReceiptReads); err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, key := range []string{ai.ReceiptReads, ai.Questions} {
		err := ai.TakeRead(ctx, w.DB, id, 1, time.Now(), key)
		if err == nil {
			t.Fatal("taken")
		}
		texts = append(texts, err.Error())
	}
	if !strings.Contains(texts[0], "receipt reads") || !strings.Contains(texts[1], "AI questions") {
		t.Error(texts)
	}
}

func TestAnswerParsingDirectly(t *testing.T) {
	categories := map[string]string{"groceries": "g-id"}
	d, err := ai.Parse(`{"shop": "A", "date": "2026-10-01", "total": "5.00", "items": [{"name": "`+strings.Repeat("x", 200)+
		`", "amount": 5, "category": "Groceries"}]}`, categories, nil, "u-id")
	if err != nil || len(d.Items[0].Name) != 120 || d.Items[0].CategoryID != "g-id" {
		t.Error(d, err)
	}
	many := `{"total": 1, "items": [` + strings.TrimSuffix(strings.Repeat(`{"name": "a", "amount": 0.01, "category": "x"},`, 150), ",") + `]}`
	if d, err = ai.Parse(many, categories, nil, "u-id"); err != nil || len(d.Items) != 100 {
		t.Error(err)
	}
}

// Go only: an article with a rule keeps the rule's category (test_article_suggestions.py).
func TestAiDraftTakesTheRule(t *testing.T) {
	w, fake := aiWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	kinder := addTag(w, mum, "Kinder", nil).Want(200).JSON()["id"]
	w.Client(mum).Post(rulesPath, M{"name": "brot ", "category_id": w.CategoryID("Other Expense"),
		"tag_ids": []any{kinder}}).Want(200)
	fake.answer = receiptAnswer(M{"shop": "x", "total": 3.5, "items": []M{{"name": "Brot", "amount": 3.5, "category": "Groceries"}}})
	lines := items(t, readSmall(w, mum).Want(200).JSON())
	if len(lines) != 1 {
		t.Fatal(lines)
	}
	wantValues(t, lines[0], M{"name": "Brot", "category_id": w.CategoryID("Other Expense"), "tag_ids": []any{kinder},
		"source": "rule"})
}

// within runs f and fails if it takes longer than a second.
func within(t testing.TB, what string, f func()) {
	t.Helper()
	start := time.Now()
	f()
	if took := time.Since(start); took > time.Second {
		t.Errorf("%s took %v", what, took)
	}
}

// while: the app answers others, and books, while a receipt is being read.
func meanwhile(w *apitest.World, headers apitest.Headers) {
	w.T.Helper()
	account := w.CreateAccount(headers, "Konto "+strconv.Itoa(rowCount(w, "accounts")))
	within(w.T, "health", func() { w.Client().Get("/health").Want(200) })
	within(w.T, "a booking", func() { w.AddTransaction(headers, account, w.CategoryID("Groceries"), 5, nil).Want(200) })
}

func TestReadingDoesNotBlockOtherRequests(t *testing.T) {
	w, fake := aiWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	asked, release := make(chan struct{}), make(chan struct{})
	fake.answer = oneLine
	fake.during = func(context.Context) {
		asked <- struct{}{}
		<-release
	}
	done := make(chan *apitest.Response, 1)
	go func() { done <- readSmall(w, mum) }()
	<-asked
	meanwhile(w, mum)
	close(release)
	(<-done).Want(200)
}

func TestBookingWhileAPDFIsRead(t *testing.T) {
	w, fake := aiWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	if err := os.WriteFile(filepath.Join(dir, "pdftotext"),
		[]byte("#!/bin/sh\ntouch "+started+"\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	old := pdf.Default.Timeout
	pdf.Default.Timeout = 3 * time.Second
	defer func() { pdf.Default.Timeout = old }()
	done := make(chan *apitest.Response, 1)
	go func() { done <- readFile(w, mum, "beleg.pdf", apitest.PDFWithText("Brot 3.50")) }()
	for range 200 {
		if _, err := os.Stat(started); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	meanwhile(w, mum)
	select {
	case r := <-done:
		t.Fatalf("done before the tool: %s", r.Body)
	default:
	}
	detail(t, <-done, 400, "This file can't be read")
	if fake.calls() != 0 || rowCount(w, "receipt_reads") != 0 {
		t.Error(fake.calls(), rowCount(w, "receipt_reads"))
	}
}

// upload is the form of one file.
func upload(t *testing.T, name string, data []byte) (body []byte, contentType string) {
	t.Helper()
	var out bytes.Buffer
	form := multipart.NewWriter(&out)
	part, err := form.CreateFormFile("file", name)
	if err == nil {
		_, err = part.Write(data)
	}
	if err == nil {
		err = form.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	return out.Bytes(), form.FormDataContentType()
}

// Python runs the reading in a thread that a client's hang-up doesn't stop: it goes on to the end, and the file stays.
func TestAHangUpDoesNotStopTheReading(t *testing.T) {
	w, fake := aiWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	ctx, hangUp := context.WithCancel(t.Context())
	var seen error
	fake.answer = oneLine
	fake.during = func(asking context.Context) {
		hangUp()
		time.Sleep(50 * time.Millisecond)
		seen = asking.Err()
	}
	body, kind := upload(t, "beleg.png", small)
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, readPath, bytes.NewReader(body))
	request.Header.Set("Content-Type", kind)
	request.Header.Set("Authorization", mum["Authorization"])
	recorder := httptest.NewRecorder()
	w.Handler.ServeHTTP(recorder, request)
	if seen != nil || recorder.Code != 200 {
		t.Error(seen, recorder.Code, recorder.Body)
	}
	if rowCount(w, "receipt_reads") != 1 || rowCount(w, "attachments") != 1 {
		t.Error(rowCount(w, "receipt_reads"), rowCount(w, "attachments"))
	}
}

// slowPDFs makes pdftotext hang for a file that says SLOW and read every other one; the file it gives notes each start
// of a slow one.
func slowPDFs(t *testing.T) (starts func() int) {
	t.Helper()
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	script := "#!/bin/sh\nif grep -q SLOW; then echo x >> " + started + "; exec sleep 60; fi\necho 'Brot 3.50'\n"
	if err := os.WriteFile(filepath.Join(dir, "pdftotext"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return func() int {
		raw, _ := os.ReadFile(started)
		return strings.Count(string(raw), "x")
	}
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never: " + what)
		}
	}
}

// sendReceipt uploads with a context of its own; the channel gets the status once the app is done with the request.
func sendReceipt(t *testing.T, ctx context.Context, w *apitest.World, headers apitest.Headers, data []byte) <-chan int {
	t.Helper()
	body, kind := upload(t, "beleg.pdf", data)
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, readPath, bytes.NewReader(body))
	request.Header.Set("Content-Type", kind)
	request.Header.Set("Authorization", headers["Authorization"])
	done := make(chan int, 1)
	go func() {
		recorder := httptest.NewRecorder()
		w.Handler.ServeHTTP(recorder, request)
		done <- recorder.Code
	}()
	return done
}

func toolLimit(t *testing.T, limit time.Duration) {
	old := pdf.Default.Timeout
	pdf.Default.Timeout = limit
	t.Cleanup(func() { pdf.Default.Timeout = old })
}

// A file is prepared only while its sender is there: who hangs up stops waiting and working at once, and nothing of
// theirs is stored or counted.
func TestUploadsWhoseSenderLeftFreeTheirPlace(t *testing.T) {
	w, fake := aiWorld(t)
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	fake.answer = oneLine
	starts := slowPDFs(t)
	// Longer than the test waits: only the hang-up ends a tool here
	toolLimit(t, 20*time.Second)
	ctx, hangUp := context.WithCancel(t.Context())
	defer hangUp()
	var slow []<-chan int
	for range 4 {
		slow = append(slow, sendReceipt(t, ctx, w, mum, apitest.PDFWithText("SLOW")))
	}
	waitFor(t, "a slow tool", func() bool { return starts() == 1 })
	hangUp()
	gone := time.After(5 * time.Second)
	for _, done := range slow {
		select {
		case <-done:
		case <-gone:
			t.Fatal("still at work for a sender that left")
		}
	}
	select {
	case status := <-sendReceipt(t, t.Context(), w, dad, apitest.PDFWithText("Brot 3.50")):
		if status != 200 {
			t.Error(status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the good PDF waits behind those that left")
	}
	if rowCount(w, "receipt_reads") != 1 || rowCount(w, "attachments") != 1 || fake.calls() != 1 {
		t.Error(rowCount(w, "receipt_reads"), rowCount(w, "attachments"), fake.calls())
	}
}

// One limit for preparing a file, waiting for the PDF tool included: it says the file can't be read, and nothing is
// stored or counted.
func TestPreparingAReceiptHasOneTimeLimit(t *testing.T) {
	w, fake := aiWorld(t, func(deps *api.Deps) { deps.ReceiptTimeout = 500 * time.Millisecond })
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	starts := slowPDFs(t)
	toolLimit(t, 20*time.Second)
	first := make(chan *apitest.Response, 1)
	go func() { first <- readFile(w, mum, "beleg.pdf", apitest.PDFWithText("SLOW")) }()
	waitFor(t, "the slow tool", func() bool { return starts() == 1 })
	// Waits for the first one's tool, and gives up at its own limit or takes its place
	second := make(chan *apitest.Response, 1)
	go func() { second <- readFile(w, dad, "beleg.pdf", apitest.PDFWithText("SLOW")) }()
	for _, done := range []chan *apitest.Response{first, second} {
		select {
		case r := <-done:
			detail(t, r, 400, "This file can't be read")
		case <-time.After(5 * time.Second):
			t.Fatal("no limit")
		}
	}
	if fake.calls() != 0 || rowCount(w, "receipt_reads") != 0 || rowCount(w, "attachments") != 0 {
		t.Error(fake.calls(), rowCount(w, "receipt_reads"), rowCount(w, "attachments"))
	}
}

// A good PDF is read soon after several bad ones whose senders left.
func TestAGoodPDFAfterBadOnesWhoseSendersLeft(t *testing.T) {
	w, fake := aiWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	fake.answer = oneLine
	slowPDFs(t)
	toolLimit(t, 20*time.Second)
	var slow []<-chan int
	for range 8 {
		ctx, hangUp := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer hangUp()
		slow = append(slow, sendReceipt(t, ctx, w, mum, apitest.PDFWithText("SLOW")))
	}
	start := time.Now()
	select {
	case status := <-sendReceipt(t, t.Context(), w, mum, apitest.PDFWithText("Brot 3.50")):
		if status != 200 {
			t.Error(status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waited", time.Since(start))
	}
	for _, done := range slow {
		<-done
	}
}
