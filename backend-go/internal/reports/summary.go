package reports

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/amounts"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/assets"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/swisstime"
)

// Ranges are the ranges of a summary.
var Ranges = []string{"month", "3months", "year", "all"}

func day(year int, month time.Month, d int) stored.Date {
	return stored.Date{Time: time.Date(year, month, d, 0, 0, 0, 0, time.UTC)}
}

// rangeStart is the first day of a range, nil for "all".
func rangeStart(period string, today stored.Date) *stored.Date {
	var d stored.Date
	switch period {
	case "month":
		d = swisstime.MonthStart(today, 0)
	case "3months":
		d = swisstime.MonthStart(today, 2)
	case "year":
		d = day(today.Year(), 1, 1)
	default:
		return nil
	}
	return &d
}

// rangeEnd is the first day after a range: a booking dated later (typed in ahead, imported with a future date) counts
// when its month comes, not now. "all" has no end (nil).
func rangeEnd(period string, today stored.Date) *stored.Date {
	var d stored.Date
	switch period {
	case "month", "3months":
		d = swisstime.MonthStart(today, -1)
	case "year":
		d = day(today.Year()+1, 1, 1)
	default:
		return nil
	}
	return &d
}

// CategoryAmount is a category's spending.
type CategoryAmount struct {
	CategoryID string  `json:"category_id"`
	Name       string  `json:"name"`
	Amount     float64 `json:"amount"`
}

// MemberAmount is a child's costs.
type MemberAmount struct {
	MemberID string  `json:"member_id"`
	Name     string  `json:"name"`
	Amount   float64 `json:"amount"`
}

// TagAmount is a tag's spending and what is set aside each month for investments with it.
type TagAmount struct {
	TagID    string  `json:"tag_id"`
	Name     string  `json:"name"`
	Icon     *string `json:"icon" nullable:"true"`
	Amount   float64 `json:"amount"`
	SetAside float64 `json:"set_aside"`
}

// PersonAmount is what was bought for a person.
type PersonAmount struct {
	PersonID string  `json:"person_id"`
	Name     string  `json:"name"`
	Amount   float64 `json:"amount"`
}

// MonthFlow is a month's income and expenses.
type MonthFlow struct {
	Month    string  `json:"month"`
	Income   float64 `json:"income"`
	Expenses float64 `json:"expenses"`
}

// DayFlow is a day's.
type DayFlow struct {
	Date     string  `json:"date"`
	Income   float64 `json:"income"`
	Expenses float64 `json:"expenses"`
}

// Report is a person's numbers of a range.
type Report struct {
	Range      string           `json:"range"`
	Income     float64          `json:"income"`
	Expenses   float64          `json:"expenses"`
	ByCategory []CategoryAmount `json:"by_category"`
	ByChild    []MemberAmount   `json:"by_child"`
	ByTag      []TagAmount      `json:"by_tag"`
	ByPerson   []PersonAmount   `json:"by_person"`
	Months     []MonthFlow      `json:"months"`
	Days       []DayFlow        `json:"days"`
}

// sums are amounts by key, in the order the keys came (Python's dict).
type sums struct {
	keys []string
	of   map[string]float64
}

func newSums() *sums { return &sums{of: map[string]float64{}} }

func (s *sums) add(key string, amount float64) {
	if _, ok := s.of[key]; !ok {
		s.keys = append(s.keys, key)
	}
	s.of[key] += amount
}

type flow struct{ income, expenses float64 }

func (f *flow) add(kind string, amount float64) {
	if kind == amounts.Income {
		f.income += amount
	} else {
		f.expenses += amount
	}
}

// largestFirst sorts by amount, equal ones as they came.
func largestFirst[T any](rows []T, amount func(T) float64) {
	slices.SortStableFunc(rows, func(a, b T) int { return cmp.Compare(amount(b), amount(a)) })
}

// setAside is, per tag, what the owner sets aside each month for the active investments with it (their share of common
// ones); tags with nothing are left out.
func setAside(ctx context.Context, tx *q.Queries, ownerID string, today stored.Date) (*sums, error) {
	splits, err := tx.AllSplits(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := tx.TaggedAssets(ctx)
	if err != nil {
		return nil, err
	}
	result := newSums()
	for _, a := range rows {
		// What is saved up; a lease's rate is booked, so it counts as spent
		plan, err := assets.Plan(a, today)
		if err != nil {
			return nil, err
		}
		share := 0.0
		switch {
		case a.SplitID.String != "":
			i := slices.IndexFunc(splits, func(s q.Split) bool { return s.ID == a.SplitID.String })
			if i >= 0 {
				share = assets.Share(plan.MonthlySetAside, splits[i].Shares.V, ownerID)
			}
		case a.OwnerID.Valid && a.OwnerID.String == ownerID:
			share = plan.MonthlySetAside
		}
		tags, err := tx.TagsOfAsset(ctx, a.ID)
		if err != nil {
			return nil, err
		}
		// In full under each of its tags
		for _, id := range tags {
			result.add(id, share)
		}
	}
	result.keys = slices.DeleteFunc(result.keys, func(id string) bool { return result.of[id] == 0 })
	return result, nil
}

// Summary is the owner's numbers of a range (one of Ranges).
func Summary(ctx context.Context, tx *q.Queries, owner *auth.User, period string, today stored.Date) (Report, error) {
	report := Report{
		Range: period, ByCategory: []CategoryAmount{}, ByChild: []MemberAmount{}, ByTag: []TagAmount{},
		ByPerson: []PersonAmount{}, Months: []MonthFlow{}, Days: []DayFlow{},
	}
	start, end := rangeStart(period, today), rangeEnd(period, today)
	// The charts end with this month; the totals with the range ("year": the whole year, "all": no end)
	var since, until *stored.Date
	if start != nil {
		since = start
		if six := swisstime.MonthStart(today, 5); six.Before(start.Time) {
			since = &six
		}
	}
	if end != nil {
		until = end
		if next := swisstime.MonthStart(today, -1); next.After(end.Time) {
			until = &next
		}
	}
	lines, err := Lines(ctx, tx, owner.ID, since, until)
	if err != nil {
		return report, err
	}
	var total flow
	categories := map[string]q.Category{}
	byCategory, byChild, byTag, byPerson := newSums(), newSums(), newSums(), newSums()
	var months, days []string
	monthly, daily := map[string]*flow{}, map[string]*flow{}
	for back := 5; back >= 0; back-- {
		m := swisstime.MonthStart(today, back).Format("2006-01")
		months, monthly[m] = append(months, m), &flow{}
	}
	first := swisstime.MonthStart(today, 0)
	for d := first.Time; d.Month() == first.Month(); d = d.AddDate(0, 0, 1) {
		text := d.Format("2006-01-02")
		days, daily[text] = append(days, text), &flow{}
	}
	users, err := tx.AllUsers(ctx)
	if err != nil {
		return report, err
	}
	names, dependent := map[string]string{}, map[string]bool{}
	for _, u := range users {
		names[u.ID] = u.Username.String
		dependent[u.ID] = u.Role.String == auth.RoleChild && !u.HasAllowance.Bool
	}
	for _, line := range lines {
		if !line.Date.Valid {
			return report, errors.New("a booking without a date")
		}
		if line.Type != amounts.Income && line.Type != amounts.Expense {
			return report, errors.New("a receipt item of a transfer category")
		}
		local := swisstime.Day(line.Date.V.Time)
		if (start == nil || !local.Before(start.Time)) && (end == nil || local.Before(end.Time)) {
			total.add(line.Type, line.Amount)
			if line.Type == amounts.Expense {
				categories[line.Category.ID] = line.Category
				byCategory.add(line.Category.ID, line.Amount)
				child := line.MemberID
				if child == "" && dependent[line.PersonID] {
					child = line.PersonID
				}
				if child != "" {
					byChild.add(child, line.Amount)
				}
				for _, id := range line.TagIDs {
					byTag.add(id, line.Amount)
				}
				if line.PersonID != "" {
					byPerson.add(line.PersonID, line.Amount)
				}
			}
		}
		if m := monthly[local.Format("2006-01")]; m != nil {
			m.add(line.Type, line.Amount)
		}
		if d := daily[local.Format("2006-01-02")]; d != nil {
			d.add(line.Type, line.Amount)
		}
	}
	aside, err := setAside(ctx, tx, owner.ID, today)
	if err != nil {
		return report, err
	}
	for _, id := range aside.keys {
		byTag.add(id, 0)
	}
	report.Income, report.Expenses = money.Cents(total.income), money.Cents(total.expenses)
	for _, id := range byCategory.keys {
		c := categories[id]
		name := i18n.CategoryName(i18n.Of(ctx), i18n.Category{
			Name: c.Name.String, SystemKey: c.SystemKey.String, DefaultKey: c.DefaultKey.String,
		})
		report.ByCategory = append(report.ByCategory, CategoryAmount{id, name, money.Cents(byCategory.of[id])})
	}
	largestFirst(report.ByCategory, func(c CategoryAmount) float64 { return c.Amount })
	if owner.IsParent() {
		for _, id := range byChild.keys {
			report.ByChild = append(report.ByChild, MemberAmount{id, names[id], money.Cents(byChild.of[id])})
		}
		largestFirst(report.ByChild, func(c MemberAmount) float64 { return c.Amount })
	}
	for _, id := range byTag.keys {
		tag, err := tx.TagByID(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return report, err
		}
		report.ByTag = append(report.ByTag, TagAmount{
			id, tag.Name, pointer(tag.Icon), money.Cents(byTag.of[id]), money.Cents(aside.of[id]),
		})
	}
	largestFirst(report.ByTag, func(t TagAmount) float64 { return t.Amount })
	for _, id := range byPerson.keys {
		report.ByPerson = append(report.ByPerson, PersonAmount{id, names[id], money.Cents(byPerson.of[id])})
	}
	largestFirst(report.ByPerson, func(p PersonAmount) float64 { return p.Amount })
	for _, m := range months {
		report.Months = append(report.Months, MonthFlow{m, money.Cents(monthly[m].income), money.Cents(monthly[m].expenses)})
	}
	for _, d := range days {
		report.Days = append(report.Days, DayFlow{d, money.Cents(daily[d].income), money.Cents(daily[d].expenses)})
	}
	return report, nil
}
