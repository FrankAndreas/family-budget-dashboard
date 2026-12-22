package ai

// What is taken of an answer: only what the family's own names allow.

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/draft"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
)

var errNoObject = errors.New("ai: no JSON object")

var braces = regexp.MustCompile(`(?s)\{.*\}`)

// Object is the JSON object in an answer: from its first "{" to its last "}". Numbers stay as written (json.Number).
func Object(answer string) (map[string]any, error) {
	found := braces.FindString(answer)
	if found == "" {
		return nil, errNoObject
	}
	decoder := json.NewDecoder(strings.NewReader(found))
	decoder.UseNumber()
	var out map[string]any
	if err := decoder.Decode(&out); err != nil {
		return nil, errNoObject
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errNoObject
	}
	return out, nil
}

// pyStr is Python's str() of a JSON value. A list or object, which no name is, stays JSON.
func pyStr(value any) string {
	switch v := value.(type) {
	case nil:
		return "None"
	case string:
		return v
	case bool:
		if v {
			return "True"
		}
		return "False"
	case json.Number:
		if strings.ContainsAny(v.String(), ".eE") {
			f, _ := strconv.ParseFloat(v.String(), 64)
			return stored.Float(f, 64)
		}
		return v.String()
	}
	raw, _ := json.Marshal(value)
	return string(raw)
}

// text is str(value or ""): nothing for what Python takes as false.
func text(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case bool:
		if !v {
			return ""
		}
	case json.Number:
		if f, err := strconv.ParseFloat(v.String(), 64); err == nil && f == 0 {
			return ""
		}
	case []any:
		if len(v) == 0 {
			return ""
		}
	case map[string]any:
		if len(v) == 0 {
			return ""
		}
	}
	return pyStr(value)
}

var number = regexp.MustCompile(`-?\p{Nd}+(?:[.,]\p{Nd}+)?`)

// Amount is receipt_ai.amount: 3.5, "3,50", "CHF 3.50", "-2.00" → a number; nil if it isn't one (or none JSON can
// write).
func Amount(value any) *float64 {
	var written string
	switch v := value.(type) {
	case json.Number:
		written = v.String()
	case string:
		written = number.FindString(strings.NewReplacer("'", "", "’", "").Replace(v))
		written = strings.Replace(written, ",", ".", 1)
	default:
		return nil
	}
	f, ok := pytext.Float(written)
	if !ok || math.IsInf(f, 0) || math.IsNaN(f) {
		return nil
	}
	f = money.Cents(f)
	return &f
}

// Parse is receipt_ai.parse: the answer as a draft with ids. categories and tags map casefolded names to ids.
func Parse(answer string, categories, tags map[string]string, unsortedID string) (*draft.Draft, error) {
	data, err := Object(answer)
	if err != nil {
		return nil, err
	}
	raw, _ := data["items"].([]any)
	d := &draft.Draft{Items: []draft.Item{}}
	var amounts []float64
	for _, entry := range raw[:min(len(raw), maxItems)] {
		line, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		item := draft.Item{Name: pytext.Strip(pytext.Cut(text(line["name"]), maxName)), Amount: draft.Int(0), TagIDs: []string{}}
		if item.Name == "" {
			item.Name = "?"
		}
		if a := Amount(line["amount"]); a != nil && *a != 0 {
			item.Amount = draft.Float(*a)
		}
		amounts = append(amounts, item.Amount.Value())
		if item.CategoryID, ok = categories[pytext.Casefold(text(line["category"]))]; !ok {
			item.CategoryID = unsortedID
		}
		named, _ := line["tags"].([]any)
		for _, tag := range named {
			if id, known := tags[pytext.Casefold(pyStr(tag))]; known && !slices.Contains(item.TagIDs, id) {
				item.TagIDs = append(item.TagIDs, id)
			}
		}
		d.Items = append(d.Items, item)
	}
	d.Difference = draft.Int(0)
	if total := Amount(data["total"]); total != nil {
		written := draft.Float(*total)
		d.Total = &written
		d.Difference = draft.Float(money.Cents(*total - money.Sum(amounts...)))
	}
	d.Shop = pytext.Cut(text(data["shop"]), maxName)
	d.Date = pytext.Cut(text(data["date"]), 10)
	return d, nil
}

// ParseTexts is parse_texts: {text: category's name} from the answer; names of the wrong kind or unknown ones are
// dropped. The allowed maps go from every casefolded name to the name to show.
func ParseTexts(answer string, allowedOut, allowedIn map[string]string, out, in []string) (map[string]string, error) {
	data, err := Object(answer)
	if err != nil {
		return nil, err
	}
	found := map[string]string{}
	for _, side := range []struct {
		texts   []string
		allowed map[string]string
	}{{out, allowedOut}, {in, allowedIn}} {
		for _, asked := range side.texts {
			if name := side.allowed[pytext.Casefold(pytext.Strip(text(data[asked])))]; name != "" {
				found[asked] = name
			}
		}
	}
	return found, nil
}

// Article is what the AI proposes for a receipt's article.
type Article struct {
	CategoryID string   `json:"category_id"`
	TagIDs     []string `json:"tag_ids"`
}

// ParseArticles is parse_articles: {name: category and tags} from the answer; the maps go from casefolded names to ids.
// Unknown names, categories and tags are dropped.
func ParseArticles(answer string, categories, tags map[string]string, names []string) (map[string]Article, error) {
	data, err := Object(answer)
	if err != nil {
		return nil, err
	}
	found := map[string]Article{}
	for _, name := range names {
		entry, ok := data[name].(map[string]any)
		if !ok {
			continue
		}
		category := categories[pytext.Casefold(pytext.Strip(text(entry["category"])))]
		if category == "" {
			continue
		}
		article := Article{CategoryID: category, TagIDs: []string{}}
		named, _ := entry["tags"].([]any)
		for _, tag := range named {
			id, known := tags[pytext.Casefold(pytext.Strip(pyStr(tag)))]
			if known && !slices.Contains(article.TagIDs, id) {
				article.TagIDs = append(article.TagIDs, id)
			}
		}
		found[name] = article
	}
	return found, nil
}

// Money sent to or received from a person: the text carries their name, so it isn't sent (2026-10-24 review). Python's
// \b knows Ü as a letter: the borders are written out here. Its re.I takes İ and ı for i.
var personToPerson = func() *regexp.Regexp {
	const other = `[^\p{L}\p{N}_\n]`
	const before, after = `(?:^|[^\p{L}\p{N}_])`, `(?:$|[^\p{L}\p{N}_])`
	pattern := before + `TWINT` + other + `(?:.*` + other + `)?(?:an|von|to|from|gesendet|erhalten|sent|received)` + after +
		`|` + before + `(?:Überweisung|Zahlung|Dauerauftrag|Gutschrift|Auftrag|Transfer|Payment)[ \t]+(?:an|von|to|from)` + after
	// Outside of \p{...} and the group flags there is no "i" that isn't a letter of a word
	return regexp.MustCompile(`(?i)` + strings.NewReplacer("i", `[iİı]`, "I", `[iİı]`).Replace(pattern))
}()

// PersonToPerson says whether a bank text is money between people.
func PersonToPerson(bankText string) bool { return personToPerson.MatchString(bankText) }
