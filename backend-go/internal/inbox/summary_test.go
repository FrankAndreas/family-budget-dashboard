package inbox_test

// What is read of a mail on arrival, against a table made by Python (scripts/python-values.py mail_summaries).

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/inbox"
)

// stricter are the From headers Go reads as from nobody, so the mail is refused: Python makes an address of them, but
// not always the one the mail was sent from. No mail program writes them.
var stricter = []string{
	`from 'a@example.ch <c@example.ch>'`, `from 'Max <a@example.ch> <c@example.ch>'`, `from '<a@example.ch> x'`,
	`from 'Max@Muster <a@example.ch>'`, `from 'Max @ Shop <a@example.ch>'`, `from 'group: a@example.ch;'`,
	`from 'a@example.ch;'`, `from 'a@example.ch>'`, `from '<a@example.ch'`, `from 'a@example.ch\\'`,
	`from 'Name: <a@example.ch>'`, `from 'a @ example.ch'`, `from '"a b"@example.ch'`,
	`from '=?utf-8?b?YUBiLmNo?=, a@example.ch'`, `from '"x@evil.ch", a@example.ch'`,
	`from '=?utf-8?q?=3E <a@example.ch>'`,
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
