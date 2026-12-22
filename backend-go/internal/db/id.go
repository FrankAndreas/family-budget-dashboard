package db

import (
	"crypto/rand"
	"database/sql"
	"fmt"
)

// Null is a text column's value of a text that may be missing: nil is NULL.
func Null(value *string) (out sql.NullString) {
	if value != nil {
		out.String, out.Valid = *value, true
	}
	return out
}

// NewID is a new row's id as Python makes it (str(uuid.uuid4())): random, lower case.
func NewID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
