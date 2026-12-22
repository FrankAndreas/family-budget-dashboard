package api

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// The memory an upload took is given back (memtrim), also after a refusal or an upload that broke off.
func TestAnUploadGivesTheMemoryBack(t *testing.T) {
	calls, before := 0, giveMemoryBack
	giveMemoryBack = func() { calls++ }
	t.Cleanup(func() { giveMemoryBack = before })
	const file = "--X\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.pdf\"\r\n\r\n%PDF-1"
	for _, c := range []struct{ name, contentType, body string }{
		{"a file", "multipart/form-data; boundary=X", file + "\r\n--X--\r\n"},
		{"broken off", "multipart/form-data; boundary=X", file},
		{"no file", "multipart/form-data; boundary=X", "--X--\r\n"},
		{"no name", "multipart/form-data; boundary=X", "--X\r\nContent-Disposition: form-data\r\n\r\nx\r\n--X--\r\n"},
		{"no boundary", "multipart/form-data", "x"},
	} {
		calls = 0
		r := httptest.NewRequest("POST", "/", strings.NewReader(c.body))
		r.Header.Set("Content-Type", c.contentType)
		_, _ = readUpload(r)
		if calls != 1 {
			t.Errorf("%s: %d calls", c.name, calls)
		}
	}
}
