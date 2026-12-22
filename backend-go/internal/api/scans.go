package api

// scans.py's routes: the scanned photos. The rules and the reader are in package scans.

import (
	"context"
	"errors"
	"net/http"
	"reflect"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/attachments"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/draft"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/receiptfiles"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/scans"
)

// NewScans is the scanned photos of the app, with an AI service of their own (NewAIService): give it to Deps.Scans, and
// the routes use the same.
func NewScans(deps Deps) *scans.Reader {
	return scans.New(deps.DB, NewAIService(deps), attachments.Files{Dir: deps.Settings.AttachmentsDir})
}

// photoBody is a photo as answered.
type photoBody struct {
	ID         string        `json:"id"`
	PersonID   *string       `json:"person_id"`
	PersonName *string       `json:"person_name"`
	TakenAt    string        `json:"taken_at"`
	ReadState  string        `json:"read_state"`
	Shop       *string       `json:"shop"`
	Total      *draft.Number `json:"total"`
	Account    *string       `json:"suggested_account_id"`
	Duplicate  bool          `json:"duplicate"`
}

func photoOf(p scans.Photo) photoBody {
	return photoBody{
		ID: p.Row.ID, PersonID: pointer(p.Row.PersonID), PersonName: p.PersonName,
		TakenAt: naiveTime(p.Row.TakenAt.Time), ReadState: p.Row.ReadState, Shop: p.Shop, Total: p.Total,
		Account: p.Account, Duplicate: p.Duplicate,
	}
}

// Body_upload_photo_api_v1_inbox_photos_post is the name FastAPI gives the multipart body.
type Body_upload_photo_api_v1_inbox_photos_post struct {
	File formFile `json:"file"`
	AI   string   `json:"ai,omitempty"`
}

type photoID struct {
	PhotoID string `path:"photo_id"`
}

func (s *server) photoRoutes() {
	const list, one = "/api/v1/inbox/photos", "/api/v1/inbox/photos/{photo_id}"
	huma.Register(s.api, s.loggedIn("upload_photo", http.MethodPost, list),
		func(ctx context.Context, in *struct{ uploadRequest }) (*struct{ Body any }, error) {
			// The form first, as in Python
			file, err := readUpload(in.request, "ai")
			if err != nil {
				return nil, err
			}
			ai, sent := file.fields["ai"]
			if sent && ai == nil {
				return nil, formFieldRefused("ai")
			}
			if err := s.inboxParentsOnly(ctx); err != nil {
				return nil, err
			}
			photo, err := s.Scans.Upload(ctx, auth.From(ctx), file.name, file.data, sent && *ai == "0")
			if err != nil {
				return nil, err
			}
			s.Scans.Wake()
			return &struct{ Body any }{photoOf(photo)}, nil
		})
	document := s.api.OpenAPI()
	document.Paths[list].Post.RequestBody = &huma.RequestBody{
		Required: true, Content: map[string]*huma.MediaType{"multipart/form-data": {
			Schema: document.Components.Schemas.Schema(
				reflect.TypeFor[Body_upload_photo_api_v1_inbox_photos_post](), true, ""),
		}},
	}
	huma.Register(s.api, s.loggedIn("list_photos", http.MethodGet, list),
		func(ctx context.Context, _ *struct{}) (*struct{ Body any }, error) {
			if err := s.inboxParentsOnly(ctx); err != nil {
				return nil, err
			}
			found, err := s.Scans.List(ctx, auth.From(ctx))
			out := []photoBody{}
			for _, photo := range found {
				out = append(out, photoOf(photo))
			}
			return &struct{ Body any }{out}, err
		})

	get := s.loggedIn("photo_thumbnail", http.MethodGet, one+"/thumbnail")
	get.Responses = map[string]*huma.Response{"200": {
		Description: "The picture", Content: map[string]*huma.MediaType{"application/json": {Schema: &huma.Schema{}}},
	}}
	huma.Register(s.api, get, s.thumbnail)

	huma.Register(s.api, s.loggedIn("delete_photo", http.MethodDelete, one),
		func(ctx context.Context, in *photoID) (*deletedBody, error) {
			if err := s.inboxParentsOnly(ctx); err != nil {
				return nil, err
			}
			return &deletedBody{Deleted{in.PhotoID}}, s.Scans.Delete(ctx, in.PhotoID)
		})
	huma.Register(s.api, s.loggedIn("open_photo", http.MethodPost, one+"/open"),
		func(ctx context.Context, in *photoID) (*struct{ Body any }, error) {
			if err := s.inboxParentsOnly(ctx); err != nil {
				return nil, err
			}
			result, err := s.Scans.Open(ctx, auth.From(ctx), in.PhotoID)
			if err != nil {
				return nil, err
			}
			return &struct{ Body any }{receiptRead{
				result.Draft, result.Attachment.ID, attachmentOf(result.Attachment),
			}}, nil
		})
}

func (s *server) thumbnail(ctx context.Context, in *photoID) (*huma.StreamResponse, error) {
	if err := s.inboxParentsOnly(ctx); err != nil {
		return nil, err
	}
	data, err := s.Scans.Picture(ctx, in.PhotoID)
	if err != nil {
		return nil, err
	}
	small, err := receiptfiles.Thumbnail(ctx, data)
	if err != nil {
		// A photo that can't be shown is a fault, as in Python
		return nil, errors.Join(errors.New("thumbnail of a scanned photo"), err)
	}
	return &huma.StreamResponse{Body: func(ctx huma.Context) {
		_, w := humago.Unwrap(ctx)
		h := w.Header()
		h.Set("Content-Type", "image/jpeg")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "private, max-age=3600")
		_, _ = w.Write(small)
	}}, nil
}
