package api

// categories_api.py: everyone reads them, parents add, rename, retype and delete them (Settings → Categories). The
// categories the code needs (system_key) are locked: only their icon can change.

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
)

type nullString = sql.NullString

// Category is schemas.Category; its name is in the request's language for the app's own and the untouched default ones.
type Category struct {
	Name       string  `json:"name"`
	Type       string  `json:"type" enum:"INCOME,EXPENSE,TRANSFER"`
	Icon       *string `json:"icon" nullable:"true"`
	ID         string  `json:"id"`
	IsGlobal   bool    `json:"is_global"`
	SystemKey  *string `json:"system_key" nullable:"true"`
	DefaultKey *string `json:"default_key" nullable:"true"`
}

// CategoryCreate is a new category.
type CategoryCreate struct {
	Name categoryName `json:"name"`
	Type string       `json:"type" enum:"INCOME,EXPENSE,TRANSFER"`
	Icon *string      `json:"icon,omitempty" nullable:"true" maxLength:"8"`
}

// CategoryUpdate changes what is sent; null says nothing, except for the icon, which it takes away.
type CategoryUpdate struct {
	Name *categoryName `json:"name,omitempty" nullable:"true"`
	Type *string       `json:"type,omitempty" nullable:"true" enum:"INCOME,EXPENSE,TRANSFER"`
	Icon iconChange    `json:"icon,omitempty"`
}

// CategoryUsage is how often each kind of thing uses a category.
type CategoryUsage struct {
	Transactions int `json:"transactions"`
	Budgets      int `json:"budgets"`
	PlannedCosts int `json:"planned_costs"`
	ImportRules  int `json:"import_rules"`
	ArticleRules int `json:"article_rules"`
	Items        int `json:"items"`
}

// describe is "Used by 2 transactions and 1 budget", from the counts that aren't zero.
func describe(lang i18n.Lang, counts CategoryUsage) string {
	var parts []string
	for _, c := range []struct {
		field string
		n     int
	}{
		{"transactions", counts.Transactions}, {"budgets", counts.Budgets}, {"planned_costs", counts.PlannedCosts},
		{"import_rules", counts.ImportRules}, {"article_rules", counts.ArticleRules}, {"items", counts.Items},
	} {
		if c.n != 0 {
			parts = append(parts, messages.Plural(lang, "used_"+c.field, c.n, nil))
		}
	}
	listed := parts[0]
	if last := len(parts) - 1; last > 0 {
		listed = strings.Join(parts[:last], ", ") + messages.Text(lang, "list_and", nil) + parts[last]
	}
	return messages.Text(lang, "used_by", messages.Args{"list": listed})
}

// usageCounts is, per category in use, how often.
func usageCounts(ctx context.Context, tx *q.Queries) (map[string]CategoryUsage, error) {
	rows, err := tx.CategoryUsage(ctx)
	if err != nil {
		return nil, err
	}
	usage := map[string]CategoryUsage{}
	for _, row := range rows {
		id := row.CategoryID.String
		if id == "" {
			continue
		}
		counts, n := usage[id], int(row.Uses)
		switch row.Field {
		case "transactions":
			counts.Transactions = n
		case "budgets":
			counts.Budgets = n
		case "planned_costs":
			counts.PlannedCosts = n
		case "import_rules":
			counts.ImportRules = n
		case "article_rules":
			counts.ArticleRules = n
		case "items":
			counts.Items = n
		}
		usage[id] = counts
	}
	return usage, nil
}

// i18nCategory is what of the row its names depend on.
func i18nCategory(c q.Category) i18n.Category {
	return i18n.Category{Name: c.Name.String, SystemKey: c.SystemKey.String, DefaultKey: c.DefaultKey.String}
}

func categoryOf(ctx context.Context, c q.Category) Category {
	return Category{
		Name: i18n.CategoryName(i18n.Of(ctx), i18nCategory(c)), Type: c.Type.String, Icon: pointer(c.Icon), ID: c.ID,
		IsGlobal: c.IsGlobal.Bool, SystemKey: pointer(c.SystemKey), DefaultKey: pointer(c.DefaultKey),
	}
}

func pointer(s sql.NullString) *string {
	if !s.Valid {
		return nil
	}
	return &s.String
}

// nameTaken says whether a category other than except has the name; a locked one's is taken in every language.
func nameTaken(ctx context.Context, tx *q.Queries, name, except string) (bool, error) {
	categories, err := tx.Categories(ctx)
	if err != nil {
		return false, err
	}
	taken := pytext.Casefold(name)
	for _, c := range categories {
		if c.ID != except && slices.ContainsFunc(i18n.AllNames(i18nCategory(c)), func(n string) bool {
			return n != "" && pytext.Casefold(n) == taken
		}) {
			return true, nil
		}
	}
	return false, nil
}

func getCategory(ctx context.Context, tx *q.Queries, id string) (q.Category, error) {
	category, err := tx.CategoryByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return q.Category{}, messages.Error(ctx, http.StatusNotFound, "category_not_found", nil)
	}
	return category, err
}

func checkKind(ctx context.Context, kind string) error {
	if kind == "TRANSFER" {
		return messages.Error(ctx, http.StatusBadRequest, "category_income_or_expense", nil)
	}
	return nil
}

func requireCategoryParent(ctx context.Context) error {
	return privacy.ParentsOnly(ctx, auth.From(ctx), "only_parents_categories")
}

type categoryBody struct{ Body Category }

func (s *server) categoryRoutes() {
	// Open to everyone; a logged-in person gets the names in their own language
	huma.Register(s.api, huma.Operation{
		OperationID: "list_categories", Method: http.MethodGet, Path: "/api/v1/categories",
		Middlewares: huma.Middlewares{s.Auth.Optional(s.api)},
	}, s.listCategories)
	huma.Register(s.api, s.loggedIn("category_usage", http.MethodGet, "/api/v1/categories/usage"), s.categoryUsage)
	huma.Register(s.api, s.loggedIn("create_category", http.MethodPost, "/api/v1/categories"), s.createCategory)
	huma.Register(s.api, s.loggedIn("update_category", http.MethodPut, "/api/v1/categories/{category_id}"), s.updateCategory)
	huma.Register(s.api, s.loggedIn("delete_category", http.MethodDelete, "/api/v1/categories/{category_id}"), s.deleteCategory)
}

func (s *server) listCategories(ctx context.Context, _ *struct{}) (*struct{ Body []Category }, error) {
	rows, err := q.New(s.DB).Categories(ctx)
	if err != nil {
		return nil, err
	}
	out := &struct{ Body []Category }{}
	for _, row := range rows {
		out.Body = append(out.Body, categoryOf(ctx, row))
	}
	return out, nil
}

func (s *server) categoryUsage(ctx context.Context, _ *struct{}) (*struct{ Body map[string]CategoryUsage }, error) {
	if err := requireCategoryParent(ctx); err != nil {
		return nil, err
	}
	usage, err := usageCounts(ctx, q.New(s.DB))
	return &struct{ Body map[string]CategoryUsage }{usage}, err
}

func (s *server) createCategory(ctx context.Context, in *struct{ Body CategoryCreate }) (*categoryBody, error) {
	if err := requireCategoryParent(ctx); err != nil {
		return nil, err
	}
	if err := checkKind(ctx, in.Body.Type); err != nil {
		return nil, err
	}
	name := string(in.Body.Name)
	row := q.Category{
		ID: db.NewID(), Name: nullString{String: name, Valid: true}, Type: nullString{String: in.Body.Type, Valid: true},
		Icon: orNull(in.Body.Icon), IsGlobal: sql.NullBool{Bool: true, Valid: true},
	}
	out := &categoryBody{}
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		taken, err := nameTaken(ctx, tx, name, "")
		if err != nil {
			return err
		}
		if taken {
			return messages.Error(ctx, http.StatusBadRequest, "category_name_taken", nil)
		}
		out.Body = categoryOf(ctx, row)
		return tx.InsertCategory(ctx, q.InsertCategoryParams(row))
	})
	return out, err
}

func (s *server) updateCategory(ctx context.Context, in *struct {
	CategoryID string `path:"category_id"`
	Body       CategoryUpdate
}) (*categoryBody, error) {
	if err := requireCategoryParent(ctx); err != nil {
		return nil, err
	}
	update, out := in.Body, &categoryBody{}
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		category, err := getCategory(ctx, tx, in.CategoryID)
		if err != nil {
			return err
		}
		name := (*string)(update.Name)
		// The edit form sends the name it shows; any of the category's own names (e.g. the translation) is no rename
		if name != nil && slices.Contains(i18n.AllNames(i18nCategory(category)), *name) {
			name = nil
		}
		renamed := name != nil
		retyped := update.Type != nil && *update.Type != category.Type.String
		if category.SystemKey.String != "" && (renamed || retyped) {
			return messages.Error(ctx, http.StatusBadRequest, "category_locked", nil)
		}
		if renamed {
			taken, err := nameTaken(ctx, tx, *name, category.ID)
			if err != nil {
				return err
			}
			if taken {
				return messages.Error(ctx, http.StatusBadRequest, "category_name_taken", nil)
			}
		}
		if retyped {
			if err := checkKind(ctx, *update.Type); err != nil {
				return err
			}
			// Existing bookings got their sign from the type, so it can only change while nothing uses the category
			usage, err := usageCounts(ctx, tx)
			if err != nil {
				return err
			}
			if counts, used := usage[category.ID]; used {
				return messages.Error(ctx, http.StatusBadRequest, "category_type_in_use",
					messages.Args{"used": describe(i18n.Of(ctx), counts)})
			}
			category.Type = nullString{String: *update.Type, Valid: true}
		}
		if renamed {
			// The family's own name from now on, the same in every language
			category.Name, category.DefaultKey = nullString{String: *name, Valid: true}, nullString{}
		}
		if update.Icon.Set {
			category.Icon = orNull(update.Icon.Value)
		}
		out.Body = categoryOf(ctx, category)
		return tx.UpdateCategory(ctx, q.UpdateCategoryParams{
			Name: category.Name, Type: category.Type, Icon: category.Icon, DefaultKey: category.DefaultKey, ID: category.ID,
		})
	})
	return out, err
}

func (s *server) deleteCategory(ctx context.Context, in *struct {
	CategoryID string `path:"category_id"`
}) (*deletedOutput, error) {
	if err := requireCategoryParent(ctx); err != nil {
		return nil, err
	}
	out := &deletedOutput{}
	out.Body.Deleted = in.CategoryID
	return out, s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		category, err := getCategory(ctx, tx, in.CategoryID)
		if err != nil {
			return err
		}
		if category.SystemKey.String != "" {
			return messages.Error(ctx, http.StatusBadRequest, "category_locked", nil)
		}
		usage, err := usageCounts(ctx, tx)
		if err != nil {
			return err
		}
		if counts, used := usage[category.ID]; used {
			return apierr.New(http.StatusConflict, describe(i18n.Of(ctx), counts))
		}
		// Article rule suggestions are only proposals: they go with their category
		if err := tx.DeleteSuggestionsOfCategory(ctx, category.ID); err != nil {
			return err
		}
		return tx.DeleteCategory(ctx, category.ID)
	})
}
