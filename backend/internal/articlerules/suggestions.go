package articlerules

// Suggestions: what bookings propose; nothing enters the rules without a parent's Add (spec 2026-10-29).

import (
	"context"
	"database/sql"
	"net/http"
	"slices"
	"strings"

	"github.com/frankandreas/family-budget-dashboard/backend/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/pytext"
)

// Line is a booked line that may propose a rule.
type Line struct {
	Name, CategoryID string
	TagIDs           []string
}

type suggestion struct {
	q.ArticleRuleSuggestion
	tagIDs []string // in the tags' order by name
}

// suggestions are all of them, in the database's order.
func suggestions(ctx context.Context, tx *q.Queries) ([]*suggestion, error) {
	rows, err := tx.Suggestions(ctx)
	if err != nil {
		return nil, err
	}
	links, err := tx.SuggestionTags(ctx)
	if err != nil {
		return nil, err
	}
	tags := map[string][]string{}
	for _, link := range links {
		tags[link.SuggestionID] = append(tags[link.SuggestionID], link.TagID)
	}
	found := make([]*suggestion, len(rows))
	for i, row := range rows {
		found[i] = &suggestion{row, tags[row.ID]}
	}
	return found, nil
}

// proposal is what a suggestion says, comparable: the article, its category and its tags.
func proposal(nameKey, categoryID string, tagIDs []string) string {
	return strings.Join(append([]string{nameKey, categoryID}, sorted(tagIDs)...), "\x00")
}

// visible are the suggestions me may see, in the database's order: those that say what a line on an account me sees was
// booked as. A suggestion doesn't know who booked it, and a parent's money is private unless shared.
func visible(ctx context.Context, tx *q.Queries, me *auth.User) ([]*suggestion, error) {
	all, err := suggestions(ctx, tx)
	if err != nil || len(all) == 0 {
		return nil, err
	}
	accounts, err := privacy.AccessibleAccounts(ctx, tx, me)
	if err != nil {
		return nil, err
	}
	ids := make([]sql.NullString, len(accounts))
	for i, account := range accounts {
		ids[i] = sql.NullString{String: account.ID, Valid: true}
	}
	items, err := tx.BookedArticles(ctx, ids)
	if err != nil {
		return nil, err
	}
	links, err := tx.BookedArticleTags(ctx, ids)
	if err != nil {
		return nil, err
	}
	tags := map[string][]string{}
	for _, link := range links {
		tags[link.ItemID] = append(tags[link.ItemID], link.TagID)
	}
	booked := map[string]bool{}
	for _, item := range items {
		booked[proposal(pytext.Key(item.Name), item.CategoryID, tags[item.ID])] = true
	}
	return slices.DeleteFunc(all, func(s *suggestion) bool {
		return !booked[proposal(s.NameKey, s.CategoryID, s.tagIDs)]
	}), nil
}

func sorted(ids []string) []string { return slices.Sorted(slices.Values(ids)) }

func drop(ctx context.Context, tx *q.Queries, id string) error {
	if err := tx.DeleteTagLinksOfSuggestion(ctx, id); err != nil {
		return err
	}
	return tx.DeleteSuggestion(ctx, id)
}

// Suggest proposes a rule per booked line: one suggestion per article, the latest booking wins; none for a line its
// rule already gives, nor for a child's booking. It returns how many were made or changed.
func Suggest(ctx context.Context, tx *q.Queries, me *auth.User, lines []Line) (int, error) {
	if !me.IsParent() {
		return 0, nil
	}
	rules, err := Load(ctx, tx)
	if err != nil {
		return 0, err
	}
	all, err := suggestions(ctx, tx)
	if err != nil {
		return 0, err
	}
	waiting := map[string]*suggestion{}
	for _, s := range all {
		waiting[s.NameKey] = s
	}
	tags, err := tx.Tags(ctx)
	if err != nil {
		return 0, err
	}
	known := map[string]bool{}
	for _, tag := range tags {
		known[tag.ID] = true
	}
	changed := 0
	for _, line := range lines {
		key := pytext.Key(line.Name)
		if key == "" {
			continue
		}
		wanted := slices.Compact(sorted(line.TagIDs))
		wanted = slices.DeleteFunc(wanted, func(id string) bool { return !known[id] })
		if rule := rules[key]; rule != nil && rule.CategoryID == line.CategoryID &&
			slices.Equal(sorted(rule.TagIDs), wanted) {
			// Booked as its rule says: nothing new (and an older proposal for it is settled)
			if s := waiting[key]; s != nil {
				if err := drop(ctx, tx, s.ID); err != nil {
					return 0, err
				}
				delete(waiting, key)
			}
			continue
		}
		s := waiting[key]
		switch {
		case s == nil:
			s = &suggestion{ArticleRuleSuggestion: q.ArticleRuleSuggestion{ID: db.NewID(), NameKey: key}}
			at := now()
			err = tx.InsertSuggestion(ctx, q.InsertSuggestionParams{
				ID: s.ID, Name: pytext.Strip(line.Name), NameKey: key, CategoryID: line.CategoryID, CreatedAt: at, UpdatedAt: at,
			})
			waiting[key] = s
		case s.CategoryID == line.CategoryID && slices.Equal(sorted(s.tagIDs), wanted):
			continue
		default:
			err = tx.UpdateSuggestion(ctx, q.UpdateSuggestionParams{
				CategoryID: line.CategoryID, UpdatedAt: now(), ID: s.ID,
			})
		}
		if err != nil {
			return 0, err
		}
		s.CategoryID, s.tagIDs = line.CategoryID, wanted
		if err := tx.DeleteTagLinksOfSuggestion(ctx, s.ID); err != nil {
			return 0, err
		}
		for _, id := range wanted {
			err := tx.InsertSuggestionTag(ctx, q.InsertSuggestionTagParams{SuggestionID: s.ID, TagID: id})
			if err != nil {
				return 0, err
			}
		}
		changed++
	}
	return changed, nil
}

// RuleOfSuggestion is the rule a suggestion would change.
type RuleOfSuggestion struct {
	Category string   `json:"category"`
	TagIDs   []string `json:"tag_ids"`
}

// SuggestionOut is a suggestion as answered.
type SuggestionOut struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	CategoryID string            `json:"category_id"`
	Category   string            `json:"category"`
	TagIDs     []string          `json:"tag_ids"`
	Rule       *RuleOfSuggestion `json:"rule"`
}

// ListSuggestions are the suggestions me may see, the latest first (those of one moment by name).
func ListSuggestions(ctx context.Context, tx *q.Queries, me *auth.User) ([]SuggestionOut, error) {
	rules, err := Load(ctx, tx)
	if err != nil {
		return nil, err
	}
	names, err := categoryNames(ctx, tx)
	if err != nil {
		return nil, err
	}
	found, err := visible(ctx, tx, me)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(found, func(a, b *suggestion) int {
		return strings.Compare(pytext.Casefold(a.Name), pytext.Casefold(b.Name))
	})
	// One without a time counts as the oldest: the zero time
	slices.SortStableFunc(found, func(a, b *suggestion) int { return b.UpdatedAt.V.Compare(a.UpdatedAt.V.Time) })
	var out []SuggestionOut
	for _, s := range found {
		category, err := shown(names, s.CategoryID)
		if err != nil {
			return nil, err
		}
		item := SuggestionOut{ID: s.ID, Name: s.Name, CategoryID: s.CategoryID, Category: category, TagIDs: s.tagIDs}
		if rule := rules[s.NameKey]; rule != nil {
			category, err := shown(names, rule.CategoryID)
			if err != nil {
				return nil, err
			}
			item.Rule = &RuleOfSuggestion{Category: category, TagIDs: rule.TagIDs}
		}
		out = append(out, item)
	}
	return out, nil
}

// Change is what a parent changes when adding a suggestion; CategoryID "" and TagIDs nil keep the suggestion's.
type Change struct {
	CategoryID string
	TagIDs     []string
}

// getSuggestion is the suggestion with this id, 404 if there is none that me may see.
func getSuggestion(ctx context.Context, tx *q.Queries, me *auth.User, id string) (*suggestion, error) {
	all, err := visible(ctx, tx, me)
	if err != nil {
		return nil, err
	}
	for _, s := range all {
		if s.ID == id {
			return s, nil
		}
	}
	return nil, messages.Error(ctx, http.StatusNotFound, "article_suggestion_not_found", nil)
}

// adopt makes the suggestion its article's rule (made or updated), with any change; then it is gone.
func adopt(ctx context.Context, tx *q.Queries, s *suggestion, change Change) error {
	in := In{Name: s.Name, CategoryID: change.CategoryID, TagIDs: change.TagIDs}
	if in.CategoryID == "" {
		in.CategoryID = s.CategoryID
	}
	if in.TagIDs == nil {
		in.TagIDs = s.tagIDs
	}
	rules, err := Load(ctx, tx)
	if err != nil {
		return err
	}
	name, ruleID := s.Name, ""
	if existing := rules[s.NameKey]; existing != nil {
		name, ruleID = existing.Name, existing.ID
	}
	rule, err := checked(ctx, tx, in, ruleID)
	if err != nil {
		return err
	}
	if err := Learn(ctx, tx, name, rule.CategoryID, rule.TagIDs, nil); err != nil {
		return err
	}
	return drop(ctx, tx, s.ID)
}

// Add makes the suggestion with this id the article's rule, and answers it.
func Add(ctx context.Context, tx *q.Queries, me *auth.User, id string, change Change) (Out, error) {
	s, err := getSuggestion(ctx, tx, me, id)
	if err != nil {
		return Out{}, err
	}
	if err := adopt(ctx, tx, s, change); err != nil {
		return Out{}, err
	}
	return outOfKey(ctx, tx, s.NameKey)
}

// AddAll adds every suggestion me may see, or none when one can't be; it returns how many.
func AddAll(ctx context.Context, tx *q.Queries, me *auth.User) (int, error) {
	all, err := visible(ctx, tx, me)
	if err != nil {
		return 0, err
	}
	for _, s := range all {
		if err := adopt(ctx, tx, s, Change{}); err != nil {
			return 0, err
		}
	}
	return len(all), nil
}

// Ignore removes a suggestion; a later booking may propose it again.
func Ignore(ctx context.Context, tx *q.Queries, me *auth.User, id string) error {
	if _, err := getSuggestion(ctx, tx, me, id); err != nil {
		return err
	}
	return drop(ctx, tx, id)
}
