package api

// What Starlette sends with a file, and how its form parser reads a part's header.

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func readTable(t *testing.T, name string, into any) {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatal(err)
	}
}

func TestDispositionAndETagAsStarlette(t *testing.T) {
	var table struct {
		Dispositions []struct{ Name, Type, Header string }
		Etags        []struct {
			Seconds, Nanos, Size int64
			Etag                 string
		}
	}
	readTable(t, "served.json", &table)
	if len(table.Dispositions) < 20 || len(table.Etags) < 20 {
		t.Fatal(len(table.Dispositions), len(table.Etags))
	}
	for _, c := range table.Dispositions {
		if got := disposition(c.Type, c.Name); got != c.Header {
			t.Errorf("%q: %s, want %s", c.Name, got, c.Header)
		}
	}
	for _, c := range table.Etags {
		if got := fileETag(time.Unix(c.Seconds, c.Nanos), c.Size); got != c.Etag {
			t.Errorf("%d.%09d, %d: %s, want %s", c.Seconds, c.Nanos, c.Size, got, c.Etag)
		}
	}
}

func TestFormHeadersAsPythonMultipart(t *testing.T) {
	var table struct {
		Cases []struct {
			Header         string
			Name, Filename *string
		}
	}
	readTable(t, "form_headers.json", &table)
	if len(table.Cases) < 20 {
		t.Fatal(len(table.Cases))
	}
	same := func(got string, found bool, want *string) bool {
		return found == (want != nil) && (!found || got == *want)
	}
	for _, c := range table.Cases {
		raw, err := base64.StdEncoding.DecodeString(c.Header)
		if err != nil {
			t.Fatal(err)
		}
		options := formOptions(string(raw))
		name, hasName := options["name"]
		filename, hasFilename := options["filename"]
		if !same(name, hasName, c.Name) || !same(filename, hasFilename, c.Filename) {
			t.Errorf("%q: %q", raw, options)
		}
	}
}
