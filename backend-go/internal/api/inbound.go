package api

// inbox.py's POST /inbound: the Cloudflare Email Worker posts a raw mail. No login; a shared secret protects it. It is
// the one route that answers without a login and writes.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"io"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/inbox"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
)

const inboundPath = "/api/v1/inbound"

// secretMatches compares in constant time, whatever the lengths. Starlette reads a header as Latin-1.
func secretMatches(header, secret string) bool {
	runes := make([]rune, len(header))
	for i := range len(header) {
		runes[i] = rune(header[i])
	}
	given, wanted := sha256.Sum256([]byte(string(runes))), sha256.Sum256([]byte(secret))
	return subtle.ConstantTimeCompare(given[:], wanted[:]) == 1
}

// readMail is the request's body, refused when it is larger than a mail may be. Who has said so isn't read at all.
func readMail(ctx context.Context, r *http.Request) ([]byte, error) {
	tooBig := messages.Error(ctx, http.StatusRequestEntityTooLarge, "inbound_too_big", nil)
	if r.ContentLength > inbox.MaxBytes {
		return nil, tooBig
	}
	var body bytes.Buffer
	if r.ContentLength > 0 {
		body.Grow(int(r.ContentLength) + bytes.MinRead)
	}
	// A body that didn't arrive whole is an error, never a mail
	if _, err := body.ReadFrom(io.LimitReader(r.Body, inbox.MaxBytes+1)); err != nil {
		return nil, badForm("Invalid request body.")
	}
	if body.Len() > inbox.MaxBytes {
		return nil, tooBig
	}
	return body.Bytes(), nil
}

func (s *server) mails() inbox.Service {
	return inbox.Service{DB: s.DB, Files: s.attachmentFiles().Files, Now: s.Now}
}

type mailReceived struct {
	Status string `json:"status"`
	ID     string `json:"id,omitempty"`
}

func (s *server) inboundRoutes() {
	huma.Register(s.api, huma.Operation{OperationID: "receive_mail", Method: http.MethodPost, Path: inboundPath},
		func(ctx context.Context, in *struct{ uploadRequest }) (*struct{ Body any }, error) {
			secret := s.Settings.InboundSecret
			if secret == "" {
				return nil, messages.Error(ctx, http.StatusServiceUnavailable, "inbound_off", nil)
			}
			// Before the body is read
			if !secretMatches(in.request.Header.Get("X-Inbound-Secret"), secret) {
				slog.Warn("/inbound: wrong or missing secret")
				return nil, messages.Error(ctx, http.StatusUnauthorized, "inbound_wrong_secret", nil)
			}
			defer giveMemoryBack()
			raw, err := readMail(ctx, in.request)
			if err != nil {
				return nil, err
			}
			entry, err := s.mails().Receive(ctx, raw)
			switch {
			case err != nil:
				// Neither the sender nor the content goes into the log
				slog.Warn("/inbound: mail refused")
				return nil, err
			case entry == nil:
				return &struct{ Body any }{mailReceived{Status: "duplicate"}}, nil
			}
			slog.Info("/inbound: mail stored in the inbox")
			return &struct{ Body any }{mailReceived{Status: "stored", ID: entry.ID}}, nil
		})
}
