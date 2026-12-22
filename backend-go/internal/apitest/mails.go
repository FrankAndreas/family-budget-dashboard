package apitest

// Forwarded receipt mails (tests/mails.py), made up here: the repo never holds real mails.

import (
	"encoding/base64"
	"fmt"
	"mime"
	"net/http"
	"strings"
)

// InboundSecret is the mail worker's secret in the tests.
const InboundSecret = "test-inbound-secret"

// File is a mail's attachment.
type File struct {
	Name, Type string
	Data       []byte
}

// Letter is a forwarded mail; what is left empty is as in tests/mails.py.
type Letter struct {
	Sender, Subject, MessageID, Body string
	NoMessageID                      bool
	// Files are the attachments; nil: none
	Files []File
}

// Forwarded is the mail as a forwarding mail program writes it.
func Forwarded(l Letter) []byte {
	or := func(value, fallback string) string {
		if value == "" {
			return fallback
		}
		return value
	}
	var out strings.Builder
	fmt.Fprintf(&out, "From: %s\nTo: invoice@example.ch\nSubject: %s\nDate: Thu, 22 Oct 2026 18:30:00 +0200\n",
		or(l.Sender, "mum@example.ch"), mime.QEncoding.Encode("utf-8", or(l.Subject, "WG: Ihre Bestellung")))
	if !l.NoMessageID {
		fmt.Fprintf(&out, "Message-ID: %s\n", or(l.MessageID, "<order-1@example.ch>"))
	}
	text := "Content-Type: text/plain; charset=\"utf-8\"\nContent-Transfer-Encoding: 8bit\n\n" +
		or(l.Body, "---------- Weitergeleitete Nachricht ----------\nVon: shop@example.ch\nTotal CHF 12.50\n")
	out.WriteString("MIME-Version: 1.0\n")
	if l.Files == nil {
		out.WriteString(text)
		return []byte(out.String())
	}
	out.WriteString("Content-Type: multipart/mixed; boundary=\"mix\"\n\n--mix\n" + text)
	for _, f := range l.Files {
		fmt.Fprintf(&out, "\n--mix\nContent-Type: %s\nContent-Transfer-Encoding: base64\n"+
			"Content-Disposition: attachment; filename=\"%s\"\n\n", f.Type, f.Name)
		encoded := base64.StdEncoding.EncodeToString(f.Data)
		for len(encoded) > 76 {
			out.WriteString(encoded[:76] + "\n")
			encoded = encoded[76:]
		}
		out.WriteString(encoded)
	}
	out.WriteString("\n--mix--\n")
	return []byte(out.String())
}

// WithPDF is a forwarded mail with a receipt as PDF attached.
func WithPDF(l Letter) []byte {
	l.Files = []File{{"beleg.pdf", "application/pdf", PDFWithText("Brot 3.50")}}
	return Forwarded(l)
}

// PostMail posts the mail as the worker does; secret "" sends none.
func (w *World) PostMail(raw []byte, secret string) *Response {
	w.T.Helper()
	headers := Headers{"Content-Type": "message/rfc822"}
	if secret != "" {
		headers["X-Inbound-Secret"] = secret
	}
	return w.Client(headers).Do(http.MethodPost, Base+"/inbound", Raw(raw))
}
