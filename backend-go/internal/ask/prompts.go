package ask

// The prompts and the schema of spending_ask.py, word for word (the tests compare them with Python's).

import (
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ai"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
)

// Schema is the form the answer is to have.
var Schema = ai.Schema(`{"type": "object", "properties": {"kind": {"type": "string", "enum": ["expense", "income", "unknown"]}, "category": {"type": ["string", "null"]}, "tag": {"type": ["string", "null"]}, "from": {"type": "string"}, "to": {"type": "string"}, "compare": {"type": "boolean"}}, "required": ["kind", "category", "tag", "from", "to", "compare"], "additionalProperties": false}`)

var prompts = map[i18n.Lang]string{
	i18n.DE: `Du übersetzt eine Frage zu den Finanzen einer Familie in eine Abfrage. Heute ist {today}.
Gib NUR JSON zurück, in genau diesem Format:
{"kind": "expense", "category": null, "tag": null, "from": "YYYY-MM", "to": "YYYY-MM", "compare": false}
Regeln:
- kind: "expense" für Ausgaben, "income" für Einnahmen, "unknown" wenn die Frage keine Summe von Ausgaben oder
  Einnahmen über einen Zeitraum ist.
- category: genau einer dieser Namen oder null für alle: {categories}
- tag: genau einer dieser Namen oder null; nie category und tag zusammen: {tags}
- Nennt die Frage eine Kategorie oder einen Tag, der nicht in den Listen steht, ist kind "unknown". null nur, wenn
  nach allen Ausgaben oder Einnahmen gefragt wird (z. B. «Wie viel haben wir diesen Monat ausgegeben?»).
- from und to: der erste und der letzte Monat des Zeitraums (beide inklusive). "Diesen Monat" ist {month}; ohne
  Zeitraum in der Frage gilt dieser Monat.
- compare: true, wenn mit dem Zeitraum davor verglichen werden soll.
`,
	i18n.EN: `You turn a question about a family's finances into a query. Today is {today}.
Return ONLY JSON, in exactly this format:
{"kind": "expense", "category": null, "tag": null, "from": "YYYY-MM", "to": "YYYY-MM", "compare": false}
Rules:
- kind: "expense" for spending, "income" for income, "unknown" if the question is not a sum of spending or income over
  a period.
- category: exactly one of these names, or null for all: {categories}
- tag: exactly one of these names, or null; never category and tag together: {tags}
- If the question names a category or tag that is not in the lists, kind is "unknown". Use null only when the
  question asks about all spending or all income (e.g. "How much did we spend this month?").
- from and to: the first and the last month of the period (both included). "This month" is {month}; with no period
  in the question, use this month.
- compare: true if it should be compared with the period before.
`,
}
