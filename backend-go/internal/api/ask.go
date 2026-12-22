package api

// ask_api.py: a question about spending in plain words (design 2026-11-27); the rules are in package ask.

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ai"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ask"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
)

// Question is a question about spending, one's own or, with user_id, somebody's who shared it.
type Question struct {
	Question string  `json:"question" maxLength:"300"`
	UserID   *string `json:"user_id,omitempty" nullable:"true"`
}

// Resolve implements huma.Resolver: the question stripped, and not blank.
func (question *Question) Resolve(huma.Context) []error {
	question.Question = pytext.Strip(question.Question)
	if question.Question == "" {
		return []error{&huma.ErrorDetail{Location: "body.question", Message: "empty question"}}
	}
	return nil
}

type unclear struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

type compared struct {
	From   string  `json:"from"`
	To     string  `json:"to"`
	Amount float64 `json:"amount"`
}

type answered struct {
	Status   string    `json:"status"`
	Kind     string    `json:"kind"`
	Category *string   `json:"category" nullable:"true"`
	Tag      *string   `json:"tag" nullable:"true"`
	From     string    `json:"from"`
	To       string    `json:"to"`
	Amount   float64   `json:"amount"`
	Compare  *compared `json:"compare"`
}

func monthOf(day stored.Date) string { return day.Format("2006-01") }

func (s *server) askRoutes() {
	// Python answers a dict: the document says no more
	huma.Register(s.api, s.loggedIn("ask", http.MethodPost, "/api/v1/reports/ask"), s.ask)
}

func (s *server) ask(ctx context.Context, in *struct{ Body Question }) (*struct{ Body any }, error) {
	if !s.ai.Enabled() {
		return nil, messages.Error(ctx, http.StatusBadRequest, "ask_off", nil)
	}
	// As Python's: it goes on when the client hangs up, the read counted and the service asked
	ctx = context.WithoutCancel(ctx)
	me := auth.From(ctx)
	owner := me
	if in.Body.UserID != nil && *in.Body.UserID != "" {
		err := db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
			owner, err = privacy.CheckUser(ctx, tx, me, *in.Body.UserID, false)
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	if err := ai.TakeRead(ctx, s.DB, me.ID, s.Settings.AIReadsPerHour, s.Now(), ai.Questions); err != nil {
		return nil, err
	}
	today := s.today()
	var categories, tags []string
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
		categories, tags, err = ask.Names(ctx, tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	text := ask.Prompt(in.Body.Question, categories, tags, today, i18n.Of(ctx))
	reply, err := s.ai.Ask(ctx, []ai.Part{{Text: text}}, &ask.Schema)
	if errors.Is(err, ai.ErrUnavailable) {
		return nil, messages.Error(ctx, http.StatusBadGateway, "ask_ai_unavailable", nil)
	}
	if err != nil {
		return nil, err
	}
	out := &struct{ Body any }{}
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		query, err := ask.Parse(ctx, tx, reply, today)
		if err != nil {
			return err
		}
		if query == nil {
			out.Body = unclear{"unclear", messages.Text(i18n.Of(ctx), "ask_unclear", nil)}
			return nil
		}
		body := answered{Status: "ok", Kind: "expense", From: monthOf(query.First), To: monthOf(query.Last)}
		if query.Kind == "INCOME" {
			body.Kind = "income"
		}
		if query.Category != nil {
			name := i18n.CategoryName(i18n.Of(ctx), i18n.Category{
				Name: query.Category.Name.String, SystemKey: query.Category.SystemKey.String,
				DefaultKey: query.Category.DefaultKey.String,
			})
			body.Category = &name
		}
		if query.Tag != nil {
			body.Tag = &query.Tag.Name
		}
		if query.Compare {
			first, last := query.Previous()
			before := compared{From: monthOf(first), To: monthOf(last)}
			if before.Amount, err = ask.Total(ctx, tx, owner.ID, *query, first, last); err != nil {
				return err
			}
			body.Compare = &before
		}
		body.Amount, err = ask.Total(ctx, tx, owner.ID, *query, query.First, query.Last)
		out.Body = body
		return err
	})
	return out, err
}
