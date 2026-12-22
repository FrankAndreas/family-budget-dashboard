package api

// tags_api.py: tags say what an item is for (Velo, Garten, ...), across categories. Everyone logged in reads them;
// parents add, rename and delete them (Settings → Tags).

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
)

// Tag is schemas.Tag.
type Tag struct {
	ID   string  `json:"id"`
	Name string  `json:"name"`
	Icon *string `json:"icon" nullable:"true"`
}

// TagCreate is a new tag.
type TagCreate struct {
	Name categoryName `json:"name"`
	Icon *string      `json:"icon,omitempty" nullable:"true" maxLength:"8"`
}

// TagUpdate changes what is sent; a null name says nothing, a null icon takes it away.
type TagUpdate struct {
	Name *categoryName `json:"name,omitempty" nullable:"true"`
	Icon iconChange    `json:"icon,omitempty"`
}

// TagUsage is how often each kind of thing uses a tag.
type TagUsage struct {
	Items        int `json:"items"`
	Budgets      int `json:"budgets"`
	Assets       int `json:"assets"`
	ArticleRules int `json:"article_rules"`
}

func tagOf(t q.Tag) Tag { return Tag{ID: t.ID, Name: t.Name, Icon: pointer(t.Icon)} }

func tagNameTaken(ctx context.Context, tx *q.Queries, name, except string) (bool, error) {
	tags, err := tx.Tags(ctx)
	taken := pytext.Casefold(name)
	return slices.ContainsFunc(tags, func(t q.Tag) bool { return t.ID != except && pytext.Casefold(t.Name) == taken }), err
}

func getTag(ctx context.Context, tx *q.Queries, id string) (q.Tag, error) {
	tag, err := tx.TagByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return q.Tag{}, messages.Error(ctx, http.StatusNotFound, "tag_not_found", nil)
	}
	return tag, err
}

func requireTagParent(ctx context.Context) error {
	return privacy.ParentsOnly(ctx, auth.From(ctx), "only_parents_tags")
}

type tagBody struct{ Body Tag }

func (s *server) tagRoutes() {
	huma.Register(s.api, s.loggedIn("list_tags", http.MethodGet, "/api/v1/tags"), s.listTags)
	huma.Register(s.api, s.loggedIn("tag_usage", http.MethodGet, "/api/v1/tags/usage"), s.tagUsage)
	huma.Register(s.api, s.loggedIn("create_tag", http.MethodPost, "/api/v1/tags"), s.createTag)
	huma.Register(s.api, s.loggedIn("update_tag", http.MethodPut, "/api/v1/tags/{tag_id}"), s.updateTag)
	huma.Register(s.api, s.loggedIn("delete_tag", http.MethodDelete, "/api/v1/tags/{tag_id}"), s.deleteTag)
}

func (s *server) listTags(ctx context.Context, _ *struct{}) (*struct{ Body []Tag }, error) {
	rows, err := q.New(s.DB).Tags(ctx)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(rows, func(a, b q.Tag) int {
		return strings.Compare(pytext.Casefold(a.Name), pytext.Casefold(b.Name))
	})
	out := &struct{ Body []Tag }{}
	for _, row := range rows {
		out.Body = append(out.Body, tagOf(row))
	}
	return out, nil
}

func (s *server) tagUsage(ctx context.Context, _ *struct{}) (*struct{ Body map[string]TagUsage }, error) {
	if err := requireTagParent(ctx); err != nil {
		return nil, err
	}
	tx := q.New(s.DB)
	tags, err := tx.Tags(ctx)
	if err != nil {
		return nil, err
	}
	usage := map[string]TagUsage{}
	for _, tag := range tags {
		usage[tag.ID] = TagUsage{}
	}
	rows, err := tx.TagUsage(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		counts, known := usage[row.TagID]
		if !known {
			continue // a broken link of an old database
		}
		n := int(row.Uses)
		switch row.Field {
		case "items":
			counts.Items = n
		case "budgets":
			counts.Budgets = n
		case "assets":
			counts.Assets = n
		case "article_rules":
			counts.ArticleRules = n
		}
		usage[row.TagID] = counts
	}
	return &struct{ Body map[string]TagUsage }{usage}, nil
}

func (s *server) createTag(ctx context.Context, in *struct{ Body TagCreate }) (*tagBody, error) {
	if err := requireTagParent(ctx); err != nil {
		return nil, err
	}
	row := q.Tag{ID: db.NewID(), Name: string(in.Body.Name), Icon: orNull(in.Body.Icon)}
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		taken, err := tagNameTaken(ctx, tx, row.Name, "")
		if err != nil {
			return err
		}
		if taken {
			return messages.Error(ctx, http.StatusBadRequest, "tag_name_taken", nil)
		}
		return tx.InsertTag(ctx, q.InsertTagParams(row))
	})
	return &tagBody{tagOf(row)}, err
}

func (s *server) updateTag(ctx context.Context, in *struct {
	TagID string `path:"tag_id"`
	Body  TagUpdate
}) (*tagBody, error) {
	if err := requireTagParent(ctx); err != nil {
		return nil, err
	}
	out := &tagBody{}
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		tag, err := getTag(ctx, tx, in.TagID)
		if err != nil {
			return err
		}
		if name := in.Body.Name; name != nil {
			taken, err := tagNameTaken(ctx, tx, string(*name), tag.ID)
			if err != nil {
				return err
			}
			if taken {
				return messages.Error(ctx, http.StatusBadRequest, "tag_name_taken", nil)
			}
			tag.Name = string(*name)
		}
		if in.Body.Icon.Set {
			tag.Icon = orNull(in.Body.Icon.Value)
		}
		out.Body = tagOf(tag)
		return tx.UpdateTag(ctx, q.UpdateTagParams{Name: tag.Name, Icon: tag.Icon, ID: tag.ID})
	})
	return out, err
}

type tagDeletedOutput struct {
	Body struct {
		Deleted bool `json:"deleted"`
	}
}

func (s *server) deleteTag(ctx context.Context, in *struct {
	TagID string `path:"tag_id"`
}) (*tagDeletedOutput, error) {
	if err := requireTagParent(ctx); err != nil {
		return nil, err
	}
	out := &tagDeletedOutput{}
	out.Body.Deleted = true
	return out, s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		tag, err := getTag(ctx, tx, in.TagID)
		if err != nil {
			return err
		}
		budgets, err := tx.CountBudgetsOfTag(ctx, nullString{String: tag.ID, Valid: true})
		if err != nil {
			return err
		}
		if budgets > 0 {
			return messages.Error(ctx, http.StatusConflict, "tag_in_budget", nil)
		}
		// Items and investments keep their other tags
		for _, unlink := range []func(context.Context, string) error{
			tx.DeleteItemLinksOfTag, tx.DeleteAssetLinksOfTag, tx.DeleteRuleLinksOfTag, tx.DeleteSuggestionLinksOfTag,
			tx.DeleteTag,
		} {
			if err := unlink(ctx, tag.ID); err != nil {
				return err
			}
		}
		return nil
	})
}
