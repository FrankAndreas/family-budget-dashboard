package inbox_test

// What is read of a mail on arrival, against a table made by Python (scripts/python-values.py mail_summaries).

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/inbox"
)

// stricter are the From headers Go reads as from nobody, so the mail is refused: Python makes an address of them, but
// not always the one the mail was sent from.
var stricter = []string{
	`from 'a@example.ch <c@example.ch>'`, `from 'Max <a@example.ch> <c@example.ch>'`, `from '<a@example.ch> x'`,
	`from 'Max@Muster <a@example.ch>'`, `from 'Max @ Shop <a@example.ch>'`, `from 'group: a@example.ch;'`,
	`from 'a@example.ch;'`, `from 'a@example.ch>'`, `from '<a@example.ch'`, `from 'a@example.ch\\'`,
	`from 'Name: <a@example.ch>'`, `from 'a @ example.ch'`, `from '"a b"@example.ch'`,
	`from '=?utf-8?b?YUBiLmNo?=, a@example.ch'`, `from '"x@evil.ch", a@example.ch'`,
	`from '=?utf-8?q?=3E <a@example.ch>'`, `from 'a@evil.ch <max@example.ch>'`,
	`from 'max@example.ch max@example.ch <max@example.ch>'`, `from '=?utf-8?q?c=40evil.ch?=, Max <a@example.ch>'`,
	`from '=?utf-8?q?=22?=, Max <a@example.ch>'`, `from '=?utf-7?q?c+AEA-evil.ch?=, Max <a@example.ch>'`,
	// Python drops the line break inside the address
	`lines 'From: max@example\n\t.ch\n\n'`,
	// Several From headers
	`a From with no address beside one`, `lines 'From:\nFrom: max@example.ch\n\n'`,
	`lines 'From: max@example.ch\nFrom: \n\n'`, `lines 'From: max@example.ch\nFrom: undisclosed:;\n\n'`, `lines 'From: max@example.ch\nFrom: junk\n\n'`,
	`an address with a byte that is no UTF-8`, `an address with a blank of another alphabet`,
	// An encoded word of another charset, or with a line break in it, though here Python gets by
	`from 'Max (=?utf-8?q?=0A?=) <a@example.ch>'`, `from '=?utf-16?q?=00@?= <a@example.ch>'`,
	`from '=?iso-2022-jp?q?=1B$B?= <a@example.ch>'`,
	`from '"=?utf-8?q?=40?=", a@example.ch'`, `from '=?utf-8?b?=2E?= <a@example.ch>'`,
	// The quote is never closed: Python reads the stranger before it, Go nobody
	`lines 'From: "a@evil.ch\n:\n " <max@example.ch>\n\n'`, `lines 'From: "a@evil.ch\nFrom x\n " <max@example.ch>\n\n'`,
	`lines 'From: "a@evil.ch\r:\r " <max@example.ch>\r\r'`,
	`lines 'From: "a@evil.ch\r\n:\r\n " <max@example.ch>\r\n\r\n'`,
}

func TestMailSummaryAsPython(t *testing.T) {
	raw, err := os.ReadFile("testdata/summaries.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Mails []struct {
			Name        string
			Raw         []byte
			From        []string
			Subject     string
			Sent        *string
			MessageID   string `json:"message_id"`
			Attachments []string
		}
	}
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Mails) < 100 {
		t.Fatalf("only %d mails", len(table.Mails))
	}
	refused := 0
	for _, c := range table.Mails {
		got := inbox.Summarize(c.Raw)
		if slices.Contains(stricter, c.Name) {
			refused++
			if len(got.From) != 0 {
				t.Errorf("%s: from %q, want nobody", c.Name, got.From)
			}
		} else if !slices.Equal(got.From, c.From) {
			t.Errorf("%s: from %q, want %q", c.Name, got.From, c.From)
		}
		if got.Subject != c.Subject {
			t.Errorf("%s: subject %q, want %q", c.Name, got.Subject, c.Subject)
		}
		sent, want := "", ""
		if got.Sent != nil {
			sent = got.Sent.Format("2006-01-02T15:04:05")
		}
		if c.Sent != nil {
			want = *c.Sent
		}
		if sent != want {
			t.Errorf("%s: sent %q, want %q", c.Name, sent, want)
		}
		if got.MessageID != c.MessageID {
			t.Errorf("%s: id %q, want %q", c.Name, got.MessageID, c.MessageID)
		}
		if !slices.Equal(got.AttachmentNames, c.Attachments) {
			t.Errorf("%s: attachments %q, want %q", c.Name, got.AttachmentNames, c.Attachments)
		}
	}
	if refused != len(stricter) {
		t.Errorf("%d of %d stricter headers are in the table", refused, len(stricter))
	}
}

// Whether a mail is taken is decided by its own headers: the parts of a stranger's mail are not read. What reading
// costs shows it: the same however many parts there are.
func TestAMailsSenderIsReadWithoutItsParts(t *testing.T) {
	mailOf := func(parts int) []byte {
		return []byte("From: a@example.ch\nContent-Type: multipart/mixed; boundary=B\n\n" +
			strings.Repeat("--B\nContent-Disposition: attachment; filename=a.pdf\n\nx\n", parts) + "--B--\n")
	}
	one, many := mailOf(1), mailOf(500)
	cost := func(raw []byte) float64 { return testing.AllocsPerRun(20, func() { inbox.Headers(raw) }) }
	if few, lots := cost(one), cost(many); lots > few+20 {
		t.Errorf("%v allocations for one part, %v for 500", few, lots)
	}
	head := inbox.Headers(many)
	if !slices.Equal(head.From, []string{"a@example.ch"}) || len(head.AttachmentNames) != 0 {
		t.Errorf("%+v", head)
	}
	if whole := inbox.Summarize(one); !slices.Equal(whole.AttachmentNames, []string{"a.pdf"}) {
		t.Errorf("%+v", whole)
	}
}
