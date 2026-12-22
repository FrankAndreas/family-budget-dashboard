// Package receiptfiles is receipt_files.py: what the AI gets from a receipt file (issue #56), as parts of a question.
//
//   - photo: the image, upright, at most 1600 px, as JPEG without metadata;
//   - PDF: its text when it has a text layer, otherwise its pages as images (at most 5);
//   - e-mail: its text (HTML reduced to text, without scripts or styles); when the text has no amounts, its first PDF
//     or image attachment instead.
//
// Texts go without e-mail addresses, phone numbers and the From/To lines of a forwarded mail (personal.go).
package receiptfiles

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/frankandreas/family-hub/go/pictures"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ai"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/attachments"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/mail"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/memtrim"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pdf"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
)

const (
	maxSide  = 1600
	maxPages = 5
	// maxPixels is where Pillow refuses a picture
	maxPixels = 178_956_970
)

// ErrUnreadable: nothing in the file the AI could read.
var ErrUnreadable = errors.New("receiptfiles: unreadable")

var pictureOptions = pictures.Options{
	// Pillow opens a mail's attachment by what it holds, whatever the mail calls it
	Formats:   []pictures.Format{pictures.JPEG, pictures.PNG, pictures.WebP, pictures.GIF},
	MaxPixels: maxPixels,
	Edge:      maxSide, ThumbEdge: 160,
	Output:  pictures.OutputJPEG,
	Quality: 85, ThumbQuality: 80,
}

// ForAI is file_content: the file as the AI's input; a 400 if it isn't a receipt the AI can read. The filename only
// tells an e-mail apart. Not inside a transaction: it works on pictures and runs tools.
func ForAI(ctx context.Context, filename string, data []byte) ([]ai.Part, error) {
	kind, err := attachments.Check(ctx, data, filename)
	if err != nil {
		return nil, err
	}
	parts, err := Content(ctx, kind, data)
	if errors.Is(err, ErrUnreadable) {
		return nil, messages.Error(ctx, http.StatusBadRequest, "file_type_unsupported", nil)
	}
	return parts, err
}

// Content is ai_content: the file as parts for the AI; ErrUnreadable when there is nothing to read.
func Content(ctx context.Context, contentType string, data []byte) ([]ai.Part, error) {
	// Pictures, pages and a mail's decoded parts leave memory behind
	defer memtrim.Soon()
	return content(ctx, contentType, data)
}

func content(ctx context.Context, contentType string, data []byte) ([]ai.Part, error) {
	switch contentType {
	case "image/jpeg", "image/png":
		return picturePart(ctx, data)
	case "application/pdf":
		return pdfParts(ctx, data)
	case "message/rfc822":
		return mailParts(ctx, data)
	}
	return nil, ErrUnreadable
}

func jpegPart(data []byte) ai.Part {
	return ai.Part{ImageURL: "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(data)}
}

func picturePart(ctx context.Context, data []byte) ([]ai.Part, error) {
	picture, err := pictures.Process(ctx, data, pictureOptions)
	if errors.Is(err, pictures.ErrUnreadable) {
		return nil, ErrUnreadable
	}
	if err != nil {
		return nil, err
	}
	return []ai.Part{jpegPart(picture.Content)}, nil
}

func textPart(ctx context.Context, text string, layout bool) ([]ai.Part, error) {
	text, err := withoutPersonal(ctx, text, layout)
	if err != nil {
		return nil, err
	}
	return []ai.Part{{Text: pytext.Strip(text)}}, nil
}

// "12.50", "3,50": a receipt's text has amounts
var amount = regexp.MustCompile(`\p{Nd}[.,]\p{Nd}{2}(?:$|[^\p{L}\p{N}_])`)

func pdfParts(ctx context.Context, data []byte) ([]ai.Part, error) {
	text, err := pdf.Default.Text(ctx, data, maxPages)
	switch {
	// Over a limit: drawing the pages would take as long again
	case errors.Is(err, pdf.ErrTooSlow):
		return nil, ErrUnreadable
	case errors.Is(err, pdf.ErrUnreadable):
		text = ""
	case err != nil:
		return nil, err
	}
	text = strings.ReplaceAll(text, "\f", "\n")
	// A text layer with an amount, or a fair amount of text, is read as text (cheaper and exact)
	letters := 0
	for _, r := range text {
		if !unicode.IsSpace(r) && (r < 0x1c || r > 0x1f) {
			letters++
		}
	}
	if amount.MatchString(text) || letters > 20 {
		return textPart(ctx, text, true)
	}
	pages, err := pdf.Default.Pages(ctx, data, maxPages, maxSide)
	if errors.Is(err, pdf.ErrUnreadable) {
		return nil, ErrUnreadable
	}
	if err != nil {
		return nil, err
	}
	parts := make([]ai.Part, len(pages))
	for i, page := range pages {
		parts[i] = jpegPart(page)
	}
	return parts, nil
}

// mailText is the mail's text: its plain body, else its HTML body as text.
func mailText(message *mail.Part) (string, error) {
	if plain := message.Body("plain"); plain != nil {
		return plain.Text()
	}
	html := message.Body("html")
	if html == nil {
		return "", nil
	}
	page, err := html.Text()
	return mail.HTMLText(page), err
}

var attached = []string{"application/pdf", "image/jpeg", "image/png"}

func mailParts(ctx context.Context, data []byte) ([]ai.Part, error) {
	message := mail.Parse(data)
	text, err := mailText(message)
	if err != nil {
		return nil, ErrUnreadable
	}
	text = pytext.Strip(text)
	if !amount.MatchString(text) {
		for _, part := range message.Walk() {
			if part.Attached() && !part.Multipart() && slices.Contains(attached, part.ContentType()) {
				return content(ctx, part.ContentType(), part.Payload())
			}
		}
	}
	if text == "" {
		return nil, ErrUnreadable
	}
	return textPart(ctx, text, false)
}

// thumbOptions are the list's thumbnails: shown at about 50 px; 160 is sharp on a phone's screen too.
var thumbOptions = func() pictures.Options {
	o := pictureOptions
	o.Edge, o.Quality = o.ThumbEdge, o.ThumbQuality
	return o
}()

// Thumbnail is a small upright copy of a photo, as JPEG. It waits its turn: one picture is worked on at a time.
func Thumbnail(ctx context.Context, data []byte) ([]byte, error) {
	defer memtrim.Soon()
	picture, err := pictures.Process(ctx, data, thumbOptions)
	return picture.Content, err
}
