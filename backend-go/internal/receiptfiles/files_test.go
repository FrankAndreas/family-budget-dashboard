package receiptfiles_test

// tests/test_receipt_files.py: what the AI gets from a receipt file. Invented data.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/go/pictures"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ai"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/mail"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pdf"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/receiptfiles"
)

func TestMain(m *testing.M) {
	if err := pictures.Start(); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

func content(t *testing.T, kind string, data []byte) []ai.Part {
	t.Helper()
	parts, err := receiptfiles.Content(t.Context(), kind, data)
	if err != nil {
		t.Fatal(err)
	}
	return parts
}

// onlyText is the text of the one part, which is a text.
func onlyText(t *testing.T, parts []ai.Part) string {
	t.Helper()
	if len(parts) != 1 || parts[0].ImageURL != "" {
		t.Fatalf("want one text, got %d parts", len(parts))
	}
	return parts[0].Text
}

// picture decodes the part's JPEG.
func picture(t *testing.T, part ai.Part) ([]byte, image.Point) {
	t.Helper()
	encoded, ok := strings.CutPrefix(part.ImageURL, "data:image/jpeg;base64,")
	if !ok || part.Text != "" {
		t.Fatalf("no JPEG: %.40q", part.ImageURL+part.Text)
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || format != "jpeg" {
		t.Fatal(format, err)
	}
	return raw, image.Pt(config.Width, config.Height)
}

func unreadable(t *testing.T, kind string, data []byte) {
	t.Helper()
	parts, err := receiptfiles.Content(t.Context(), kind, data)
	if !errors.Is(err, receiptfiles.ErrUnreadable) {
		t.Errorf("got %d parts and %v, want unreadable", len(parts), err)
	}
}

func TestAPhotoIsShrunkTo1600Px(t *testing.T) {
	parts := content(t, "image/png", apitest.Picture(2400, 1200))
	if len(parts) != 1 {
		t.Fatal(len(parts))
	}
	if _, size := picture(t, parts[0]); size != image.Pt(1600, 800) {
		t.Error(size)
	}
}

func TestAPdfWithTextSendsItsText(t *testing.T) {
	text := onlyText(t, content(t, "application/pdf", apitest.PDFWithText("Migros Bern", "Brot 3.50", "Total 3.50")))
	if !strings.Contains(text, "Brot 3.50") {
		t.Errorf("%q", text)
	}
}

func TestAScannedPdfSendsItsPagesAtMostFive(t *testing.T) {
	parts := content(t, "application/pdf", apitest.PDFScanned(7))
	if len(parts) != 5 {
		t.Fatal(len(parts))
	}
	for _, part := range parts {
		// 4 × 5⅓ inches at 150 dpi, as Python renders it
		if _, size := picture(t, part); size != image.Pt(600, 800) {
			t.Error(size)
		}
	}
}

func TestHtmlMailWithoutScripts(t *testing.T) {
	data := apitest.Mail("", "<html><script>steal()</script><p>Total CHF 12.50</p></html>", nil)
	text := onlyText(t, content(t, "message/rfc822", data))
	if !strings.Contains(text, "12.50") || strings.Contains(text, "steal") {
		t.Errorf("%q", text)
	}
}

func TestPlainMailText(t *testing.T) {
	text := onlyText(t, content(t, "message/rfc822", apitest.Mail("Danke!\nKaffee 4.20\nTotal 4.20", "", nil)))
	if !strings.Contains(text, "Kaffee 4.20") {
		t.Errorf("%q", text)
	}
}

func TestMailWithAPdfAndNoAmountsReadsThePdf(t *testing.T) {
	data := apitest.Mail("Ihre Quittung im Anhang.", "", apitest.PDFWithText("Velo-Hose 79.90"))
	text := onlyText(t, content(t, "message/rfc822", data))
	if !strings.Contains(text, "Velo-Hose 79.90") {
		t.Errorf("%q", text)
	}
}

func TestEmptyMailIsUnreadable(t *testing.T) {
	unreadable(t, "message/rfc822", apitest.Mail("", "", nil))
}

// Personal data the AI doesn't need is taken out of a text before it is sent (2026-10-24 review). Invented data.
const forwarded = `Hallo, der Beleg.

---------- Forwarded message ---------
Von: Max Muster <max.muster@example.ch>
Date: Fri, 23 Oct 2026 at 10:12
Subject: Ihre Bestellung 4711
To: <familie@example.ch>
An: Erika Beispiel
Cc: Beispiel AG <info@example.ch>

Lieferadresse: Musterweg 1, 8000 Zürich, Tel. +41 79 123 45 67
Rückfragen: 044 123 45 67 oder 0041 44 123 45 67
Brot 3.50
Total 3.50
`

func leftOut(t *testing.T, text string, personal ...string) {
	t.Helper()
	for _, p := range personal {
		if strings.Contains(text, p) {
			t.Errorf("%q still has %q", text, p)
		}
	}
}

func kept(t *testing.T, text string, wanted ...string) {
	t.Helper()
	for _, w := range wanted {
		if !strings.Contains(text, w) {
			t.Errorf("%q lost %q", text, w)
		}
	}
}

func TestMailTextLeavesOutAddressesPhonesAndHeaderLines(t *testing.T) {
	text := onlyText(t, content(t, "message/rfc822", apitest.Mail(forwarded, "", nil)))
	leftOut(t, text, "@", "Max Muster", "Erika Beispiel", "Beispiel AG", "79 123", "044 123", "44 123")
	kept(t, text, "Ihre Bestellung 4711", "Brot 3.50", "Total 3.50")
}

func TestPdfTextLeavesOutAddressesAndPhones(t *testing.T) {
	data := apitest.PDFWithText("Kontakt info@example.ch, 044 123 45 67", "Velo-Hose 79.90", "Total 79.90")
	text := onlyText(t, content(t, "application/pdf", data))
	leftOut(t, text, "@", "123 45 67")
	kept(t, text, "Velo-Hose 79.90")
}

// What a PDF's layout does to a receipt: columns side by side, so a header stands in the middle of a line.
func TestTwoColumnPDF(t *testing.T) {
	row := func(y int, left, middle, amount string) []apitest.Text {
		return []apitest.Text{{X: 40, Y: y, S: left}, {X: 220, Y: y, S: middle}, {X: 480, Y: y, S: amount}}
	}
	data := apitest.PDFAt(slices.Concat(
		row(760, "Muster Laden", "An: Max Muster", "3.50"),
		row(740, "Fragen", "079   123   45   67", "12.80"),
		row(720, "Zahlbar", "CH93 0076 2011 6238 5295 7", "99.00"),
		row(700, "Brot", "Von:         Erika Beispiel", "1.20"),
		row(680, "Milch", "to: zoe@example.ch", "2.40"),
		[]apitest.Text{{X: 370, Y: 680, S: "Kasse 2"}},
		row(660, "Zopf", "Deutsche Bank DE89 3704 0044 0532 0130 00", "4.10"),
		[]apitest.Text{{X: 40, Y: 640, S: "Kundin an: Frida Muster"}, {X: 480, Y: 640, S: "5.60"}},
		[]apitest.Text{{X: 40, Y: 620, S: "Von: Hans Muster"}},
	)...)
	text := onlyText(t, content(t, "application/pdf", data))
	leftOut(t, text, "Max Muster", "Erika", "Beispiel", "Frida", "Hans", "123", "6238", "5295", "3704", "0532", "@")
	kept(t, text, "Muster Laden", "3.50", "12.80", "99.00", "1.20", "2.40", "4.10", "5.60", "Kasse 2", "Brot")
}

// Go only: more columns than a PDF's layout gives are cut too.
func TestPersonalTextInColumns(t *testing.T) {
	for in, want := range map[string]string{
		"Brot   An: Max Muster   3.50":           "Brot      3.50",
		"Brot An:\tMax Muster\t3.50":             "Brot \t3.50",
		"x  Antwort   an :   Erika   y":          "x     y",
		"Tel 079   123   45   67   3.50":         "Tel [Tel.]   3.50",
		"0041\u00a044\u00a0123\u00a045\u00a067":  "[Tel.]",
		"IBAN CH9300762011623852957   8.00":      "IBAN [IBAN]   8.00",
		"ch93 0076 2011 6238 5295 7 TOTAL 8.00":  "[IBAN] TOTAL 8.00",
		"GB29 NWBK 6016 1331 9268 19   8.00":     "[IBAN]   8.00",
		"An: 079   123 45 67   3.50":             "",
		"Ref AB12 ROGGEN BROT VOLL KORN":         "Ref AB12 ROGGEN BROT VOLL KORN",
		"Brot   3.50\nTotal an der Kasse   3.50": "Brot   3.50\nTotal an der Kasse   3.50",
	} {
		if got := receiptfiles.WithoutPersonal(in, true); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

type filters struct {
	Personal []struct{ Text, Out string }
	HTML     []struct{ HTML, Out string }
	Mails    []struct {
		Name       string
		Raw        []byte
		Text       *string
		Unreadable bool
		Attachment string
		Data       []byte
	}
}

func table(t *testing.T) (out filters) {
	t.Helper()
	raw, err := os.ReadFile("testdata/filters.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPersonalTextAsPython(t *testing.T) {
	cases := table(t).Personal
	if len(cases) < 20 {
		t.Fatal(len(cases))
	}
	for _, c := range cases {
		if got := receiptfiles.WithoutPersonal(c.Text, false); got != c.Out {
			t.Errorf("%q: got %q, want %q", c.Text, got, c.Out)
		}
		// In a PDF's text at least as much goes: nothing Python holds back is left
		wide := receiptfiles.WithoutPersonal(c.Text, true)
		for _, marker := range []string{"@example.ch", "123 45 67", "Max Muster", "Erika"} {
			if !strings.Contains(c.Out, marker) && strings.Contains(wide, marker) {
				t.Errorf("%q: the PDF filter leaves %q: %q", c.Text, marker, wide)
			}
		}
	}
}

func TestHTMLTextAsPython(t *testing.T) {
	for _, c := range table(t).HTML {
		if got := mail.HTMLText(c.HTML); got != c.Out {
			t.Errorf("%q: got %q, want %q", c.HTML, got, c.Out)
		}
	}
}

func TestMailsAsPython(t *testing.T) {
	cases := table(t).Mails
	if len(cases) < 30 {
		t.Fatal(len(cases))
	}
	for _, c := range cases {
		parts, err := receiptfiles.Content(t.Context(), "message/rfc822", c.Raw)
		switch {
		case c.Attachment != "":
			// The attachment is what is read: the same file, read as that type
			attached, attachedErr := receiptfiles.Content(t.Context(), c.Attachment, c.Data)
			if !slices.Equal(parts, attached) || (err == nil) != (attachedErr == nil) {
				t.Errorf("%s: not what the attached %s gives: %v %v %v", c.Name, c.Attachment, parts, err, attachedErr)
			}
		case c.Unreadable:
			if !errors.Is(err, receiptfiles.ErrUnreadable) {
				t.Errorf("%s: %v %v, want unreadable", c.Name, parts, err)
			}
		default:
			if err != nil || len(parts) != 1 || parts[0].Text != *c.Text {
				t.Errorf("%s: got %q %v, want %q", c.Name, parts, err, *c.Text)
			}
		}
	}
}

func TestPhotoStandsUpright(t *testing.T) {
	// Orientation 6: the camera lay on its side, the picture is to be turned a quarter
	photo := apitest.Photo(2000, 1000, 6, "46.95N 7.44E Musterweg 1")
	parts := content(t, "image/jpeg", photo)
	raw, size := picture(t, parts[0])
	if size != image.Pt(800, 1600) {
		t.Error(size)
	}
	for _, private := range []string{"Exif", "Musterweg", "46.95"} {
		if bytes.Contains(raw, []byte(private)) {
			t.Errorf("the picture still has %q", private)
		}
	}
}

func TestAPictureOfTooManyPixelsAndABrokenOneAreUnreadable(t *testing.T) {
	unreadable(t, "image/png", apitest.Picture(100, 100)[:60])
	unreadable(t, "image/jpeg", []byte("\xff\xd8\xff nothing"))
	// 20000 × 9000 = 180 million pixels, in a header alone
	huge := bytes.Clone(apitest.Picture(4, 4))
	copy(huge[16:24], []byte{0, 0, 0x4e, 0x20, 0, 0, 0x23, 0x28})
	unreadable(t, "image/png", huge)
	unreadable(t, "text/plain", []byte("hello"))
}

// standIn puts scripts in place of Poppler's tools for one test, with this time limit.
func standIn(t *testing.T, limit time.Duration, scripts map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, script := range scripts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	old := pdf.Default.Timeout
	pdf.Default.Timeout = limit
	t.Cleanup(func() { pdf.Default.Timeout = old })
	return dir
}

// gone says whether no process runs under this pid any more (one that only waits to be collected is gone).
func gone(pid int) bool {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	_, after, _ := strings.Cut(string(stat), ") ")
	return strings.HasPrefix(after, "Z")
}

func pids(t *testing.T, file string) (found []int) {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range strings.Fields(string(raw)) {
		pid, err := strconv.Atoi(field)
		if err != nil {
			t.Fatal(err)
		}
		found = append(found, pid)
	}
	return found
}

func allGone(t *testing.T, found []int) {
	t.Helper()
	for _, pid := range found {
		deadline := time.Now().Add(2 * time.Second)
		for !gone(pid) {
			if time.Now().After(deadline) {
				t.Errorf("process %d is still there", pid)
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func TestHostilePDFs(t *testing.T) {
	whole := apitest.PDFWithText("Brot 3.50")
	unreadable(t, "application/pdf", whole[:len(whole)/3])
	unreadable(t, "application/pdf", []byte("%PDF-1.4\n%fake but starts like a PDF\n"))
	// A password nobody gave: the empty one doesn't open it
	locked := apitest.PDFOfPages("/Encrypt << /Filter /Standard /V 1 /R 2 /P -4 /O <"+strings.Repeat("11", 32)+
		"> /U <"+strings.Repeat("22", 32)+"> >> /ID [<0123456789abcdef> <0123456789abcdef>] ",
		apitest.Page{Width: 595, Height: 842, Stream: "BT /F1 10 Tf 40 700 Td (Brot 3.50) Tj ET"})
	unreadable(t, "application/pdf", locked)
	// A page of 200 × 200 inches is drawn small, not as 30000 × 30000 pixels
	start := time.Now()
	huge := content(t, "application/pdf", apitest.PDFOfPages("", apitest.Page{Width: 14400, Height: 14400, Stream: ""}))
	if _, size := picture(t, huge[0]); len(huge) != 1 || size != image.Pt(1600, 1600) {
		t.Error(len(huge), size)
	}
	// ... also when only the part to show is small and the page itself huge, or the file's title lies about its pages
	if took := time.Since(start); took > 10*time.Second {
		t.Error(took)
	}

	written := filepath.Join(t.TempDir(), "pids")
	standIn(t, 500*time.Millisecond, map[string]string{
		"pdftotext": `sleep 60 & echo "$$ $!" >> ` + written + `; wait`,
		"pdfinfo":   `echo "$$" >> ` + written + `; exec sleep 60`,
	})
	start = time.Now()
	unreadable(t, "application/pdf", whole)
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("given up after %v", took)
	}
	// Text that took too long is not followed by drawing the pages: one limit, not two
	found := pids(t, written)
	if len(found) != 2 {
		t.Errorf("%v", found)
	}
	allGone(t, found)
}

// pdftotext's exit 3: the file forbids taking its text. Its pages are not drawn either, a picture can't be filtered.
func TestAPDFThatForbidsItsTextIsNotSentAsPictures(t *testing.T) {
	drawn := filepath.Join(t.TempDir(), "drawn")
	standIn(t, 5*time.Second, map[string]string{
		"pdftotext": "exit 3",
		"pdfinfo":   "echo >> " + drawn,
		"pdftoppm":  "echo >> " + drawn,
	})
	unreadable(t, "application/pdf", apitest.PDFWithText("Von: Max Muster"))
	if _, err := os.Stat(drawn); !os.IsNotExist(err) {
		t.Error("its pages were drawn", err)
	}
}

func TestPDFToolsGetNoSecrets(t *testing.T) {
	t.Setenv("INFOMANIAK_AI_TOKEN", "tok-SECRET-123")
	t.Setenv("HUB_APP_KEY", "key-SECRET")
	seen := filepath.Join(t.TempDir(), "env")
	standIn(t, 5*time.Second, map[string]string{"pdftotext": "cat /proc/$$/environ > " + seen + "; echo 'Brot 3.50'"})
	content(t, "application/pdf", apitest.PDFWithText("Brot 3.50"))
	raw, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00") {
		name, value, _ := strings.Cut(entry, "=")
		names = append(names, name)
		if name == "HOME" && value != "/tmp" {
			t.Error(value)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"HOME", "LANG", "PATH"}) {
		t.Errorf("%q", names)
	}
}
