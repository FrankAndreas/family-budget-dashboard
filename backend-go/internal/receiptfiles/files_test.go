package receiptfiles_test

// tests/test_receipt_files.py: what the AI gets from a receipt file. Invented data.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	"os"
	"os/exec"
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

// A file that forbids copying is read as any other: Debian's pdftotext doesn't hold the restriction. Should a later
// one refuse, this notices: the pages would then go as pictures, which can't be filtered.
func TestAPDFThatForbidsCopyingSendsItsFilteredText(t *testing.T) {
	locked := apitest.PDFLocked("Von: Erika Beispiel", "frage@example.ch", "Brot 3.50")
	info := exec.CommandContext(t.Context(), "pdfinfo", "-")
	info.Stdin = bytes.NewReader(locked)
	if out, err := info.Output(); err != nil || !strings.Contains(string(out), "copy:no") {
		t.Fatalf("not locked: %v %s", err, out)
	}
	parts := content(t, "application/pdf", locked)
	if len(parts) != 1 || parts[0].ImageURL != "" || parts[0].Text != "[E-Mail]\nBrot 3.50" {
		t.Errorf("%q", parts)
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

// Letters set apart and kerned, as in letterheads: pdftotext puts blanks inside the words, which the filters for whole
// words don't see. Nothing personal of it is sent, and no amount, date or article is lost.
func TestLetterspacedTextInAPDF(t *testing.T) {
	blanks := strings.NewReplacer(" ", "", "\n", "")
	for _, tracking := range []float64{0.1, 0.12, 0.15, 0.2} {
		for _, size := range []int{7, 9, 10} {
			page := apitest.Tracked(40, 760, size, tracking, "Muster Laden AG") +
				apitest.Tracked(40, 745, size, tracking, "laden.frage@example.ch") +
				apitest.Tracked(40, 730, size, tracking, "Tel. 044 123 45 67") +
				apitest.Tracked(40, 715, size, tracking, "+41 79 123 45 67") +
				apitest.Tracked(40, 700, size, tracking, "CH93 0076 2011 6238 5295 7") +
				apitest.Tracked(340, 760, size, tracking, "An: Erika Beispiel") +
				apitest.Tracked(340, 745, size, tracking, "von: Max Muster") +
				"BT /F1 10 Tf 40 600 Td (Brot) Tj ET\nBT /F1 10 Tf 480 600 Td (3.50) Tj ET\n" +
				"BT /F1 10 Tf 40 585 Td (2 Stk @ 1.50) Tj ET\nBT /F1 10 Tf 480 585 Td (3.00) Tj ET\n" +
				"BT /F1 10 Tf 40 570 Td (Datum 12.10.2026) Tj ET\n"
			parts := content(t, "application/pdf", apitest.PDFOfPages("", apitest.Page{Width: 595, Height: 842, Stream: page}))
			if len(parts) != 1 {
				t.Fatal(len(parts))
			}
			sent := blanks.Replace(parts[0].Text)
			for _, personal := range []string{"example", "frage", "0441234567", "791234567", "0076", "Erika", "Beispiel", "MaxMuster"} {
				if strings.Contains(sent, personal) {
					t.Errorf("%g em, %d pt: %q in %q", tracking, size, personal, parts[0].Text)
				}
			}
			for _, needed := range []string{"Brot3.50", "2Stk@1.503.00", "Datum12.10.2026"} {
				if !strings.Contains(sent, needed) {
					t.Errorf("%g em, %d pt: lost %q in %q", tracking, size, needed, parts[0].Text)
				}
			}
		}
	}
}

// The second pass, on texts as pdftotext writes them: what it takes out and what it leaves.
func TestPersonalTextSetApart(t *testing.T) {
	for _, c := range [][2]string{
		// An address, a number, an IBAN and a name after a header, with blanks inside
		{"l a d e n. frage@ exam ple. ch   3.50", "[E-Mail]   3.50"},
		{"beispiel 18@example. ch", "[E-Mail]"},
		{"+41 79 1 2 3 4 5 6 7   Brot", "[Tel.]   Brot"},
		{"Tel. 0 4 4 1 2 3 4 5 6 7", "Tel. [Tel.]"},
		{"C H 9 3 0 0 7 6 2 0 1 1 6 2 3 8 5 2 9 5 7", "[IBAN]"},
		{"Brot   v o n :E r ika M u s t er f ra u   3.50", "Brot      3.50"},
		{"A n t w o r t   an: x", "A n t w o r t   "},
		{"l a d e n@example.ch", "[E-Mail]"},
		{"e r i k a @ e x", ""},
		// Wide word spacing cuts a number into columns
		{"Tel.   0 79   123    45   67        x", "Tel.   [Tel.]        x"},
		{"0041      79    123    45    67Bitte   bezahlen", "[Tel.]Bitte   bezahlen"},
		{"+ 41   79   1 23   45   67", "[Tel.]"},
		// ... but no amount or date goes with it, nor the decimals of one
		{"0   1234   5678   12.50", "0   1234   5678   12.50"},
		{"1.0   123   456   789", "1.0   123   456   789"},
		{"Nr 0   12.10.2026   05.10.2026", "Nr 0   12.10.2026   05.10.2026"},
		{"0    3.50    0    4.20", "0    3.50    0    4.20"},
		// Amounts and dates beside them stay
		{"0 4 4 1 2 3 4 5 6 7 12.80", "[Tel.] 12.80"},
		{"v o n : E r i k a 12.10.2026 99.50", " 12.10.2026 99.50"},
		// Nothing personal: as it is
		{"2 Stk @ 1.50   3.00", "2 Stk @ 1.50   3.00"},
		{"Bananen 3 @ CHF 0.50", "Bananen 3 @ CHF 0.50"},
		{"B r o t   3 . 5 0", "B r o t   3 . 5 0"},
		{"Art. 10 123456789 Stk", "Art. 10 123456789 Stk"},
		{"Total CHF 1'234.50", "Total CHF 1'234.50"},
		// A value that is a date or an amount stays, in the middle of a line too
		{"Zeitraum   von: 01.10.2026 bis 05.10.2026", "Zeitraum   von: 01.10.2026 bis 05.10.2026"},
		{"Konto  an: 99.50", "Konto  an: 99.50"},
		{"v o n : 0 1 . 1 0 . 2 0 2 6", "v o n : 0 1 . 1 0 . 2 0 2 6"},
		// Letters set apart in a foreign IBAN, however few pieces it is cut into; its checksum tells it apart
		{"D E89 3704 0044 0532 0130 00", "[IBAN]"},
		{"AT61 19 04 3002 3457 3201   x", "[IBAN]   x"},
		{"F R14 2004 1010 0505 0001 3M02 606 BIC", "[IBAN] BIC"},
		// Loose letters beside an address make the whole part one only when there are more than three
		{"1 x A Brot info@shop.ch", "1 x A Brot [E-Mail]"},
		{"Gr. S M L Brot info@shop.ch 3.50", "Gr. S M L Brot [E-Mail] 3.50"},
		{"1 2 3 Artikel: Pulli info@shop.ch 2 Stk", "1 2 3 Artikel: Pulli [E-Mail] 2 Stk"},
		// Rows of digits are no phone number: a Swiss one has no 0 or 1 after its first 0
		{"Menge 0 10 20 30 40 50", "Menge 0 10 20 30 40 50"},
		{"Kaffee    0    1    2    3    4    5    6    7    8    9", "Kaffee    0    1    2    3    4    5    6    7    8    9"},
		{"Referenz 21 00000 00003 13947 14300 09017", "Referenz 21 00000 00003 13947 14300 09017"},
		{"KW 01 02 03 04 05 06", "KW 01 02 03 04 05 06"},
		// "+41" and "0041" are a phone's also with a post code right against them
		{"+ 4 1 7 9 1 2 3 4 5 6 78 0 0 0 Zürich", "[Tel.]8 0 0 0 Zürich"},
		{"0 0 4 1 79 123 45 678000 Zürich", "[Tel.]8000 Zürich"},
		{"0041      79    123    45    678000 Zürich", "[Tel.]8000 Zürich"},
	} {
		if got := receiptfiles.WithoutPersonal(c[0], true); got != c[1] {
			t.Errorf("%q: got %q, want %q", c[0], got, c[1])
		}
	}
}

// Lines of ordinary bills: words joined that stand apart on the bill must not look like an address, an account or a
// number. Each goes as it is, as Python sends it.
func TestOrdinaryBillLinesAreLeftAlone(t *testing.T) {
	for _, line := range []string{
		"Äpfel 0.485 kg @ 4.90/kg   2.38",
		"Bananen 3 @ Fr 0.50   1.50",
		"Bananen 3 @ SFr. 0.50   1.50",
		"Kaffee 2 @ CHF4.50   9.00",
		"Joghurt 4 @1.10   4.40",
		"Seife 2 @ € 3.00   6.00",
		"Kaffee 2 x @ je 4.50   9.00",
		"Milch (2 @ 1.50)   3.00",
		"NR 7612345678901 LAMPE LED   19.95",
		"0004211234567 HOSE BLAU 42   79.90",
		"001 234 567 890 Brot   3.50",
		"BELEG NR 202610121234 KASSE 3",
		"SA 12 10 2026 18 45 KASSE 3",
		"DO 15 10 2026 18 45 BON 1234",
		"Rechnung RE 20261012 0034",
		"Coop @home Lieferung   9.90",
		"Coop@home Lieferung   9.90",
		"Lieferung Shop @ Bahnhof   9.90",
		"Hosting web@pack 12 Mt   99.00",
		// "CH" and a post code are no Swiss account number: its check digits are wrong
		"CH 3000 Bern Muster Moebel AG",
		"Musterstrasse 1 CH 4051 Basel Switzerland VAT included",
		"Muster Garten GmbH CH 8400 Winterthur Filiale Nord",
	} {
		if got := receiptfiles.WithoutPersonal(line, true); got != line {
			t.Errorf("%q: got %q", line, got)
		}
	}
}

// In the middle of a line, the name after "an:" or "von:" goes, but whole dates and amounts behind it stay.
func TestDatesAndAmountsStayBehindAHeaderInALine(t *testing.T) {
	for line, want := range map[string]string{
		"Zahlung an: Muster AG 12.10.2026 99.50":  "Zahlung 12.10.2026 99.50",
		"Gutschrift von: Max Muster   12.50":      "Gutschrift    12.50",
		"Zahlung an: Muster AG 99.50 Bern":        "Zahlung 99.50",
		"Lieferung an: Filiale Bern   Menge 3":    "Lieferung    Menge 3",
		"Kauf an: Muster AG\t2026-10-12 1'234.50": "Kauf \t2026-10-12 1'234.50",
		"Rabatt von: Muster 5.- bis 31.12.2026 x": "Rabatt 5.- 31.12.2026",
	} {
		if got := receiptfiles.WithoutPersonal(line, true); got != want {
			t.Errorf("%q: got %q, want %q", line, got, want)
		}
	}
}

// A whole bill through pdftotext: unit prices, article numbers, date and receipt number all reach the AI.
func TestABillKeepsItsArticles(t *testing.T) {
	lines := []string{
		"MUSTER MARKT AG", "Datum 12.10.2026 18:45", "BELEG NR 202610121234 KASSE 3", "SA 12 10 2026 18 45 KASSE 3",
		"Aepfel 0.485 kg @ 4.90/kg", "Bananen 3 @ Fr 0.50", "Kaffee 2 @ CHF4.50", "Milch (2 @ 1.60)", "Joghurt 4 @1.10",
		"Seife 2 @ EUR 3.00", "NR 7612345678901 LAMPE LED", "0004211234567 HOSE BLAU 42", "0001234567890 KAESE 200G",
		"Coop @home Lieferung",
	}
	parts := content(t, "application/pdf", apitest.PDFWithText(lines...))
	if len(parts) != 1 || parts[0].Text != strings.Join(lines, "\n") {
		t.Errorf("%q", parts)
	}
}

// Account numbers with letters set apart, Swiss and foreign.
func TestLetterspacedIBANsInAPDF(t *testing.T) {
	ibans := []string{
		"CH93 0076 2011 6238 5295 7", "DE89 3704 0044 0532 0130 00", "AT61 1904 3002 3457 3201",
		"FR14 2004 1010 0505 0001 3M02 606",
	}
	blanks := strings.NewReplacer(" ", "", "\n", "")
	for _, tracking := range []float64{0.1, 0.12, 0.15, 0.2} {
		for _, size := range []int{7, 9, 10} {
			page := "BT /F1 10 Tf 40 600 Td (Brot 3.50) Tj ET\n"
			for i, iban := range ibans {
				page += apitest.Tracked(40, 760-15*i, size, tracking, iban)
			}
			parts := content(t, "application/pdf", apitest.PDFOfPages("", apitest.Page{Width: 595, Height: 842, Stream: page}))
			sent := blanks.Replace(parts[0].Text)
			for _, left := range []string{"6238", "0532", "3457", "0505"} {
				if strings.Contains(sent, left) {
					t.Errorf("%g em, %d pt: %q in %q", tracking, size, left, parts[0].Text)
				}
			}
			if !strings.Contains(sent, "Brot3.50") {
				t.Errorf("%g em, %d pt: %q", tracking, size, parts[0].Text)
			}
		}
	}
}

// A line too long to be a receipt's is left out, never sent unfiltered; its neighbours go.
func TestALineTooLongIsLeftOut(t *testing.T) {
	long := strings.Repeat("frage@example.ch ", 700)
	if got := receiptfiles.WithoutPersonal("Brot 3.50\n"+long+"\nMilch 2.40", true); got != "Brot 3.50\n\nMilch 2.40" {
		t.Errorf("%.200q", got)
	}
}

// Once nobody waits for it any more, the filtering of a text ends too.
func TestTheFilterStopsWhenTheContextHasEnded(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	parts, err := receiptfiles.Content(ctx, "message/rfc822", apitest.Mail("Brot 3.50", "", nil))
	if !errors.Is(err, context.Canceled) {
		t.Error(parts, err)
	}
}
