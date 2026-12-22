// Package emails is emails.py: the family members' e-mail addresses, which say which person a receipt mail comes from.
package emails

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
)

// Normalize is an address as stored and compared.
func Normalize(address string) string { return pytext.Lower(pytext.Strip(address)) }

// Valid is emails_api's ADDRESS, ^[^@\s]+@[^@\s]+\.[^@\s]+$ with Python's whitespace, for a normalized address: one "@",
// no whitespace, and a dot in the domain with something on both sides.
func Valid(address string) bool {
	local, domain, ok := strings.Cut(address, "@")
	if !ok || local == "" || strings.Contains(domain, "@") || strings.ContainsFunc(address, isSpace) {
		return false
	}
	// A dot that is neither the first nor the last character
	return len(domain) > 2 && strings.Contains(domain[1:len(domain)-1], ".")
}

func isSpace(r rune) bool { return pytext.Strip(string(r)) == "" }

// PersonFor is the active person the address is registered for, nil if there is none.
func PersonFor(ctx context.Context, tx *q.Queries, address string) (*auth.User, error) {
	row, err := tx.EmailByAddress(ctx, Normalize(address))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	person, err := tx.UserByID(ctx, row.UserID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if found := auth.FromRow(person); found.IsActive {
		return found, nil
	}
	return nil, nil
}
