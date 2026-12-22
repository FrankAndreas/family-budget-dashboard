package api

// migros_import.py's routes: the Migros receipt export, previewed and imported. The rules are in package migros.

import (
	"context"
	"net/http"
	"reflect"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/migros"
)

// Body_preview_migros_api_v1_import_migros_preview_post is the name FastAPI gives the multipart body.
type Body_preview_migros_api_v1_import_migros_preview_post struct {
	File    formFile `json:"file"`
	Choices string   `json:"choices,omitempty" default:""`
	AI      string   `json:"ai,omitempty" default:""`
}

// Body_run_migros_api_v1_import_migros_post is the name FastAPI gives the multipart body.
type Body_run_migros_api_v1_import_migros_post struct {
	File    formFile `json:"file"`
	Choices string   `json:"choices,omitempty" default:""`
}

func (s *server) migros() migros.Service { return migros.Service{DB: s.DB, AI: s.ai} }

func (s *server) migrosRoutes() {
	const run, preview = "/api/v1/import/migros", "/api/v1/import/migros/preview"

	// Python answers a dict: the document says no more
	huma.Register(s.api, s.loggedIn("preview_migros", http.MethodPost, preview),
		func(ctx context.Context, in *struct{ uploadRequest }) (*struct{ Body any }, error) {
			file, fields, err := importForm(in.request, "choices", "ai")
			if err != nil {
				return nil, err
			}
			out, err := s.migros().Preview(ctx, auth.From(ctx), file.Data, fields["choices"], fields["ai"] == "1")
			if err != nil {
				return nil, err
			}
			return &struct{ Body any }{out}, nil
		})
	huma.Register(s.api, s.loggedIn("run_migros", http.MethodPost, run),
		func(ctx context.Context, in *struct{ uploadRequest }) (*struct{ Body any }, error) {
			file, fields, err := importForm(in.request, "choices")
			if err != nil {
				return nil, err
			}
			out, err := s.migros().Run(ctx, auth.From(ctx), file.Data, fields["choices"])
			if err != nil {
				return nil, err
			}
			return &struct{ Body any }{out}, nil
		})
	document := s.api.OpenAPI()
	for path, form := range map[string]reflect.Type{
		preview: reflect.TypeFor[Body_preview_migros_api_v1_import_migros_preview_post](),
		run:     reflect.TypeFor[Body_run_migros_api_v1_import_migros_post](),
	} {
		document.Paths[path].Post.RequestBody = &huma.RequestBody{
			Required: true, Content: map[string]*huma.MediaType{
				"multipart/form-data": {Schema: document.Components.Schemas.Schema(form, true, "")},
			},
		}
	}
}
