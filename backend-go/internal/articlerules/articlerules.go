// Package articlerules is article_rules.py: a receipt article's whole name, ignoring case → category and tags. An import
// looks an article up here first, then asks the AI; what it booked becomes the article's rule. Bookings only propose
// rules (suggestions); parents see, add and change them in Settings.
//
// Everything runs on the caller's transaction.
package articlerules

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/draft"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ownership"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
)

// maxName is the longest name of a rule, in characters.
const maxName = 200

// Rule is an article's rule. TagIDs are in the tags' order by name.
type Rule struct {
	ID, Name, CategoryID string
	TagIDs               []string
}

// Rules are the rules by their normalised name.
type Rules map[string]*Rule

// Load is every rule by its normalised name.
func Load(ctx context.Context, tx *q.Queries) (Rules, error) {
	rows, err := tx.ArticleRules(ctx)
	if err != nil {
		return nil, err
	}
	links, err := tx.ArticleRuleTags(ctx)
	if err != nil {
		return nil, err
	}
	tags := map[string][]string{}
	for _, link := range links {
		tags[link.RuleID] = append(tags[link.RuleID], link.TagID)
	}
	rules := Rules{}
	for _, row := range rows {
		rules[pytext.Key(row.Name)] = &Rule{ID: row.ID, Name: row.Name, CategoryID: row.CategoryID, TagIDs: tags[row.ID]}
	}
	return rules, nil
}

func now() stored.NullTime { return stored.NullTime{V: stored.Time{Time: time.Now()}, Valid: true} }

// setTags makes these the rule's tags.
func setTags(ctx context.Context, tx *q.Queries, ruleID string, tagIDs []string) error {
	if err := tx.DeleteTagLinksOfRule(ctx, ruleID); err != nil {
		return err
	}
	for _, id := range tagIDs {
		if err := tx.InsertArticleRuleTag(ctx, q.InsertArticleRuleTagParams{RuleID: ruleID, TagID: id}); err != nil {
			return err
		}
	}
	return nil
}

func insert(ctx context.Context, tx *q.Queries, name, categoryID string, tagIDs []string) (string, error) {
	id := db.NewID()
	err := tx.InsertArticleRule(ctx, q.InsertArticleRuleParams{
		ID: id, Name: name, NameKey: pytext.Key(name), CategoryID: categoryID, CreatedAt: now(),
	})
	if err != nil {
		return "", err
	}
	return id, setTags(ctx, tx, id, tagIDs)
}

// Learn makes the article's rule this category and these tags (made if new). rules: Load's, given once for many
// articles (a new rule is added to it); nil: loaded here.
func Learn(ctx context.Context, tx *q.Queries, name, categoryID string, tagIDs []string, rules Rules) error {
	if rules == nil {
		var err error
		if rules, err = Load(ctx, tx); err != nil {
			return err
		}
	}
	key := pytext.Key(name)
	rule := rules[key]
	if rule == nil {
		stripped := pytext.Strip(name)
		id, err := insert(ctx, tx, stripped, categoryID, tagIDs)
		if err != nil {
			return err
		}
		rules[key] = &Rule{ID: id, Name: stripped, CategoryID: categoryID, TagIDs: tagIDs}
		return nil
	}
	rule.CategoryID, rule.TagIDs = categoryID, tagIDs
	err := tx.UpdateArticleRule(ctx, q.UpdateArticleRuleParams{
		Name: rule.Name, NameKey: pytext.Key(rule.Name), CategoryID: categoryID, ID: rule.ID,
	})
	if err != nil {
		return err
	}
	return setTags(ctx, tx, rule.ID, tagIDs)
}

// ApplyToDraft gives every line of the draft whose name has a rule its category and tags, marked "rule"; the other
// lines keep the AI's proposal. It changes d (nil: nothing to do). Applied when the draft is handed out, so rules made
// since it was read count.
func ApplyToDraft(ctx context.Context, tx *q.Queries, d *draft.Draft) error {
	if d == nil || len(d.Items) == 0 {
		return nil
	}
	rules, err := Load(ctx, tx)
	if err != nil {
		return err
	}
	for i, item := range d.Items {
		if rule := rules[pytext.Key(item.Name)]; rule != nil {
			d.Items[i].CategoryID, d.Items[i].TagIDs, d.Items[i].Source = rule.CategoryID, rule.TagIDs, "rule"
		}
	}
	return nil
}

// Out is a rule as answered (rule_out).
type Out struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	CategoryID string   `json:"category_id"`
	Category   string   `json:"category"`
	TagIDs     []string `json:"tag_ids"`
}

// categoryNames are the shown names of the categories, by id.
func categoryNames(ctx context.Context, tx *q.Queries) (map[string]string, error) {
	rows, err := tx.Categories(ctx)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, c := range rows {
		names[c.ID] = i18n.CategoryName(i18n.Of(ctx), i18n.Category{
			Name: c.Name.String, SystemKey: c.SystemKey.String, DefaultKey: c.DefaultKey.String,
		})
	}
	return names, nil
}

// shown is the name of the category of a rule or suggestion. One that isn't there is an error (Python's 500).
func shown(names map[string]string, categoryID string) (string, error) {
	name, ok := names[categoryID]
	if !ok {
		return "", errors.New("articlerules: a rule's category is gone")
	}
	return name, nil
}

func (r *Rule) out(names map[string]string) (Out, error) {
	category, err := shown(names, r.CategoryID)
	return Out{ID: r.ID, Name: r.Name, CategoryID: r.CategoryID, Category: category, TagIDs: r.TagIDs}, err
}

// outOfKey is the answer of the rule with this normalised name.
func outOfKey(ctx context.Context, tx *q.Queries, key string) (Out, error) {
	rules, err := Load(ctx, tx)
	if err != nil {
		return Out{}, err
	}
	names, err := categoryNames(ctx, tx)
	if err != nil {
		return Out{}, err
	}
	rule := rules[key]
	if rule == nil {
		return Out{}, errors.New("articlerules: the rule just written is gone")
	}
	return rule.out(names)
}

// List are the rules whose name contains query (ignoring case), by name.
func List(ctx context.Context, tx *q.Queries, query string) ([]Out, error) {
	rules, err := Load(ctx, tx)
	if err != nil {
		return nil, err
	}
	names, err := categoryNames(ctx, tx)
	if err != nil {
		return nil, err
	}
	wanted := pytext.Key(query)
	var found []Out
	for key, rule := range rules {
		if !strings.Contains(key, wanted) {
			continue
		}
		out, err := rule.out(names)
		if err != nil {
			return nil, err
		}
		found = append(found, out)
	}
	slices.SortFunc(found, func(a, b Out) int { return strings.Compare(pytext.Key(a.Name), pytext.Key(b.Name)) })
	return found, nil
}

// In is a rule as sent.
type In struct {
	Name, CategoryID string
	TagIDs           []string
}

// checked is the rule to write for what was sent (name stripped, every tag once), refused as article_rules.checked
// refuses it. ruleID is the rule being changed, "" for a new one.
func checked(ctx context.Context, tx *q.Queries, in In, ruleID string) (In, error) {
	refused := func(key string) (In, error) { return In{}, messages.Error(ctx, http.StatusBadRequest, key, nil) }
	name := pytext.Strip(in.Name)
	if name == "" || pytext.Len(name) > maxName {
		return refused("article_rule_name_invalid")
	}
	rules, err := Load(ctx, tx)
	if err != nil {
		return In{}, err
	}
	if other := rules[pytext.Key(name)]; other != nil && other.ID != ruleID {
		return refused("article_rule_taken")
	}
	category, err := tx.CategoryByID(ctx, in.CategoryID)
	switch {
	case errors.Is(err, sql.ErrNoRows), err == nil && category.Type.String != "EXPENSE":
		return refused("items_need_expense_category")
	case err != nil:
		return In{}, err
	}
	tags, err := ownership.CheckTags(ctx, tx, in.TagIDs)
	if err != nil {
		return In{}, err
	}
	out := In{Name: name, CategoryID: in.CategoryID}
	for _, tag := range tags {
		out.TagIDs = append(out.TagIDs, tag.ID)
	}
	return out, nil
}

// Create adds a rule.
func Create(ctx context.Context, tx *q.Queries, in In) (Out, error) {
	rule, err := checked(ctx, tx, in, "")
	if err != nil {
		return Out{}, err
	}
	if _, err := insert(ctx, tx, rule.Name, rule.CategoryID, rule.TagIDs); err != nil {
		return Out{}, err
	}
	return outOfKey(ctx, tx, pytext.Key(rule.Name))
}

func get(ctx context.Context, tx *q.Queries, id string) (q.ArticleRule, error) {
	rule, err := tx.ArticleRuleByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return rule, messages.Error(ctx, http.StatusNotFound, "article_rule_not_found", nil)
	}
	return rule, err
}

// Update changes a rule.
func Update(ctx context.Context, tx *q.Queries, id string, in In) (Out, error) {
	if _, err := get(ctx, tx, id); err != nil {
		return Out{}, err
	}
	rule, err := checked(ctx, tx, in, id)
	if err != nil {
		return Out{}, err
	}
	err = tx.UpdateArticleRule(ctx, q.UpdateArticleRuleParams{
		Name: rule.Name, NameKey: pytext.Key(rule.Name), CategoryID: rule.CategoryID, ID: id,
	})
	if err != nil {
		return Out{}, err
	}
	if err := setTags(ctx, tx, id, rule.TagIDs); err != nil {
		return Out{}, err
	}
	return outOfKey(ctx, tx, pytext.Key(rule.Name))
}

// Delete removes a rule.
func Delete(ctx context.Context, tx *q.Queries, id string) error {
	if _, err := get(ctx, tx, id); err != nil {
		return err
	}
	if err := tx.DeleteTagLinksOfRule(ctx, id); err != nil {
		return err
	}
	return tx.DeleteArticleRule(ctx, id)
}
