package api

// article_rules.py's routes: a receipt article's whole name → category and tags, and the suggestions bookings make.
// The rules are in package articlerules.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend/internal/articlerules"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/privacy"
)

// RuleIn is an article rule as sent.
type RuleIn struct {
	Name       string      `json:"name"`
	CategoryID string      `json:"category_id"`
	TagIDs     ruleTagList `json:"tag_ids,omitempty"`
}

// ruleTagList is a rule's tags: not sent is none, null is refused (Huma would take it for not sent).
type ruleTagList []string

// UnmarshalJSON implements json.Unmarshaler.
func (l *ruleTagList) UnmarshalJSON(raw []byte) error {
	if string(raw) == "null" {
		return errors.New("tag_ids is null")
	}
	return json.Unmarshal(raw, (*[]string)(l))
}

func (r RuleIn) in() articlerules.In {
	return articlerules.In{Name: r.Name, CategoryID: r.CategoryID, TagIDs: r.TagIDs}
}

// SuggestionAdd is what a parent changes when adding a suggestion.
type SuggestionAdd struct {
	CategoryID *string  `json:"category_id,omitempty" nullable:"true"`
	TagIDs     []string `json:"tag_ids,omitempty" nullable:"true"`
}

type ruleBody struct{ Body articlerules.Out }

type deletedIDOutput struct {
	Body struct {
		Deleted string `json:"deleted"`
	}
}

func deletedID(id string) *deletedIDOutput {
	out := &deletedIDOutput{}
	out.Body.Deleted = id
	return out
}

// requireRuleParent: article rules belong with the import rules, the same people manage them.
func requireRuleParent(ctx context.Context) error {
	return privacy.ParentsOnly(ctx, auth.From(ctx), "only_parents_import_rules")
}

// ruleChange is a parent's change of the rules, in one transaction.
func (s *server) ruleChange(ctx context.Context, change func(ctx context.Context, tx *q.Queries) error) error {
	if err := requireRuleParent(ctx); err != nil {
		return err
	}
	return s.write(ctx, change)
}

// ruleRead is a parent's look at the rules, on one snapshot.
func (s *server) ruleRead(ctx context.Context, read func(tx *q.Queries) error) error {
	if err := requireRuleParent(ctx); err != nil {
		return err
	}
	return db.InTx(ctx, s.DB, read)
}

func (s *server) articleRuleRoutes() {
	const rules, suggestions = "/api/v1/article-rules", "/api/v1/article-rules/suggestions"
	huma.Register(s.api, s.loggedIn("list_rules", http.MethodGet, rules),
		func(ctx context.Context, in *struct {
			Q string `query:"q"`
		}) (out *struct{ Body []articlerules.Out }, err error) {
			out = &struct{ Body []articlerules.Out }{}
			err = s.ruleRead(ctx, func(tx *q.Queries) (err error) {
				out.Body, err = articlerules.List(ctx, tx, in.Q)
				return err
			})
			return out, err
		})
	huma.Register(s.api, s.loggedIn("create_rule", http.MethodPost, rules),
		func(ctx context.Context, in *struct{ Body RuleIn }) (*ruleBody, error) {
			out := &ruleBody{}
			return out, s.ruleChange(ctx, func(ctx context.Context, tx *q.Queries) (err error) {
				out.Body, err = articlerules.Create(ctx, tx, in.Body.in())
				return err
			})
		})
	huma.Register(s.api, s.loggedIn("update_rule", http.MethodPut, rules+"/{rule_id}"),
		func(ctx context.Context, in *struct {
			RuleID string `path:"rule_id"`
			Body   RuleIn
		}) (*ruleBody, error) {
			out := &ruleBody{}
			return out, s.ruleChange(ctx, func(ctx context.Context, tx *q.Queries) (err error) {
				out.Body, err = articlerules.Update(ctx, tx, in.RuleID, in.Body.in())
				return err
			})
		})
	huma.Register(s.api, s.loggedIn("delete_rule", http.MethodDelete, rules+"/{rule_id}"),
		func(ctx context.Context, in *struct {
			RuleID string `path:"rule_id"`
		}) (*deletedIDOutput, error) {
			return deletedID(in.RuleID), s.ruleChange(ctx, func(ctx context.Context, tx *q.Queries) error {
				return articlerules.Delete(ctx, tx, in.RuleID)
			})
		})

	huma.Register(s.api, s.loggedIn("list_suggestions", http.MethodGet, suggestions),
		func(ctx context.Context, _ *struct{}) (out *struct{ Body []articlerules.SuggestionOut }, err error) {
			out = &struct{ Body []articlerules.SuggestionOut }{}
			err = s.ruleRead(ctx, func(tx *q.Queries) (err error) {
				out.Body, err = articlerules.ListSuggestions(ctx, tx, auth.From(ctx))
				return err
			})
			return out, err
		})
	type addedOutput struct {
		Body struct {
			Added int `json:"added"`
		}
	}
	huma.Register(s.api, s.loggedIn("add_all_suggestions", http.MethodPost, suggestions+"/add-all"),
		func(ctx context.Context, _ *struct{}) (*addedOutput, error) {
			out := &addedOutput{}
			return out, s.ruleChange(ctx, func(ctx context.Context, tx *q.Queries) (err error) {
				out.Body.Added, err = articlerules.AddAll(ctx, tx, auth.From(ctx))
				return err
			})
		})
	huma.Register(s.api, s.loggedIn("add_suggestion", http.MethodPost, suggestions+"/{suggestion_id}/add"),
		func(ctx context.Context, in *struct {
			SuggestionID string `path:"suggestion_id"`
			Body         SuggestionAdd
		}) (*ruleBody, error) {
			change := articlerules.Change{TagIDs: in.Body.TagIDs}
			if in.Body.CategoryID != nil {
				change.CategoryID = *in.Body.CategoryID
			}
			out := &ruleBody{}
			return out, s.ruleChange(ctx, func(ctx context.Context, tx *q.Queries) (err error) {
				out.Body, err = articlerules.Add(ctx, tx, auth.From(ctx), in.SuggestionID, change)
				return err
			})
		})
	huma.Register(s.api, s.loggedIn("ignore_suggestion", http.MethodDelete, suggestions+"/{suggestion_id}"),
		func(ctx context.Context, in *struct {
			SuggestionID string `path:"suggestion_id"`
		}) (*deletedIDOutput, error) {
			return deletedID(in.SuggestionID), s.ruleChange(ctx, func(ctx context.Context, tx *q.Queries) error {
				return articlerules.Ignore(ctx, tx, auth.From(ctx), in.SuggestionID)
			})
		})
	// A suggestion's rule may be null, which Huma's nullable tag can't say of a reference
	properties := s.api.OpenAPI().Components.Schemas.Map()["SuggestionOut"].Properties
	properties["rule"] = &huma.Schema{AnyOf: []*huma.Schema{properties["rule"], {Type: "null"}}}
}
