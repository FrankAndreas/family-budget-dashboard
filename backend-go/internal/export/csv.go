package export

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
)

// A text starting with one of these runs as a formula when the file is opened in Excel or LibreOffice
const formulaStart = "=+-@\t\r"

// Cell is one CSV field: UTC timestamps with Z, dates as YYYY-MM-DD, empty for no value (nil), numbers and truth values
// as Python prints them. Texts come partly from outside (bank statement texts, receipt items read by the AI, mail
// subjects): one that would start a formula gets a leading ' so a spreadsheet shows it as text.
func Cell(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		if v != "" && strings.IndexByte(formulaStart, v[0]) >= 0 {
			return "'" + v
		}
		return v
	case bool:
		if v {
			return "True"
		}
		return "False"
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return stored.Float(v, 64)
	case time.Time:
		return fmt.Sprintf("%04d-%02d-%02dT%02d:%02d:%02dZ", v.Year(), v.Month(), v.Day(), v.Hour(), v.Minute(), v.Second())
	case stored.Date:
		return v.Format("2006-01-02")
	}
	panic(fmt.Sprintf("export: no cell for a %T", v))
}

// field quotes a field as Python's csv module does (QUOTE_MINIMAL): only for a comma, a quote or a line break.
func field(s string) string {
	if !strings.ContainsAny(s, ",\"\r\n") {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func writeRow(w io.Writer, fields []string) error {
	line := make([]string, len(fields))
	for i, f := range fields {
		line[i] = field(f)
	}
	text := strings.Join(line, ",")
	// A row of one empty field would be an empty line: Python writes it quoted
	if len(fields) == 1 && fields[0] == "" {
		text = `""`
	}
	_, err := io.WriteString(w, text+"\n")
	return err
}

// writeCSV writes a header row and the rows, one at a time.
func writeCSV(w io.Writer, header []string, rows func(yield func([]any) bool)) error {
	if err := writeRow(w, header); err != nil {
		return err
	}
	var err error
	rows(func(row []any) bool {
		fields := make([]string, len(row))
		for i, v := range row {
			fields[i] = Cell(v)
		}
		err = writeRow(w, fields)
		return err == nil
	})
	return err
}

// CSV is a header row and rows as Python's csv writes them with "\n" at the end of each line.
func CSV(header []string, rows [][]any) string {
	var out strings.Builder
	_ = writeCSV(&out, header, func(yield func([]any) bool) {
		for _, row := range rows {
			if !yield(row) {
				return
			}
		}
	})
	return out.String()
}
