package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/attachments"
)

// form is an upload's request of the given parts, each the rest of its Content-Disposition and its content.
func form(parts ...[2]string) *http.Request {
	var body strings.Builder
	for _, part := range parts {
		body.WriteString("--X\r\nContent-Disposition: form-data; " + part[0] + "\r\n\r\n" + part[1] + "\r\n")
	}
	body.WriteString("--X--\r\n")
	r := httptest.NewRequest("POST", "/", strings.NewReader(body.String()))
	r.Header.Set("Content-Type", "multipart/form-data; boundary=X")
	return r
}

func many(n int, disposition string) (parts [][2]string) {
	for range n {
		parts = append(parts, [2]string{disposition, "x"})
	}
	return parts
}

// Starlette takes at most 1000 files and 1000 fields, whatever their names, and answers 400.
func TestAFormHasAtMostAThousandFilesAndFields(t *testing.T) {
	const file, other, field = `name="file"; filename="a"`, `name="x"; filename="a"`, `name="ai"`
	for _, c := range []struct {
		name  string
		parts [][2]string
		want  string
	}{
		{"1000 files and 1000 fields", append(many(1000, file), many(1000, field)...), ""},
		{"1001 files", many(1001, file), "Too many files. Maximum number of files is 1000."},
		{"1001 files of another name", many(1001, other), "Too many files. Maximum number of files is 1000."},
		{"1001 fields", append(many(1, file), many(1001, field)...), "Too many fields. Maximum number of fields is 1000."},
	} {
		_, err := readUpload(form(c.parts...), "ai")
		var refused *apierr.Error
		switch {
		case c.want == "":
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
		case !errors.As(err, &refused) || refused.Status != http.StatusBadRequest || refused.Detail != c.want:
			t.Errorf("%s: %v, want 400 %q", c.name, err, c.want)
		}
	}
}

// The room for a whole file is reserved once for a request, not for each of its parts.
func TestManySmallFilePartsReserveTheRoomOnce(t *testing.T) {
	r := form(many(200, `name="file"; filename="a"`)...)
	r.ContentLength = attachments.MaxBytes + 1024*1024 // as much as nginx lets through
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	file, err := readUpload(r)
	runtime.ReadMemStats(&after)
	if err != nil || string(file.data) != "x" {
		t.Fatalf("%q %v", file.data, err)
	}
	if got := (after.TotalAlloc - before.TotalAlloc) >> 20; got > 32 {
		t.Errorf("%d MiB allocated for 200 parts of one byte", got)
	}
}

// An ordinary upload is read as before: the file with its name, the fields asked for, and of two files the last one that
// arrived whole.
func TestAnOrdinaryUploadIsReadAsBefore(t *testing.T) {
	long := strings.Repeat("ab", 3000)
	const one, two = `name="file"; filename="one.pdf"`, `name="file"; filename="two.pdf"`
	broken := "--X\r\nContent-Disposition: form-data; " + one + "\r\n\r\nfirst\r\n--X\r\nContent-Disposition: form-data; " +
		two + "\r\n\r\n" + long
	cut := httptest.NewRequest("POST", "/", strings.NewReader(broken))
	cut.Header.Set("Content-Type", "multipart/form-data; boundary=X")
	for _, c := range []struct {
		request          *http.Request
		name, data, what string
	}{
		{form([2]string{one, long}, [2]string{`name="ai"`, "0"}), "one.pdf", long, "a file and a field"},
		{form([2]string{one, long}, [2]string{two, "short"}), "two.pdf", "short", "a long file, then a short one"},
		{form([2]string{one, "a"}, [2]string{two, long}, [2]string{one, "third"}), "one.pdf", "third", "three files"},
		{cut, "one.pdf", "first", "the second file cut off"},
	} {
		file, err := readUpload(c.request, "ai")
		if err != nil || file.name != c.name || string(file.data) != c.data {
			t.Errorf("%s: %q %.20q (%d bytes) %v", c.what, file.name, file.data, len(file.data), err)
		}
		if c.what == "a file and a field" && (file.fields["ai"] == nil || *file.fields["ai"] != "0") {
			t.Errorf("the field: %v", file.fields)
		}
	}
}
