package apitest

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"mime/multipart"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
)

// Invented receipt files (tests/test_attachments.py).
var (
	PNG = picture()
	PDF = []byte("%PDF-1.4\n%fake but starts like a PDF\n")
	EML = []byte("From: shop@example.ch\r\nSubject: Ihre Quittung\r\nContent-Type: text/html\r\n\r\n" +
		"<script>alert(1)</script>CHF 12.50\r\n")
)

func picture() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		panic(err) // writing to memory
	}
	return out.Bytes()
}

// inFormHeader escapes a file's name as browsers do.
var inFormHeader = strings.NewReplacer(`"`, "%22", "\r", "%0D", "\n", "%0A")

// Upload sends a file as the form's "file", as a browser does.
func (c *Client) Upload(path, filename string, data []byte, fields ...map[string]string) *Response {
	c.w.T.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for _, more := range fields {
		for name, value := range more {
			if err := form.WriteField(name, value); err != nil {
				c.w.T.Fatal(err)
			}
		}
	}
	part, err := form.CreateFormFile("file", "x")
	if err == nil {
		_, err = part.Write(data)
	}
	if err == nil {
		err = form.Close()
	}
	if err != nil {
		c.w.T.Fatal(err)
	}
	// CreateFormFile escapes the name otherwise than browsers do
	sent := bytes.Replace(body.Bytes(), []byte(`filename="x"`),
		[]byte(`filename="`+inFormHeader.Replace(filename)+`"`), 1)
	return c.Do(http.MethodPost, path, Raw(sent), Headers{"Content-Type": form.FormDataContentType()})
}

// Files are the names in the receipt folder, the inbox folder's too ("inbox/<name>").
func (w *World) Files() []string {
	w.T.Helper()
	found := []string{}
	for _, folder := range []string{"", "inbox/"} {
		entries, err := os.ReadDir(w.Settings.AttachmentsDir + "/" + folder)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			w.T.Fatal(err)
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				found = append(found, folder+entry.Name())
			}
		}
	}
	slices.Sort(found)
	return found
}

// AgeFiles makes the receipt folder's files look as if written that long ago.
func (w *World) AgeFiles(by time.Duration) {
	w.T.Helper()
	then := time.Now().Add(-by)
	for _, name := range w.Files() {
		if err := os.Chtimes(w.Settings.AttachmentsDir+"/"+name, then, then); err != nil {
			w.T.Fatal(err)
		}
	}
}

// Booking inserts a booking of the account straight into the database, for tests that only need one to exist; returns
// its id.
func (w *World) Booking(accountID string) string {
	w.T.Helper()
	id := db.NewID()
	w.Exec(`INSERT INTO transactions (id, account_id, category_id, amount, date) VALUES (?, ?, ?, 1250,
		'2026-10-01 00:00:00.000000')`, id, accountID, w.CategoryID("Groceries"))
	return id
}
