package api

// import_api.py's routes: the import of transactions from a file, its schema and its template. The rules are in package
// importer.

import (
	"context"
	"net/http"
	"reflect"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/importer"
)

// Body_preview_import_api_v1_import_preview_post is the name FastAPI gives the multipart body.
type Body_preview_import_api_v1_import_preview_post struct {
	File    formFile `json:"file"`
	Changes string   `json:"changes,omitempty" default:""`
	AI      string   `json:"ai,omitempty" default:""`
	Matches string   `json:"matches,omitempty" default:""`
}

// Body_run_import_api_v1_import_post is the name FastAPI gives the multipart body.
type Body_run_import_api_v1_import_post struct {
	File              formFile `json:"file"`
	IncludeDuplicates string   `json:"include_duplicates,omitempty" default:""`
	Changes           string   `json:"changes,omitempty" default:""`
	Matches           string   `json:"matches,omitempty" default:""`
}

type fileOutput struct {
	ContentType string `header:"Content-Type"`
	Disposition string `header:"Content-Disposition"`
	Body        []byte
}

// importForm is the form of an import: the file, and the other fields by name ("" for one that wasn't sent).
func importForm(r *http.Request, names ...string) (importer.File, map[string]string, error) {
	file, err := readUpload(r, names...)
	if err != nil {
		return importer.File{}, nil, err
	}
	fields := map[string]string{}
	for _, name := range names {
		value, sent := file.fields[name]
		if !sent {
			continue
		}
		if value == nil {
			return importer.File{}, nil, formFieldRefused(name)
		}
		fields[name] = *value
	}
	return importer.File{Name: file.name, Data: file.data}, fields, nil
}

func (s *server) importer() importer.Service {
	return importer.Service{DB: s.DB, AI: s.ai, Now: s.Now}
}

func (s *server) importRoutes() {
	const run, preview, schema, template = "/api/v1/import", "/api/v1/import/preview", "/api/v1/import/schema",
		"/api/v1/import/template.csv"

	// Python answers a dict: the document says no more
	huma.Register(s.api, s.loggedIn("preview_import", http.MethodPost, preview),
		func(ctx context.Context, in *struct{ uploadRequest }) (*struct{ Body any }, error) {
			file, fields, err := importForm(in.request, "changes", "ai", "matches")
			if err != nil {
				return nil, err
			}
			choices, err := importer.ParseChoices(ctx, fields["changes"], fields["matches"])
			if err != nil {
				return nil, err
			}
			out, err := s.importer().Preview(ctx, auth.From(ctx), file, choices, fields["ai"] == "1")
			if err != nil {
				return nil, err
			}
			return &struct{ Body any }{out}, nil
		})
	huma.Register(s.api, s.loggedIn("run_import", http.MethodPost, run),
		func(ctx context.Context, in *struct{ uploadRequest }) (*struct{ Body any }, error) {
			file, fields, err := importForm(in.request, "include_duplicates", "changes", "matches")
			if err != nil {
				return nil, err
			}
			choices, err := importer.ParseChoices(ctx, fields["changes"], fields["matches"])
			if err != nil {
				return nil, err
			}
			out, err := s.importer().Run(ctx, auth.From(ctx), file, choices, fields["include_duplicates"])
			if err != nil {
				return nil, err
			}
			return &struct{ Body any }{out}, nil
		})
	document := s.api.OpenAPI()
	for path, form := range map[string]reflect.Type{
		preview: reflect.TypeFor[Body_preview_import_api_v1_import_preview_post](),
		run:     reflect.TypeFor[Body_run_import_api_v1_import_post](),
	} {
		document.Paths[path].Post.RequestBody = &huma.RequestBody{
			Required: true, Content: map[string]*huma.MediaType{
				"multipart/form-data": {Schema: document.Components.Schemas.Schema(form, true, "")},
			},
		}
	}

	jsonSchema := s.loggedIn("import_schema", http.MethodGet, schema)
	jsonSchema.Responses = map[string]*huma.Response{"200": {
		Description: "Successful Response",
		Content:     map[string]*huma.MediaType{"application/json": {Schema: &huma.Schema{}}},
	}}
	huma.Register(s.api, jsonSchema, func(ctx context.Context, _ *struct{}) (*fileOutput, error) {
		body, err := s.importer().Schema(ctx, auth.From(ctx))
		return &fileOutput{ContentType: "application/json", Body: body}, err
	})
	csv := s.loggedIn("import_template", http.MethodGet, template)
	csv.Responses = jsonSchema.Responses
	huma.Register(s.api, csv, func(context.Context, *struct{}) (*fileOutput, error) {
		return &fileOutput{
			ContentType: "text/csv; charset=utf-8",
			Disposition: `attachment; filename="budget-import-template.csv"`,
			Body:        []byte(importer.Template),
		}, nil
	})
}
