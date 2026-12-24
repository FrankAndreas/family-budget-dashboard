package bankcsv

// Python's csv.reader with the default dialect, which Go's encoding/csv differs from: what a quote in the middle of a
// field means, which line breaks end a record and what is refused.

import (
	"errors"
	"strings"
)

// fieldLimit is csv.field_size_limit().
const fieldLimit = 131072

var (
	errNewline = errors.New("csv: a new-line character in an unquoted field")
	errTooLong = errors.New("csv: a field larger than the field limit")
)

type state int

const (
	startRecord state = iota
	startField
	inField
	inQuoted
	quoteInQuoted
	eatNewline
)

// eol stands for the end of a line.
const eol = -1

// Reader reads the records of a text.
type Reader struct {
	text      string
	delimiter rune
	// Line is csv.reader's line_num: the lines read so far
	Line   int
	state  state
	field  strings.Builder
	length int
	record []string
}

// NewReader reads text with the delimiter.
func NewReader(text string, delimiter rune) *Reader { return &Reader{text: text, delimiter: delimiter} }

func (r *Reader) save() {
	r.record = append(r.record, r.field.String())
	r.field.Reset()
	r.length = 0
}

func (r *Reader) add(c rune) error {
	if r.length == fieldLimit {
		return errTooLong
	}
	r.length++
	r.field.WriteRune(c)
	return nil
}

// end saves the field at a line break or at the end of a line.
func (r *Reader) end(c rune) {
	r.save()
	r.state = eatNewline
	if c == eol {
		r.state = startRecord
	}
}

func (r *Reader) process(c rune) error {
	newline := c == '\n' || c == '\r' || c == eol
	switch r.state {
	case startRecord:
		switch {
		case c == eol:
			return nil
		case newline:
			r.state = eatNewline
			return nil
		}
		r.state = startField
		return r.process(c)
	case startField:
		switch {
		case newline:
			r.end(c)
		case c == '"':
			r.state = inQuoted
		case c == r.delimiter:
			r.save()
		default:
			r.state = inField
			return r.add(c)
		}
	case inField:
		switch {
		case newline:
			r.end(c)
		case c == r.delimiter:
			r.save()
			r.state = startField
		default:
			return r.add(c)
		}
	case inQuoted:
		switch c {
		case eol:
		case '"':
			r.state = quoteInQuoted
		default:
			return r.add(c)
		}
	case quoteInQuoted:
		switch {
		case c == '"':
			r.state = inQuoted
			return r.add(c)
		case c == r.delimiter:
			r.save()
			r.state = startField
		case newline:
			r.end(c)
		default:
			r.state = inField
			return r.add(c)
		}
	case eatNewline:
		switch {
		case c == eol:
			r.state = startRecord
		case !newline:
			return errNewline
		}
	}
	return nil
}

// Next is the next record; false when there is none left.
func (r *Reader) Next() ([]string, bool, error) {
	r.record, r.state, r.length = []string{}, startRecord, 0
	r.field.Reset()
	for {
		if r.text == "" {
			if r.length != 0 || r.state == inQuoted {
				r.save()
				return r.record, true, nil
			}
			return nil, false, nil
		}
		line := r.text
		if i := strings.IndexByte(line, '\n'); i >= 0 {
			line = line[:i+1]
		}
		r.text = r.text[len(line):]
		r.Line++
		for _, c := range line {
			if err := r.process(c); err != nil {
				return nil, false, err
			}
		}
		if err := r.process(eol); err != nil {
			return nil, false, err
		}
		if r.state == startRecord {
			return r.record, true, nil
		}
	}
}
