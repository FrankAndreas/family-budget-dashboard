package api

// attachments.py's routes: upload, serve and delete receipt files. The rules and the files are in package attachments.

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/attachments"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
)

// AttachmentOut is an attachment as answered.
type AttachmentOut struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
}

type attachmentOutput struct{ Body AttachmentOut }

func attachmentOf(a q.Attachment) AttachmentOut {
	return AttachmentOut{ID: a.ID, Filename: a.Filename, ContentType: a.ContentType, Size: a.Size}
}

// The names FastAPI gives the multipart bodies, which the frontend's types carry.
type (
	Body_add_attachment_api_v1_transactions__transaction_id__attachments_post struct {
		File formFile `json:"file"`
	}
	Body_add_pending_attachment_api_v1_attachments_post struct {
		File formFile `json:"file"`
	}
)

// formFile is an uploaded file in the API's description.
type formFile string

// Schema implements huma.SchemaProvider.
func (formFile) Schema(huma.Registry) *huma.Schema {
	return &huma.Schema{Type: huma.TypeString, Format: "binary"}
}

func (s *server) attachmentFiles() attachments.Service {
	return attachments.Service{DB: s.DB, Files: attachments.Files{Dir: s.Settings.AttachmentsDir}}
}

func (s *server) attachmentRoutes() {
	const booking, pending, one = "/api/v1/transactions/{transaction_id}/attachments", "/api/v1/attachments",
		"/api/v1/attachments/{attachment_id}"

	huma.Register(s.api, s.loggedIn("add_attachment", http.MethodPost, booking),
		func(ctx context.Context, in *struct {
			TransactionID string `path:"transaction_id"`
			uploadRequest
		}) (*attachmentOutput, error) {
			// The form first: a form without a file is said before a booking that isn't there, as in Python
			file, err := readUpload(in.request)
			if err != nil {
				return nil, err
			}
			me := auth.From(ctx)
			err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
				ok, err := attachments.CanAccess(ctx, tx, me, in.TransactionID, true)
				if err == nil && !ok {
					return messages.Error(ctx, http.StatusNotFound, "transaction_not_found", nil)
				}
				return err
			})
			if err != nil {
				return nil, err
			}
			row, err := s.attachmentFiles().Store(ctx, me, file.name, file.data, &in.TransactionID)
			return &attachmentOutput{attachmentOf(row)}, err
		})
	huma.Register(s.api, s.loggedIn("add_pending_attachment", http.MethodPost, pending),
		func(ctx context.Context, in *struct{ uploadRequest }) (*attachmentOutput, error) {
			file, err := readUpload(in.request)
			if err != nil {
				return nil, err
			}
			row, err := s.attachmentFiles().Store(ctx, auth.From(ctx), file.name, file.data, nil)
			return &attachmentOutput{attachmentOf(row)}, err
		})
	// The form is read from the request itself (readUpload): documented only once registered, as Huma would read a body
	// it knows of
	document := s.api.OpenAPI()
	for path, form := range map[string]reflect.Type{
		booking: reflect.TypeFor[Body_add_attachment_api_v1_transactions__transaction_id__attachments_post](),
		pending: reflect.TypeFor[Body_add_pending_attachment_api_v1_attachments_post](),
	} {
		document.Paths[path].Post.RequestBody = &huma.RequestBody{
			Required: true, Content: map[string]*huma.MediaType{
				"multipart/form-data": {Schema: document.Components.Schemas.Schema(form, true, "")},
			},
		}
	}

	get := s.loggedIn("get_attachment", http.MethodGet, one)
	// A file: an answer without a schema
	get.Responses = map[string]*huma.Response{"200": {
		Description: "The file", Content: map[string]*huma.MediaType{"application/json": {Schema: &huma.Schema{}}},
	}}
	huma.Register(s.api, get, s.getAttachment)

	huma.Register(s.api, s.loggedIn("delete_attachment", http.MethodDelete, one),
		func(ctx context.Context, in *struct {
			AttachmentID string `path:"attachment_id"`
		}) (*tagDeletedOutput, error) {
			out := &tagDeletedOutput{}
			out.Body.Deleted = true
			return out, s.attachmentFiles().Delete(ctx, auth.From(ctx), in.AttachmentID)
		})
}

func (s *server) getAttachment(ctx context.Context, in *struct {
	AttachmentID string `path:"attachment_id"`
}) (*huma.StreamResponse, error) {
	var row q.Attachment
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
		row, err = attachments.Readable(ctx, tx, auth.From(ctx), in.AttachmentID, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	// A row without its file is a fault, as in Python: a 500, logged
	file, err := s.attachmentFiles().Files.Open(row.ID)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	// E-mails are only downloaded, never shown: no scripts or tracking images from mails run in the app
	kind := "inline"
	if row.ContentType == "message/rfc822" {
		kind = "attachment"
	}
	return &huma.StreamResponse{Body: func(ctx huma.Context) {
		defer func() {
			if err := file.Close(); err != nil {
				slog.Warn("Closing a receipt file failed", "error", err)
			}
		}()
		r, w := humago.Unwrap(ctx)
		h := w.Header()
		h.Set("Content-Type", row.ContentType)
		h.Set("Content-Disposition", disposition(kind, row.Filename))
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("ETag", fileETag(info.ModTime(), info.Size()))
		// Starlette answers no 304 or 412: the file again, or the part asked for (Range, If-Range)
		for _, name := range []string{"If-Match", "If-None-Match", "If-Modified-Since", "If-Unmodified-Since"} {
			r.Header.Del(name)
		}
		http.ServeContent(w, r, "", info.ModTime(), file)
	}}, nil
}

// disposition is the Content-Disposition of Starlette's FileResponse: a plain name in quotes, any other
// percent-encoded as urllib's quote does it.
func disposition(kind, name string) string {
	const plain = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_.-~/"
	var quoted strings.Builder
	for _, b := range []byte(name) {
		if strings.IndexByte(plain, b) >= 0 {
			quoted.WriteByte(b)
		} else {
			fmt.Fprintf(&quoted, "%%%02X", b)
		}
	}
	if quoted.String() == name {
		return kind + `; filename="` + name + `"`
	}
	return kind + "; filename*=utf-8''" + quoted.String()
}

// fileETag is Starlette's: the md5 of "<st_mtime>-<size>", the time as Python prints the float.
func fileETag(modified time.Time, size int64) string {
	seconds := float64(modified.Unix()) + float64(float64(modified.Nanosecond())*1e-9)
	sum := md5.Sum([]byte(stored.Float(seconds, 64) + "-" + strconv.FormatInt(size, 10)))
	return `"` + hex.EncodeToString(sum[:]) + `"`
}
