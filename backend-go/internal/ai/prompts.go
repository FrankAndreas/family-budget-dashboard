package ai

// The prompts of receipt_ai.py, word for word (the tests compare them with Python's).

import (
	"fmt"
	"strings"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
)

var prompts = map[i18n.Lang]string{
	i18n.DE: `Du liest einen Kassenbeleg aus der Schweiz (Foto, PDF oder E-Mail).
Gib NUR JSON zurück, in genau diesem Format:
{"shop": "Name des Geschäfts", "date": "YYYY-MM-DD", "total": 0.00,
  "items": [{"name": "Artikel wie auf dem Beleg", "amount": 0.00, "category": "Kategorie", "tags": ["Tag"]}]}
Regeln:
- amount ist der bezahlte Betrag der Zeile in CHF; Rabatte oder Aktionen sind eigene Zeilen mit negativem Betrag.
- category ist genau einer dieser Namen: {categories}
- tags: null bis mehrere dieser Namen, nur wenn sie passen: {tags}
- total ist der Endbetrag des Belegs.
- Lass Kundenkarten-Nummern (Cumulus, Supercard), Kartennummern und Zahlungsdetails weg.`,
	i18n.EN: `You read a receipt from Switzerland (photo, PDF or e-mail).
Return ONLY JSON, in exactly this format:
{"shop": "Name of the shop", "date": "YYYY-MM-DD", "total": 0.00,
  "items": [{"name": "Item as on the receipt", "amount": 0.00, "category": "Category", "tags": ["Tag"]}]}
Rules:
- amount is the line's paid amount in CHF; discounts or promotions are lines of their own with a negative amount.
- category is exactly one of these names: {categories}
- tags: none or several of these names, only when they fit: {tags}
- total is the receipt's final amount.
- Leave out loyalty card numbers (Cumulus, Supercard), card numbers and payment details.`,
}

var textPrompts = map[i18n.Lang]string{
	i18n.DE: `Du ordnest Buchungstexte eines Schweizer Kontoauszugs Kategorien zu.
Gib NUR JSON zurück: ein Objekt, das jeden Text genau wie angegeben auf einen Kategorienamen abbildet.
- Texte unter "out" (Geld ausgegeben) bekommen genau eine dieser Ausgaben-Kategorien: {expense}
- Texte unter "in" (Geld erhalten) bekommen genau eine dieser Einnahmen-Kategorien: {income}
- Wenn du unsicher bist, lass den Text weg.
`,
	i18n.EN: `You assign categories to booking texts from a Swiss bank statement.
Return ONLY JSON: an object mapping each text exactly as given to one category name.
- Texts under "out" (money spent) get exactly one of these expense categories: {expense}
- Texts under "in" (money received) get exactly one of these income categories: {income}
- If you are unsure, leave the text out.
`,
}

var articlePrompts = map[i18n.Lang]string{
	i18n.DE: `Du ordnest Artikel von Schweizer Kassenzetteln (Migros) Kategorien und Tags zu.
Gib NUR JSON zurück: ein Objekt, das jeden Artikelnamen genau wie angegeben auf {"category": "...", "tags": [...]}
abbildet.
- category ist genau einer dieser Namen: {categories}
- tags: keiner oder mehrere dieser Namen, nur wenn sie passen: {tags}
- Wenn du unsicher bist, lass den Artikel weg.
`,
	i18n.EN: `You assign categories and tags to articles from Swiss shop receipts (Migros).
Return ONLY JSON: an object mapping each article name exactly as given to {"category": "...", "tags": [...]}.
- category is exactly one of these names: {categories}
- tags: none or several of these names, only when they fit: {tags}
- If you are unsure, leave the article out.
`,
}

// in is the prompt of the language, German for any other, with its names put in.
func in(prompts map[i18n.Lang]string, lang i18n.Lang, names ...string) string {
	text, ok := prompts[lang]
	if !ok {
		text = prompts[i18n.DE]
	}
	return strings.NewReplacer(names...).Replace(text)
}

// Prompt is the question a receipt goes with.
func Prompt(categories, tags []string, lang i18n.Lang) string {
	list := strings.Join(tags, ", ")
	switch {
	case list != "":
	case lang == i18n.DE:
		list = "(keine)"
	default:
		list = "(none)"
	}
	return in(prompts, lang, "{categories}", strings.Join(categories, ", "), "{tags}", list)
}

// TextPrompt is the question bank texts go with.
func TextPrompt(expense, income, out, incoming []string, lang i18n.Lang) string {
	question := in(textPrompts, lang, "{expense}", strings.Join(expense, ", "), "{income}", strings.Join(income, ", "))
	return question + TextMarker + `{"out": ` + List(out) + `, "in": ` + List(incoming) + "}"
}

// ArticlePrompt is the question receipt articles go with.
func ArticlePrompt(categories, tags, names []string, lang i18n.Lang) string {
	list := strings.Join(tags, ", ")
	if list == "" {
		list = "-"
	}
	question := in(articlePrompts, lang, "{categories}", strings.Join(categories, ", "), "{tags}", list)
	return question + ArticleMarker + List(names)
}

// List is json.dumps(texts, ensure_ascii=False).
func List(texts []string) string {
	var out strings.Builder
	out.WriteByte('[')
	for i, text := range texts {
		if i > 0 {
			out.WriteString(", ")
		}
		out.WriteByte('"')
		for _, r := range text {
			switch r {
			case '"', '\\':
				out.WriteByte('\\')
				out.WriteRune(r)
			case '\n':
				out.WriteString(`\n`)
			case '\r':
				out.WriteString(`\r`)
			case '\t':
				out.WriteString(`\t`)
			case '\b':
				out.WriteString(`\b`)
			case '\f':
				out.WriteString(`\f`)
			default:
				if r < 0x20 {
					fmt.Fprintf(&out, `\u%04x`, r)
				} else {
					out.WriteRune(r)
				}
			}
		}
		out.WriteByte('"')
	}
	out.WriteByte(']')
	return out.String()
}
