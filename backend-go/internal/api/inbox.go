package api

// inbox.py's routes for the parents: the forwarded mails, releasing and deleting them. The rules are in package inbox.

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
)

// inboxParentsOnly is privacy.parents_only("only_parents_inbox"): it follows the login.
func (s *server) inboxParentsOnly(ctx context.Context) error {
	if auth.From(ctx).IsParent() {
		return nil
	}
	return messages.Error(ctx, http.StatusForbidden, "only_parents_inbox", nil)
}

// inboxEntry is a waiting mail as listed.
type inboxEntry struct {
	ID              string   `json:"id"`
	PersonID        *string  `json:"person_id"`
	PersonName      *string  `json:"person_name"`
	FromAddr        string   `json:"from_addr"`
	Subject         string   `json:"subject"`
	SentAt          *string  `json:"sent_at" nullable:"true"`
	ReceivedAt      string   `json:"received_at"`
	AttachmentNames []string `json:"attachment_names"`
	Size            int64    `json:"size"`
	Account         *string  `json:"suggested_account_id"`
}

// released is a mail opened: the draft (nil without the AI) and the pending attachment.
type released = receiptRead

type entryID struct {
	EntryID string `path:"entry_id"`
}

func (s *server) inboxRoutes() {
	const list, one = "/api/v1/inbox", "/api/v1/inbox/{entry_id}"
	// Python answers lists and dicts: the document says no more
	huma.Register(s.api, s.loggedIn("list_inbox", http.MethodGet, list),
		func(ctx context.Context, _ *struct{}) (*struct{ Body any }, error) {
			if err := s.inboxParentsOnly(ctx); err != nil {
				return nil, err
			}
			found, err := s.mails().List(ctx, auth.From(ctx))
			out := []inboxEntry{}
			for _, e := range found {
				entry := inboxEntry{
					ID: e.Row.ID, PersonID: pointer(e.Row.PersonID), PersonName: e.PersonName, FromAddr: e.Row.FromAddr,
					Subject: e.Row.Subject, ReceivedAt: naiveTime(e.Row.ReceivedAt.Time),
					AttachmentNames: append([]string{}, e.Names...), Size: e.Row.Size, Account: e.Account,
				}
				if e.Row.SentAt.Valid {
					sent := naiveTime(e.Row.SentAt.V.Time)
					entry.SentAt = &sent
				}
				out = append(out, entry)
			}
			return &struct{ Body any }{out}, err
		})
	huma.Register(s.api, s.loggedIn("delete_entry", http.MethodDelete, one),
		func(ctx context.Context, in *entryID) (*deletedBody, error) {
			if err := s.inboxParentsOnly(ctx); err != nil {
				return nil, err
			}
			return &deletedBody{Deleted{in.EntryID}}, s.mails().Delete(ctx, in.EntryID)
		})
	huma.Register(s.api, s.loggedIn("release", http.MethodPost, one+"/release"),
		func(ctx context.Context, in *entryID) (*struct{ Body any }, error) {
			if err := s.inboxParentsOnly(ctx); err != nil {
				return nil, err
			}
			result, err := s.mails().Release(ctx, auth.From(ctx), in.EntryID, s.ai)
			if err != nil {
				return nil, err
			}
			return &struct{ Body any }{released{
				result.Draft, result.Attachment.ID, attachmentOf(result.Attachment),
			}}, nil
		})
}
