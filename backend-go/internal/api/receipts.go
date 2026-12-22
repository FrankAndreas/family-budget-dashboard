package api

// receipt_ai.py's routes: whether the AI is on, and reading a receipt with it. The rules are in packages ai and
// receiptfiles.

import (
	"context"
	"net/http"
	"reflect"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ai"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/attachments"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/draft"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/receiptfiles"
)

// NewAIService is what the app does with the AI: the fake with RECEIPT_AI_FAKE=1, else the Infomaniak service, unless
// deps bring their own client. Build one and keep it: the client remembers what the service refuses.
func NewAIService(deps Deps) *ai.Service {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	settings := ai.Settings{
		Token: deps.Settings.AIToken, ProductID: deps.Settings.AIProductID, Model: deps.Settings.AIModel,
		ReadsPerHour: deps.Settings.AIReadsPerHour,
	}
	client := deps.AI
	switch {
	case client != nil:
	case deps.Settings.AIFake:
		client = ai.Fake{Now: deps.Now}
	default:
		client = &ai.Infomaniak{Settings: settings, Transport: deps.AITransport}
	}
	return &ai.Service{
		DB: deps.DB, Settings: settings, Client: client, Now: deps.Now,
		Files:   attachments.Service{DB: deps.DB, Files: attachments.Files{Dir: deps.Settings.AttachmentsDir}},
		Prepare: receiptfiles.ForAI, PrepareTimeout: deps.ReceiptTimeout,
	}
}

// receiptRead is a receipt read: the draft, and the file kept (its id, and how it was stored).
type receiptRead struct {
	Draft        *draft.Draft  `json:"draft"`
	AttachmentID string        `json:"attachment_id"`
	Attachment   AttachmentOut `json:"attachment"`
}

// Body_read_receipt_api_v1_receipts_read_post is the name FastAPI gives the multipart body.
type Body_read_receipt_api_v1_receipts_read_post struct {
	File formFile `json:"file"`
}

type receiptsStatus struct {
	Body struct {
		Enabled bool `json:"enabled"`
	}
}

func (s *server) receiptRoutes() {
	const read = "/api/v1/receipts/read"
	huma.Register(s.api, s.loggedIn("status", http.MethodGet, "/api/v1/receipts/status"),
		func(context.Context, *struct{}) (*receiptsStatus, error) {
			out := &receiptsStatus{}
			out.Body.Enabled = s.ai.Enabled()
			return out, nil
		})
	// Python answers a dict: the document says no more
	huma.Register(s.api, s.loggedIn("read_receipt", http.MethodPost, read),
		func(ctx context.Context, in *struct{ uploadRequest }) (*struct{ Body any }, error) {
			// The form first: a form without a file is said before a switched-off AI, as in Python
			file, err := readUpload(in.request)
			if err != nil {
				return nil, err
			}
			result, err := s.ai.Read(ctx, auth.From(ctx), file.name, file.data)
			if err != nil {
				return nil, err
			}
			return &struct{ Body any }{receiptRead{
				result.Draft, result.Attachment.ID, attachmentOf(result.Attachment),
			}}, nil
		})
	document := s.api.OpenAPI()
	document.Paths[read].Post.RequestBody = &huma.RequestBody{
		Required: true, Content: map[string]*huma.MediaType{"multipart/form-data": {
			Schema: document.Components.Schemas.Schema(
				reflect.TypeFor[Body_read_receipt_api_v1_receipts_read_post](), true, ""),
		}},
	}
}
