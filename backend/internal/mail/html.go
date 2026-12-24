package mail

import (
	"html"
	"regexp"
	"strings"
	"unicode"

	xhtml "golang.org/x/net/html"
)

// space is what Python's \s takes: Unicode's white space and U+001C to U+001F.
const space = `[\s\x0b\x1c-\x1f\x{85}\p{Z}]`

var blankLines = regexp.MustCompile(`\n` + space + `*\n+`)

// HTMLText is receipt_files.html_text: the visible text of an HTML mail, without scripts and styles; br, p, div, tr and
// li start a new line. It reads as Python's HTMLParser does (which the tests compare).
func HTMLText(page string) string {
	var out strings.Builder
	skipping := 0
	raw := "" // the element whose content is taken as it is, without entities
	// The text since the last tag, held back: at the very end Python may drop it
	held := ""
	z := xhtml.NewTokenizer(strings.NewReader(page))
	for {
		token := z.Next()
		if token == xhtml.ErrorToken {
			// HTMLParser waits for the rest of an entity that may not be whole yet, and never gets it
			if !unfinishedEntity(held) && skipping == 0 {
				out.WriteString(html.UnescapeString(held))
			}
			return blankLines.ReplaceAllString(out.String(), "\n")
		}
		if held != "" {
			if skipping == 0 {
				if raw == "" {
					held = html.UnescapeString(held)
				}
				out.WriteString(held)
			}
			held = ""
		}
		switch token {
		case xhtml.TextToken:
			// Raw: Text() would turn \r\n into \n
			held = string(z.Raw())
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			name, _ := z.TagName()
			tag := string(name)
			switch tag {
			case "script", "style":
				if token == xhtml.StartTagToken {
					skipping++
				}
			case "br", "p", "div", "tr", "li":
				out.WriteString("\n")
			}
			switch {
			case token == xhtml.SelfClosingTagToken:
				z.NextIsNotRawText()
			case tag == "xmp" || tag == "iframe" || tag == "noembed" || tag == "noframes":
				raw = tag
			case tag != "script" && tag != "style" && tag != "textarea" && tag != "title":
				// Python reads the tags inside noscript and plaintext
				z.NextIsNotRawText()
			}
		case xhtml.EndTagToken:
			name, _ := z.TagName()
			tag := string(name)
			if (tag == "script" || tag == "style") && skipping > 0 {
				skipping--
			}
			if tag == raw {
				raw = ""
			}
		}
	}
}

// unfinishedEntity: is there a "&" near the end of the text with neither white space nor ";" after it?
func unfinishedEntity(text string) bool {
	runes := []rune(text)
	for i := len(runes) - 1; i >= 0 && i >= len(runes)-34; i-- {
		switch {
		case runes[i] == '&':
			return true
		case runes[i] == ';' || unicode.IsSpace(runes[i]):
			return false
		}
	}
	return false
}
