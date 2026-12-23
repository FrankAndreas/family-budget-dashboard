package api

// Reading an upload's form as FastAPI does (python-multipart and Starlette): the field "file", of which the last
// counts; of a file that is too big only one byte past the limit is kept; a part that didn't arrive whole is none; at
// most 1000 files and 1000 fields.

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/attachments"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/memtrim"
)

// uploadRequest gives a handler the request, to read its form itself once the guards have passed.
type uploadRequest struct{ request *http.Request }

// Resolve implements huma.Resolver.
func (u *uploadRequest) Resolve(ctx huma.Context) []error {
	u.request, _ = humago.Unwrap(ctx)
	return nil
}

type uploadedFile struct {
	name string
	data []byte // at most attachments.MaxBytes + 1
	// fields are the form's other fields that were asked for: nil for one that came as a file
	fields map[string]*string
}

// maxField is Starlette's limit of a form's field that is no file.
const maxField = 1024 * 1024

// maxParts is Starlette's limit of a form's files, and of its fields that are no file.
const maxParts = 1000

func formRefused(kind, message string) error {
	return &apierr.Error{Status: http.StatusUnprocessableEntity, Detail: []apierr.ValidationItem{
		{Type: kind, Loc: []any{"body", "file"}, Msg: message},
	}}
}

func badForm(text string) error { return apierr.New(http.StatusBadRequest, text) }

// readUpload reads the request's form. One file is kept in memory, the room for it reserved once. However it ends, the memory is given back a
// moment after (also for the routes that use it next: an upload of any of them is large).
func readUpload(r *http.Request, fields ...string) (file uploadedFile, err error) {
	defer giveMemoryBack()
	missing := formRefused("missing", "Field required")
	kind, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
	if !strings.EqualFold(strings.TrimSpace(kind), "multipart/form-data") {
		return file, missing
	}
	reader, err := r.MultipartReader()
	if errors.Is(err, http.ErrMissingBoundary) {
		return file, badForm("Missing boundary in multipart.")
	}
	if err != nil {
		return file, badForm("Invalid multipart data.")
	}
	// What the parts so far say of "file": nothing, a text, or a file
	found, isFile := false, false
	others := map[string]*string{}
	// The last whole "file" stays in kept while the next one is read into spare
	kept, spare := &bytes.Buffer{}, &bytes.Buffer{}
	reserved := false
	files, texts := 0, 0
	for {
		part, err := reader.NextRawPart()
		if unfinished(err) {
			break
		}
		if err != nil {
			return file, badForm("Invalid multipart data.")
		}
		options := formOptions(part.Header.Get("Content-Disposition"))
		name, named := options["name"]
		if !named {
			return file, badForm(`The Content-Disposition header field "name" must be provided.`)
		}
		filename, hasFile := options["filename"]
		if hasFile {
			if files++; files > maxParts {
				return file, badForm("Too many files. Maximum number of files is 1000.")
			}
		} else if texts++; texts > maxParts {
			return file, badForm("Too many fields. Maximum number of fields is 1000.")
		}
		var text bytes.Buffer
		switch {
		case !hasFile:
			_, err = text.ReadFrom(io.LimitReader(part, maxField+1))
			if err == nil && text.Len() > maxField {
				return file, badForm("Part exceeded maximum size of 1024KB.")
			}
		case name == "file":
			spare.Reset()
			// Room for the whole file at once, if the request says how long it is
			if n := r.ContentLength; n > 0 && !reserved {
				reserved = true
				spare.Grow(int(min(n, attachments.MaxBytes+1)) + bytes.MinRead)
			}
			_, err = spare.ReadFrom(io.LimitReader(part, attachments.MaxBytes+1))
		}
		if err == nil {
			_, err = io.Copy(io.Discard, part)
		}
		if unfinished(err) {
			break
		}
		if err != nil {
			return file, badForm("Invalid multipart data.")
		}
		if name == "file" {
			found, isFile = true, hasFile
			if hasFile {
				kept, spare = spare, kept
				file = uploadedFile{name: filename, data: kept.Bytes()}
			}
		}
		if slices.Contains(fields, name) {
			others[name] = nil
			if !hasFile {
				value := decoded(text.String())
				others[name] = &value
			}
		}
	}
	switch {
	case !found:
		return uploadedFile{}, missing
	case !isFile:
		return uploadedFile{}, formRefused("value_error", "Value error, Expected UploadFile, received: <class 'str'>")
	}
	file.fields = others
	return file, nil
}

// unfinished: the form is over, with its last delimiter or without.
func unfinished(err error) bool { return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) }

// formOptions are the parameters of a part's Content-Disposition as python-multipart reads them: split at the ";"
// outside quotes, no "name*=" forms, the file's name without a Windows path; UTF-8, or else Latin-1.
func formOptions(header string) map[string]string {
	var segments []string
	start, quotes := 0, 0
	for i := 0; i < len(header); i++ {
		switch header[i] {
		case '"':
			if i == 0 || header[i-1] != '\\' {
				quotes++
			}
		case ';':
			if quotes%2 == 0 {
				segments = append(segments, header[start:i])
				start = i + 1
			}
		}
	}
	segments = append(segments, header[start:])
	options := map[string]string{}
	for _, segment := range segments[1:] {
		key, value, ok := strings.Cut(strings.TrimSpace(segment), "=")
		if ok {
			key, value = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
		}
		if strings.Contains(key, "*") {
			continue
		}
		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			value = strings.ReplaceAll(strings.ReplaceAll(value[1:len(value)-1], `\\`, `\`), `\"`, `"`)
		}
		if key == "filename" && (len(value) >= 3 && value[1:3] == `:\` || strings.HasPrefix(value, `\\`)) {
			value = value[strings.LastIndex(value, `\`)+1:]
		}
		options[key] = decoded(value)
	}
	return options
}

// decoded is the text of a header's bytes: UTF-8, or else Latin-1.
func decoded(value string) string {
	if utf8.ValidString(value) {
		return value
	}
	runes := make([]rune, len(value))
	for i := range len(value) {
		runes[i] = rune(value[i])
	}
	return string(runes)
}

// giveMemoryBack is memtrim.Soon; a test counts its calls.
var giveMemoryBack = memtrim.Soon

// formFieldRefused is the 422 of a form's text field that came as a file.
func formFieldRefused(name string) error {
	return &apierr.Error{Status: http.StatusUnprocessableEntity, Detail: []apierr.ValidationItem{
		{Type: "string_type", Loc: []any{"body", name}, Msg: "Input should be a valid string"},
	}}
}
