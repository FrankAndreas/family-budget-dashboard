package api_test

// tests/test_inbound.py: receiving forwarded receipt mails (issue #57): only the headers are read, the mail waits
// unopened. All mails are invented.

import (
	"bytes"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ai"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/api"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/attachments"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
)

const (
	inboundPath = base + "/inbound"
	secret      = apitest.InboundSecret
)

// receiving is a world that takes mails.
func receiving(deps *api.Deps) { deps.Settings.InboundSecret = secret }

// registered is a parent with this address for forwarding.
func registered(w *apitest.World, name, address string) apitest.Headers {
	w.T.Helper()
	headers := w.Register(name, "PARENT").Headers
	if address != "" {
		path := base + "/users/" + w.UserID(headers, name) + "/emails"
		w.Client(headers).Post(path, M{"address": address}).Want(http.StatusOK)
	}
	return headers
}

func entries(w *apitest.World) []q.InboxMail {
	w.T.Helper()
	rows, err := q.New(w.DB).WaitingInboxMails(w.T.Context())
	if err != nil {
		w.T.Fatal(err)
	}
	return rows
}

// inboxFiles are the files of the inbox folder.
func inboxFiles(w *apitest.World) []string {
	w.T.Helper()
	out := []string{}
	for _, name := range w.Files() {
		if rest, ok := strings.CutPrefix(name, "inbox/"); ok {
			out = append(out, rest)
		}
	}
	return out
}

func inboxFile(w *apitest.World, id string) string {
	return filepath.Join(w.Settings.AttachmentsDir, "inbox", id)
}

func readInbox(w *apitest.World, id string) []byte {
	w.T.Helper()
	data, err := os.ReadFile(inboxFile(w, id))
	if err != nil {
		w.T.Fatal(err)
	}
	return data
}

func mailStatus(t *testing.T, r *apitest.Response, want string) {
	t.Helper()
	if got := r.Want(http.StatusOK).JSON()["status"]; got != want {
		t.Fatalf("status %v, want %s: %s", got, want, r.Body)
	}
}

func TestOffWithoutSecret(t *testing.T) {
	w := apitest.New(t)
	w.PostMail(apitest.WithPDF(apitest.Letter{}), secret).Want(http.StatusServiceUnavailable)
}

func TestWrongSecret(t *testing.T) {
	w := apitest.New(t, receiving)
	registered(w, "mum", "mum@example.ch")
	w.PostMail(apitest.WithPDF(apitest.Letter{}), "wrong").Want(http.StatusUnauthorized)
	w.PostMail(apitest.WithPDF(apitest.Letter{}), "").Want(http.StatusUnauthorized)
	if len(entries(w)) != 0 || len(inboxFiles(w)) != 0 {
		t.Error("a mail was taken")
	}
}

func TestTooBig(t *testing.T) {
	w := apitest.New(t, receiving)
	registered(w, "mum", "mum@example.ch")
	big := append([]byte("%PDF-"), bytes.Repeat([]byte("x"), 10*1024*1024)...)
	raw := apitest.Forwarded(apitest.Letter{Files: []apitest.File{{Name: "big.pdf", Type: "application/pdf", Data: big}}})
	w.PostMail(raw, secret).Want(http.StatusRequestEntityTooLarge)
	if len(entries(w)) != 0 || len(inboxFiles(w)) != 0 {
		t.Error("a mail was taken")
	}
}

func TestUnknownSenderIsRefused(t *testing.T) {
	w := apitest.New(t, receiving)
	registered(w, "mum", "mum@example.ch")
	w.PostMail(apitest.WithPDF(apitest.Letter{Sender: "stranger@example.ch"}), secret).Want(http.StatusForbidden)
	if len(entries(w)) != 0 || len(inboxFiles(w)) != 0 {
		t.Error("a mail was taken")
	}
}

func TestInactivePersonIsRefused(t *testing.T) {
	w := apitest.New(t, receiving)
	registered(w, "mum", "mum@example.ch")
	w.Exec("UPDATE users SET is_active = 0 WHERE username = 'mum'")
	w.PostMail(apitest.WithPDF(apitest.Letter{}), secret).Want(http.StatusForbidden)
}

func TestRegisteredSenderLandsInTheInbox(t *testing.T) {
	w := apitest.New(t, receiving)
	mum := registered(w, "mum", "mum@example.ch")
	raw := apitest.WithPDF(apitest.Letter{Sender: `"Mum" <MUM@Example.ch>`})
	r := w.PostMail(raw, secret)
	mailStatus(t, r, "stored")
	found := entries(w)
	if len(found) != 1 {
		t.Fatalf("%d entries", len(found))
	}
	e := found[0]
	if e.ID != r.JSON()["id"] || e.PersonID.String != w.UserID(mum, "mum") || e.FromAddr != "mum@example.ch" ||
		e.Subject != "WG: Ihre Bestellung" || e.AttachmentNames != `["beleg.pdf"]` || e.Size != int64(len(raw)) ||
		!e.SentAt.Valid {
		t.Errorf("%+v", e)
	}
	if !bytes.Equal(readInbox(w, e.ID), raw) {
		t.Error("the file is not the mail")
	}
}

func TestTwoFromAddressesAreRefused(t *testing.T) {
	w := apitest.New(t, receiving)
	registered(w, "mum", "mum@example.ch")
	registered(w, "dad", "dad@example.ch")
	raw := apitest.WithPDF(apitest.Letter{Sender: "mum@example.ch, dad@example.ch"})
	w.PostMail(raw, secret).Want(http.StatusForbidden)
}

func TestDuplicateMessageId(t *testing.T) {
	w := apitest.New(t, receiving)
	registered(w, "mum", "mum@example.ch")
	mailStatus(t, w.PostMail(apitest.WithPDF(apitest.Letter{}), secret), "stored")
	again := w.PostMail(apitest.WithPDF(apitest.Letter{}), secret).Want(http.StatusOK)
	if string(bytes.TrimSpace(again.Body)) != `{"status":"duplicate"}` {
		t.Errorf("%s", again.Body)
	}
	if len(entries(w)) != 1 || len(inboxFiles(w)) != 1 {
		t.Error("stored twice")
	}
}

func TestNoMessageIdIsStillDeduplicated(t *testing.T) {
	w := apitest.New(t, receiving)
	registered(w, "mum", "mum@example.ch")
	raw := apitest.WithPDF(apitest.Letter{NoMessageID: true})
	mailStatus(t, w.PostMail(raw, secret), "stored")
	mailStatus(t, w.PostMail(raw, secret), "duplicate")
	if found := entries(w); len(found) != 1 || !strings.HasPrefix(found[0].MessageID, "sha256:") {
		t.Errorf("%+v", found)
	}
}

func TestMalformedHeaders(t *testing.T) {
	w := apitest.New(t, receiving)
	registered(w, "mum", "mum@example.ch")
	raw := []byte("From: mum@example.ch\r\nSubject: Quittung \xff\xfe kaputt\r\nDate: not a date\r\n" +
		"Message-ID: <broken@example.ch>\r\n\r\nTotal 12.50\r\n")
	w.PostMail(raw, secret).Want(http.StatusOK)
	if found := entries(w); len(found) != 1 || found[0].Subject == "" || found[0].SentAt.Valid {
		t.Errorf("%+v", found)
	}
}

func TestNothingIsDecodedOnArrival(t *testing.T) {
	w, fake := aiWorld(t, receiving)
	w.Scans.AI.Prepare = refusePrepare(t)
	registered(w, "mum", "mum@example.ch")
	raw := apitest.Forwarded(apitest.Letter{Files: []apitest.File{
		{Name: "foto.png", Type: "image/png", Data: []byte("\x89PNG\r\n\x1a\nbroken")},
	}})
	w.PostMail(raw, secret).Want(http.StatusOK)
	if found := entries(w); len(found) != 1 || found[0].AttachmentNames != `["foto.png"]` {
		t.Errorf("%+v", found)
	}
	if fake.calls() != 0 {
		t.Error("the AI was asked")
	}
	// Nor can the inbox decode a picture or a PDF by itself: it imports neither
	files, err := filepath.Glob("../inbox/*.go")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, name := range files {
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imported := range file.Imports {
			for _, forbidden := range []string{"/receiptfiles", "/pdf", "/pictures", "image"} {
				if strings.HasSuffix(strings.Trim(imported.Path.Value, `"`), forbidden) {
					t.Errorf("%s imports %s", name, imported.Path.Value)
				}
			}
		}
	}
}

// loggedAll collects everything logged during the test, down to the debug lines.
func loggedAll(t *testing.T) *bytes.Buffer {
	t.Helper()
	out, before := &bytes.Buffer{}, slog.Default()
	// The handler writes one line at a time
	slog.SetDefault(slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(before) })
	return out
}

func TestSecretNeverInResponseOrLog(t *testing.T) {
	log := loggedAll(t)
	w := apitest.New(t, receiving)
	registered(w, "mum", "mum@example.ch")
	responses := []*apitest.Response{
		w.PostMail(apitest.WithPDF(apitest.Letter{}), secret),
		w.PostMail(apitest.WithPDF(apitest.Letter{}), "wrong-guess-123"),
		w.PostMail(apitest.WithPDF(apitest.Letter{Sender: "x@y.ch", Subject: "Geheimer Betreff"}), secret),
	}
	texts := []string{log.String()}
	for _, r := range responses {
		texts = append(texts, string(r.Body))
	}
	for _, text := range texts {
		for _, never := range []string{secret, "wrong-guess-123", "x@y.ch", "mum@example.ch", "Geheimer", "Brot"} {
			if strings.Contains(text, never) {
				t.Errorf("%q is in %s", never, text)
			}
		}
	}
	if !strings.Contains(log.String(), "mail refused") {
		t.Errorf("nothing logged: %s", log)
	}
}

// The NAS setup hands INBOUND_SECRET from .env to the backend (README_DOCKER, "Receipt mails").
func TestComposePassesTheSecret(t *testing.T) {
	for file, line := range map[string]string{
		"docker-compose.yml": "- INBOUND_SECRET=${INBOUND_SECRET:-}", ".env.example": "INBOUND_SECRET=",
	} {
		text, err := os.ReadFile(filepath.Join("../../..", file))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(text), line) {
			t.Errorf("%s does not have %s", file, line)
		}
	}
}

// unread fails the test if the body is read.
type unread struct{ t *testing.T }

func (u unread) Read([]byte) (int, error) {
	u.t.Error("the body was read")
	return 0, errors.New("not to be read")
}

// endless is a body that goes on and on, and counts what was taken of it.
type endless struct {
	taken int
	stop  error
	after int
}

func (e *endless) Read(p []byte) (int, error) {
	if e.after > 0 && e.taken >= e.after {
		return 0, e.stop
	}
	if e.taken > 3*attachments.MaxBytes {
		return 0, io.EOF
	}
	for i := range p {
		p[i] = 'x'
	}
	e.taken += len(p)
	return len(p), nil
}

// send posts a body that says this about its length (-1: nothing).
func send(w *apitest.World, secret string, body io.Reader, length int64) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, inboundPath, body)
	r.ContentLength = length
	if secret != "" {
		r.Header.Set("X-Inbound-Secret", secret)
	}
	out := httptest.NewRecorder()
	w.Handler.ServeHTTP(out, r)
	return out
}

func TestInboundSecret(t *testing.T) {
	log := loggedAll(t)
	w := apitest.New(t, receiving)
	for name, given := range map[string]string{
		"none": "", "wrong": "wrong", "of the right length": strings.Repeat("x", len(secret)),
		"a start": secret[:len(secret)-1], "longer": secret + "x", "another case": strings.ToUpper(secret),
	} {
		if got := send(w, given, unread{t}, -1); got.Code != http.StatusUnauthorized ||
			!strings.Contains(got.Body.String(), "Wrong inbound secret") {
			t.Errorf("%s: %d %s", name, got.Code, got.Body)
		}
	}
	off := apitest.New(t)
	for _, given := range []string{"", secret} {
		if got := send(off, given, unread{t}, -1); got.Code != http.StatusServiceUnavailable {
			t.Errorf("%q with the mails off: %d", given, got.Code)
		}
	}
	// Python reads a header as Latin-1: a secret with an umlaut matches in neither
	umlaut := apitest.New(t, func(deps *api.Deps) { deps.Settings.InboundSecret = "gehëim" })
	if got := send(umlaut, "gehëim", unread{t}, -1); got.Code != http.StatusUnauthorized {
		t.Errorf("umlaut: %d", got.Code)
	}
	if strings.Contains(log.String(), "another") || strings.Contains(log.String(), secret) {
		t.Errorf("logged: %s", log)
	}
}

// Go only: the limit holds before the body is read, and while it is, whatever Content-Length says.
func TestInboundBodyLimit(t *testing.T) {
	w := apitest.New(t, receiving)
	if got := send(w, secret, unread{t}, attachments.MaxBytes+1); got.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("announced: %d", got.Code)
	}
	for name, length := range map[string]int64{"no length": -1, "a false one": 100, "zero": 0} {
		body := &endless{}
		if got := send(w, secret, body, length); got.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("%s: %d %s", name, got.Code, got.Body)
		}
		if body.taken > attachments.MaxBytes+64*1024 {
			t.Errorf("%s: %d bytes read", name, body.taken)
		}
	}
	// A body cut off is no mail, however much of it arrived
	registered(w, "mum", "mum@example.ch")
	raw := apitest.WithPDF(apitest.Letter{})
	cut := io.MultiReader(bytes.NewReader(raw), &endless{stop: io.ErrUnexpectedEOF, after: 1})
	if got := send(w, secret, cut, int64(len(raw))*2); got.Code == http.StatusOK {
		t.Errorf("cut off: %d %s", got.Code, got.Body)
	}
	if len(entries(w)) != 0 || len(inboxFiles(w)) != 0 {
		t.Error("a mail was taken")
	}
}

// Go only: the same mail posted twice at once is one entry and one file.
func TestTheSameMailAtOnce(t *testing.T) {
	w := apitest.New(t, receiving)
	registered(w, "mum", "mum@example.ch")
	var wait sync.WaitGroup
	found := make([]string, 8)
	for i := range found {
		wait.Go(func() {
			r := w.PostMail(apitest.WithPDF(apitest.Letter{}), secret)
			found[i] = string(r.Body)
		})
	}
	wait.Wait()
	stored := slices.DeleteFunc(found, func(s string) bool { return strings.Contains(s, "duplicate") })
	if len(stored) != 1 || len(entries(w)) != 1 || len(inboxFiles(w)) != 1 {
		t.Errorf("%v %d %v", stored, len(entries(w)), inboxFiles(w))
	}
}

func refusePrepare(t *testing.T) prepareFunc {
	return func(_ ctxType, _ string, _ []byte) ([]ai.Part, error) {
		t.Error("decoded")
		return nil, errors.New("decoded on arrival")
	}
}

// Go only: the mails come through the tunnel, so its header, which closes the logins to the outside, closes nothing
// here; the secret does, from home and from outside.
func TestInboundThroughTheTunnel(t *testing.T) {
	w := apitest.New(t, receiving)
	registered(w, "mum", "mum@example.ch")
	outside := apitest.Headers{"Cf-Connecting-Ip": "203.0.113.7", "X-Inbound-Secret": secret}
	raw := apitest.Raw(apitest.WithPDF(apitest.Letter{}))
	mailStatus(t, w.Client(outside).Do(http.MethodPost, inboundPath, raw), "stored")
	outside["X-Inbound-Secret"] = "wrong"
	w.Client(outside).Do(http.MethodPost, inboundPath, raw).Want(http.StatusUnauthorized)
}

// Go only: a line that is left out ends the header before it, so what is folded under it names nobody (Python drops it
// too). The address in it is a family member's, the one Python reads a stranger's.
func TestACraftedFromIsNotTakenForAMember(t *testing.T) {
	w := apitest.New(t, receiving)
	registered(w, "max", "max@example.ch")
	for _, raw := range []string{
		"From: \"a@evil.ch\n:\n \" <max@example.ch>\n\n",
		"From: \"a@evil.ch\nFrom x\n \" <max@example.ch>\n\n",
		"From:\n:\n <max@example.ch>\n\n",
		"From: \"a@evil.ch\r\n:\r\n\t\" <max@example.ch>\r\n\r\n",
		"From: \"a@evil.ch\r:\r \" <max@example.ch>\r\r",
		"From:\nFrom: max@example.ch\n\n",
		"From: max@example.ch\nFrom: \"\n\n",
	} {
		w.PostMail([]byte(raw), secret).Want(http.StatusForbidden)
	}
	if len(entries(w)) != 0 || len(inboxFiles(w)) != 0 {
		t.Error("a mail was taken")
	}
}

// Some programs put the address where a name is missing, without quotes. Only the address itself may stand there.
func TestTheAddressAsTheName(t *testing.T) {
	w := apitest.New(t, receiving)
	registered(w, "max", "max@example.ch")
	registered(w, "dad", "dad@example.ch")
	for i, c := range []struct {
		from   string
		status int
	}{
		{"max@example.ch <max@example.ch>", http.StatusOK},
		{"MAX@Example.CH <max@example.ch>", http.StatusOK},
		{"max@example.ch <Max@EXAMPLE.ch>", http.StatusOK},
		{"a@evil.ch <max@example.ch>", http.StatusForbidden},
		{"dad@example.ch <max@example.ch>", http.StatusForbidden},
		{"max@example.ch <a@evil.ch>", http.StatusForbidden},
		{"max@example.ch <max@example.ch>, dad@example.ch", http.StatusForbidden},
		{"max@example.ch, max@example.ch <max@example.ch>", http.StatusForbidden},
	} {
		raw := apitest.Forwarded(apitest.Letter{Sender: c.from, MessageID: fmt.Sprintf("<%d@example.ch>", i)})
		if got := w.PostMail(raw, secret); got.Status != c.status {
			t.Errorf("%s: %d %s", c.from, got.Status, got.Body)
		}
	}
	for _, e := range entries(w) {
		if e.FromAddr != "max@example.ch" {
			t.Errorf("%+v", e)
		}
	}
	if len(entries(w)) != 3 {
		t.Errorf("%d taken", len(entries(w)))
	}
}
