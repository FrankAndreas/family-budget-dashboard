package receiptfiles_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/receiptfiles"
)

// Go only: mails and texts made to be slow to read take no longer than their size asks for: a quarter of a megabyte of each is done
// with in seconds, where reading that grows with the square of the size would take minutes.
func TestHostileMails(t *testing.T) {
	const size = 1 << 18
	fill := func(head, repeated string) []byte {
		return []byte(head + strings.Repeat(repeated, (size-len(head))/len(repeated)))
	}
	const html = "Content-Type: text/html; charset=utf-8\n\n"
	const mixed = "Content-Type: multipart/mixed; boundary=b\n\n"
	deep := &strings.Builder{}
	for i := 0; deep.Len() < size/2; i++ {
		deep.WriteString("Content-Type: multipart/mixed; boundary=b" + strings.Repeat("x", i%30) + "\n\n--b" +
			strings.Repeat("x", i%30) + "\n")
	}
	for name, data := range map[string][]byte{
		"deeply nested":    []byte(deep.String()),
		"many parts":       fill(mixed, "--b\n\nx\n"),
		"one long header":  fill("Subject: ", "=?utf-8?q?a?= "),
		"many headers":     fill("", "X-A: b\n"),
		"folded header":    fill("Content-Type: text/plain;\n", " a=b;\n"),
		"many parameters":  fill("Content-Type: text/plain; ", `a*0*="b;`),
		"open comments":    fill(html, "<!--"),
		"open tags":        fill(html, "<a b='"),
		"ampersands":       fill(html, "&"),
		"open scripts":     fill(html, "<script>"),
		"numbers":          fill("\n", "0 "),
		"columns":          fill("\n", "  an: x"),
		"at signs":         fill("\n", "a@a."),
		"header keywords":  fill("\n", "von:\n"),
		"quoted printable": fill("Content-Transfer-Encoding: quoted-printable\n\n", "=\n="),
	} {
		started := time.Now()
		// What it answers doesn't matter here
		_, _ = receiptfiles.Content(context.Background(), "message/rfc822", data)
		if took := time.Since(started); took > 20*time.Second {
			t.Errorf("%s took %v", name, took)
		}
	}
	// The layout of a PDF's text has the rules that search within a line
	for _, repeated := range []string{"  an: x", "CH", "00 ", "0" + strings.Repeat(" ", 1000), "AB12 3456 ", "a@b.ch ", "079 123 45 67 ", "CH93 0076 2011 6238 5295 7 ", "0 1 ", "von: ", "1.50 x   "} {
		// Lines just short of those that are left out unread
		line := strings.Repeat(repeated, 9900/len(repeated)) + "\n"
		text := strings.Repeat(line, size/len(line))
		started := time.Now()
		receiptfiles.WithoutPersonal(text, true)
		if took := time.Since(started); took > 20*time.Second {
			t.Errorf("%.10q took %v", repeated, took)
		}
	}
}
