package apitest

// Invented PDFs, photos and mails (tests/files.py), made here: the repo never holds real receipts.

import (
	"bytes"
	"crypto/md5"
	"crypto/rc4"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"strings"
)

// Text is a text at a place of a PDF's page, in points from the lower left corner.
type Text struct {
	X, Y int
	S    string
}

// latin1 is the text as a PDF string in WinAnsiEncoding (only the Latin-1 part of it).
func latin1(s string) string {
	var out strings.Builder
	for _, r := range s {
		switch {
		case r == '(' || r == ')' || r == '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case r < 0x80:
			out.WriteRune(r)
		default:
			fmt.Fprintf(&out, "\\%03o", byte(r))
		}
	}
	return out.String()
}

// pdf puts the objects (numbered from 1, the first is the catalogue) into a file; trailer adds to the trailer.
func pdf(objects []string, trailer string) []byte {
	out := bytes.NewBufferString("%PDF-1.4\n")
	var offsets []int
	for i, body := range objects {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(out, "%d 0 obj\n%s\nendobj\n", i+1, body)
	}
	xref := out.Len()
	fmt.Fprintf(out, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(out, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(out, "trailer\n<< /Size %d /Root 1 0 R %s>>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, trailer, xref)
	return out.Bytes()
}

// Page is a page of a PDF: its size in points and its content.
type Page struct {
	Width, Height int
	Stream        string
}

// PDFOfPages is a PDF of the pages, which share one font (Helvetica); trailer adds to the trailer.
func PDFOfPages(trailer string, pages ...Page) []byte {
	kids := make([]string, len(pages))
	for i := range pages {
		kids[i] = fmt.Sprintf("%d 0 R", 4+2*i)
	}
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(pages)),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
	}
	for i, page := range pages {
		objects = append(objects, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] /Contents %d 0 R "+
			"/Resources << /Font << /F1 3 0 R >> >> >>", page.Width, page.Height, 5+2*i),
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(page.Stream), page.Stream))
	}
	return pdf(objects, trailer)
}

// PDFLocked is a PDF whose owner forbids copying its text, as a shop's program makes it: encrypted (RC4, 40 bit, the
// standard handler's revision 2), and opened by everybody with the empty password.
func PDFLocked(lines ...string) []byte {
	pad := []byte("(\xbfN^Nu\x8aAd\x00NV\xff\xfa\x01\x08..\x00\xb6\xd0h>\x80/\x0c\xa9\xfedSiz")
	sum := func(parts ...[]byte) []byte {
		h := md5.New()
		for _, part := range parts {
			h.Write(part)
		}
		return h.Sum(nil)
	}
	crypt := func(key, data []byte) []byte {
		cipher, err := rc4.NewCipher(key)
		if err != nil {
			panic(err) // the key has 5 or 10 bytes
		}
		out := make([]byte, len(data))
		cipher.XORKeyStream(out, data)
		return out
	}
	// The permissions -60: printing is allowed, copying and changing are not
	permissions := binary.LittleEndian.AppendUint32(nil, 0xffffffc4)
	id := []byte("invented-file-id")
	owner := crypt(sum([]byte("owner"), pad[len("owner"):])[:5], pad)
	key := sum(pad, owner, permissions, id)[:5]
	stream := func(number int, text string) string {
		object := sum(key, []byte{byte(number), 0, 0, 0, 0})[:10]
		sealed := crypt(object, []byte(text))
		return fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(sealed), sealed)
	}
	var text strings.Builder
	for i, line := range lines {
		fmt.Fprintf(&text, "BT /F1 10 Tf 50 %d Td (%s) Tj ET\n", 750-14*i, latin1(line))
	}
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [4 0 R] /Count 1 >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 5 0 R /Resources << /Font << /F1 3 0 R >> >> >>",
		stream(5, text.String()),
		fmt.Sprintf("<< /Filter /Standard /V 1 /R 2 /P -60 /O <%x> /U <%x> >>", owner, crypt(key, pad)),
	}
	return pdf(objects, fmt.Sprintf("/Encrypt 6 0 R /ID [<%x> <%x>] ", id, id))
}

// Tracked is a line as a layout program sets a letterhead: its letters apart by tracking (in em) and kerned, each pair by
// its own amount. For a Page's Stream.
func Tracked(x, y, size int, tracking float64, s string) string {
	kerning := []int{0, 0, 37, 0, -18, 55, 0, 18}
	var array strings.Builder
	for i, r := range s {
		fmt.Fprintf(&array, "(%s) %d ", latin1(string(r)), kerning[(i*3+len(s))%len(kerning)])
	}
	return fmt.Sprintf("BT %.3f Tc /F1 %d Tf %d %d Td [%s] TJ ET\n", tracking*float64(size), size, x, y, array.String())
}

// PDFAt is a PDF of one A4 page with the texts at their places.
func PDFAt(texts ...Text) []byte {
	var stream strings.Builder
	for _, t := range texts {
		fmt.Fprintf(&stream, "BT /F1 10 Tf %d %d Td (%s) Tj ET\n", t.X, t.Y, latin1(t.S))
	}
	return PDFOfPages("", Page{595, 842, stream.String()})
}

// PDFWithText is a one-page PDF with a text layer (what a shop's e-receipt looks like).
func PDFWithText(lines ...string) []byte {
	texts := make([]Text, len(lines))
	for i, line := range lines {
		texts[i] = Text{50, 750 - 14*i, line}
	}
	return PDFAt(texts...)
}

// PDFScanned is a PDF of pages without a text layer (a scanned receipt).
func PDFScanned(pages int) []byte {
	all := make([]Page, pages)
	for i := range all {
		all[i] = Page{288, 384, "0.5 g 20 20 100 100 re f"}
	}
	return PDFOfPages("", all...)
}

func canvas(width, height int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(20, 20, width/4, height/4), image.NewUniform(color.Black), image.Point{}, draw.Src)
	return img
}

// Picture is a PNG of this size (files.image_png).
func Picture(width, height int) []byte {
	var out bytes.Buffer
	if err := png.Encode(&out, canvas(width, height)); err != nil {
		panic(err) // writing to memory
	}
	return out.Bytes()
}

// Photo is a JPEG of this size as a phone stores it: with its rotation mark (EXIF orientation) and where it was taken.
// place is a text in the EXIF block, standing for the location.
func Photo(width, height, orientation int, place string) []byte {
	var out bytes.Buffer
	if err := jpeg.Encode(&out, canvas(width, height), nil); err != nil {
		panic(err)
	}
	le := binary.LittleEndian
	// TIFF: header, one directory of two entries (Orientation, ImageDescription), then the description
	exif := []byte("Exif\x00\x00II*\x00\x08\x00\x00\x00")
	exif = le.AppendUint16(exif, 2)
	description := append([]byte(place), 0)
	at := 8 + 2 + 2*12 + 4
	exif = le.AppendUint16(le.AppendUint16(exif, 0x010e), 2)
	exif = le.AppendUint32(le.AppendUint32(exif, uint32(len(description))), uint32(at))
	exif = le.AppendUint16(le.AppendUint16(exif, 0x0112), 3)
	exif = le.AppendUint32(le.AppendUint32(exif, 1), uint32(orientation))
	exif = append(le.AppendUint32(exif, 0), description...)
	app1 := append([]byte{0xff, 0xe1}, byte((len(exif)+2)>>8), byte(len(exif)+2))
	body := out.Bytes()
	return append(append(append([]byte{}, body[:2]...), append(app1, exif...)...), body[2:]...)
}

// Mail is a mail of a shop with a text, an HTML text or both, and a PDF attached (files.eml); "" and nil: none.
func Mail(text, html string, attached []byte) []byte {
	headers := "From: shop@example.ch\r\nTo: family@example.ch\r\nSubject: Ihre Quittung\r\nMIME-Version: 1.0\r\n"
	part := func(kind, body string) string {
		return "Content-Type: " + kind + "; charset=\"utf-8\"\r\nContent-Transfer-Encoding: 8bit\r\n\r\n" + body
	}
	multi := func(kind, boundary string, parts ...string) string {
		var out strings.Builder
		fmt.Fprintf(&out, "Content-Type: multipart/%s; boundary=%q\r\n\r\n", kind, boundary)
		for _, p := range parts {
			fmt.Fprintf(&out, "--%s\r\n%s\r\n", boundary, p)
		}
		fmt.Fprintf(&out, "--%s--\r\n", boundary)
		return out.String()
	}
	var body string
	switch {
	case text != "" && html != "":
		body = multi("alternative", "alt", part("text/plain", text), part("text/html", html))
	case html != "":
		body = part("text/html", html)
	default:
		body = part("text/plain", text)
	}
	if attached != nil {
		body = multi("mixed", "mix", body, "Content-Type: application/pdf\r\nContent-Transfer-Encoding: base64\r\n"+
			"Content-Disposition: attachment; filename=\"quittung.pdf\"\r\n\r\n"+
			base64.StdEncoding.EncodeToString(attached))
	}
	return []byte(headers + body)
}

// Labeled is a PNG of 2400×1200 that differs with its text (files.image_png(text)).
func Labeled(text string) []byte {
	img := canvas(2400, 1200)
	for i, b := range []byte(text) {
		draw.Draw(img, image.Rect(30+i*20, 600, 40+i*20, 600+int(b)), image.NewUniform(color.Black), image.Point{}, draw.Src)
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		panic(err) // writing to memory
	}
	return out.Bytes()
}
