package attachments

import (
	"bytes"
	"strings"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
)

// Detect is the file's type from its content (the name only tells an e-mail apart); false if it isn't a receipt type.
func Detect(data []byte, filename string) (string, bool) {
	switch {
	case bytes.HasPrefix(data, []byte("\xff\xd8\xff")):
		return "image/jpeg", true
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png", true
	case bytes.HasPrefix(data, []byte("%PDF-")):
		return "application/pdf", true
	case strings.HasSuffix(pytext.Lower(filename), ".eml") && saysWhoOrWhat(data):
		return "message/rfc822", true
	}
	return "", false
}

// nextLine splits b after its first line, which ends with \r\n, \n or \r; line is without the ending.
func nextLine(b []byte) (line, rest []byte) {
	i := bytes.IndexAny(b, "\r\n")
	switch {
	case i < 0:
		return b, nil
	case b[i] == '\r' && i+1 < len(b) && b[i+1] == '\n':
		return b[:i], b[i+2:]
	}
	return b[:i], b[i+1:]
}

// headerName is the name of a header line: printable ASCII up to the colon.
func headerName(line []byte) (name string, ok bool) {
	for i, c := range line {
		if c == ':' {
			return string(line[:i]), true
		}
		if c < '!' || c > '~' {
			break
		}
	}
	return "", false
}

// saysWhoOrWhat: does the message have a From or a Subject that isn't empty? Read as Python's email package reads the
// headers: they end at the first line that is neither a header, a continuation nor "From "; of a name that comes twice
// the first counts.
func saysWhoOrWhat(data []byte) bool {
	filled := map[string]bool{} // "from", "subject": the first one of each, and whether it has a value
	current := ""               // the one of them whose value the continuation lines go on
	for len(data) > 0 {
		line, rest := nextLine(data)
		data = rest
		if len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
			if current != "" && len(bytes.Trim(line, " \t")) > 0 {
				filled[current] = true
			}
			continue
		}
		name, ok := headerName(line)
		// A line "From x" is a mailbox's envelope, no header
		if bytes.HasPrefix(line, []byte("From ")) {
			current = ""
			continue
		}
		if !ok {
			break
		}
		current = ""
		key := strings.ToLower(name) // ASCII
		if _, seen := filled[key]; seen || key != "from" && key != "subject" {
			continue
		}
		current = key
		filled[key] = len(bytes.Trim(line[len(name)+1:], " \t")) > 0
	}
	return filled["from"] || filled["subject"]
}
