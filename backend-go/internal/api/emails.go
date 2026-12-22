package api

// emails_api.py: the family members' e-mail addresses. A receipt mail is taken only from one of them; parents manage
// them in Settings → Family; a person can have several, an address belongs to one person.

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/emails"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
)

// Email is schemas.Email.
type Email struct {
	ID      string `json:"id"`
	UserID  string `json:"user_id"`
	Address string `json:"address"`
}

// EmailCreate is an address to add.
type EmailCreate struct {
	Address string `json:"address" maxLength:"254"`
}

func requireEmailParent(ctx context.Context) error {
	return privacy.ParentsOnly(ctx, auth.From(ctx), "only_parents_emails")
}

func (s *server) emailRoutes() {
	huma.Register(s.api, s.loggedIn("list_emails", http.MethodGet, "/api/v1/emails"), s.listEmails)
	huma.Register(s.api, s.loggedIn("add_email", http.MethodPost, "/api/v1/users/{user_id}/emails"), s.addEmail)
	huma.Register(s.api, s.loggedIn("delete_email", http.MethodDelete, "/api/v1/emails/{email_id}"), s.deleteEmail)
}

func (s *server) listEmails(ctx context.Context, _ *struct{}) (*struct{ Body []Email }, error) {
	if err := requireEmailParent(ctx); err != nil {
		return nil, err
	}
	rows, err := q.New(s.DB).Emails(ctx)
	if err != nil {
		return nil, err
	}
	out := &struct{ Body []Email }{}
	for _, row := range rows {
		out.Body = append(out.Body, Email(row))
	}
	return out, nil
}

func (s *server) addEmail(ctx context.Context, in *struct {
	UserID string `path:"user_id"`
	Body   EmailCreate
}) (*struct{ Body Email }, error) {
	if err := requireEmailParent(ctx); err != nil {
		return nil, err
	}
	out := &struct{ Body Email }{}
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		if _, err := tx.UserByID(ctx, in.UserID); errors.Is(err, sql.ErrNoRows) {
			return messages.Error(ctx, http.StatusNotFound, "user_not_found", nil)
		} else if err != nil {
			return err
		}
		address := emails.Normalize(in.Body.Address)
		if !emails.Valid(address) {
			return messages.Error(ctx, http.StatusBadRequest, "email_invalid", nil)
		}
		if _, err := tx.EmailByAddress(ctx, address); err == nil {
			return messages.Error(ctx, http.StatusBadRequest, "email_taken", nil)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		out.Body = Email{ID: db.NewID(), UserID: in.UserID, Address: address}
		return tx.InsertEmail(ctx, q.InsertEmailParams(out.Body))
	})
	return out, err
}

type deletedOutput struct {
	Body struct {
		Deleted string `json:"deleted"`
	}
}

func (s *server) deleteEmail(ctx context.Context, in *struct {
	EmailID string `path:"email_id"`
}) (*deletedOutput, error) {
	if err := requireEmailParent(ctx); err != nil {
		return nil, err
	}
	out := &deletedOutput{}
	out.Body.Deleted = in.EmailID
	return out, s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		if _, err := tx.EmailByID(ctx, in.EmailID); errors.Is(err, sql.ErrNoRows) {
			return messages.Error(ctx, http.StatusNotFound, "email_not_found", nil)
		} else if err != nil {
			return err
		}
		return tx.DeleteEmail(ctx, in.EmailID)
	})
}
