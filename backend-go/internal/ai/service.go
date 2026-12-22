package ai

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/articlerules"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/attachments"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/draft"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/memtrim"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
)

// Service is what the app does with the AI. None of it is called inside a transaction.
type Service struct {
	DB       *sql.DB
	Settings Settings
	Client   Client
	// Now is the clock the hour's reads are counted by.
	Now func() time.Time
	// Files keeps the receipts read; Prepare turns one into what the AI gets (receiptfiles.ForAI).
	Files   attachments.Service
	Prepare func(ctx context.Context, filename string, data []byte) ([]Part, error)
	// PrepareTimeout is how long preparing one file may take, waiting for the PDF tools included (0: 45 s).
	PrepareTimeout time.Duration
}

const prepareTimeout = 45 * time.Second

// prepare runs Prepare while the sender is there and within the time limit: nothing is written yet, so whoever hangs up
// stops waiting and working, and leaves no file behind and no read counted.
func (s *Service) prepare(ctx context.Context, filename string, data []byte) ([]Part, error) {
	limit := s.PrepareTimeout
	if limit == 0 {
		limit = prepareTimeout
	}
	preparing, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	parts, err := s.Prepare(preparing, filename, data)
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	// Also when nothing complained: what ended too late (the filter) counts as too late
	case errors.Is(preparing.Err(), context.DeadlineExceeded):
		return nil, messages.Error(ctx, http.StatusBadRequest, "file_type_unsupported", nil)
	}
	return parts, err
}

// File is the file as Prepare made it for the AI, within the time limit of preparing one.
func (s *Service) File(ctx context.Context, filename string, data []byte) ([]Part, error) {
	return s.prepare(ctx, filename, data)
}

// Enabled says whether the AI is switched on.
func (s *Service) Enabled() bool { return s.Settings.Enabled() }

// complete asks the service, and gives back the memory of the request (pictures go in it) afterwards.
func (s *Service) complete(ctx context.Context, parts []Part, schema *Schema) (string, error) {
	defer memtrim.Soon()
	return s.Client.Complete(ctx, parts, schema)
}

// Ask asks the service one question, for those who make their own (package ask).
func (s *Service) Ask(ctx context.Context, parts []Part, schema *Schema) (string, error) {
	return s.complete(ctx, parts, schema)
}

func named(c q.Category) i18n.Category {
	return i18n.Category{Name: c.Name.String, SystemKey: c.SystemKey.String, DefaultKey: c.DefaultKey.String}
}

// names reads the categories and tags, as they are at this moment.
func (s *Service) names(ctx context.Context) (categories []q.Category, tags []q.Tag, err error) {
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
		if categories, err = tx.Categories(ctx); err != nil {
			return err
		}
		tags, err = tx.Tags(ctx)
		return err
	})
	return categories, tags, err
}

// ofKind are the categories of a kind; with plain, not the ones the app books itself (Unsorted, ...).
func ofKind(categories []q.Category, kind string, plain bool) []q.Category {
	var out []q.Category
	for _, c := range categories {
		if c.Type.String == kind && !(plain && c.SystemKey.String != "") {
			out = append(out, c)
		}
	}
	return out
}

// byCasefold sorts texts as Python's sorted(key=str.casefold).
func byCasefold(texts []string) []string {
	slices.SortStableFunc(texts, func(a, b string) int { return strings.Compare(pytext.Casefold(a), pytext.Casefold(b)) })
	return texts
}

// shown are the names of the categories in the language, each once, in order.
func shown(ctx context.Context, categories []q.Category) []string {
	var names []string
	for _, c := range categories {
		names = append(names, i18n.CategoryName(i18n.Of(ctx), named(c)))
	}
	slices.Sort(names)
	return byCasefold(slices.Compact(names))
}

func tagNames(tags []q.Tag) []string {
	names := make([]string, len(tags))
	for i, t := range tags {
		names[i] = t.Name
	}
	return names
}

// Draft is ai_draft: the AI's draft of a receipt (the file as Prepare made it), in the current language; a 502 if the
// AI is down or answers nonsense. The caller counts the read.
func (s *Service) Draft(ctx context.Context, parts []Part) (*draft.Draft, error) {
	categories, tags, err := s.names(ctx)
	if err != nil {
		return nil, err
	}
	expense := ofKind(categories, "EXPENSE", false)
	ids := map[string]string{}
	unsorted := ""
	for _, c := range expense {
		for _, name := range i18n.AllNames(named(c)) {
			ids[pytext.Casefold(name)] = c.ID
		}
		if unsorted == "" && c.SystemKey.String == "UNSORTED" {
			unsorted = c.ID
		}
	}
	if unsorted == "" && len(expense) > 0 {
		unsorted = expense[0].ID
	}
	tagIDs := map[string]string{}
	for _, t := range tags {
		tagIDs[pytext.Casefold(t.Name)] = t.ID
	}
	// The tags of a receipt's question in the order of their code points (sorted())
	list := tagNames(tags)
	slices.Sort(list)
	question := Part{Text: Prompt(shown(ctx, expense), list, i18n.Of(ctx))}
	answer, err := s.complete(ctx, append([]Part{question}, parts...), nil)
	if errors.Is(err, ErrUnavailable) {
		return nil, messages.Error(ctx, http.StatusBadGateway, "receipt_ai_unavailable", nil)
	}
	if err != nil {
		return nil, err
	}
	d, err := Parse(answer, ids, tagIDs, unsorted)
	if err != nil {
		return nil, messages.Error(ctx, http.StatusBadGateway, "receipt_ai_unreadable", nil)
	}
	return d, nil
}

// Result is a receipt read: the draft, and the file as it is kept.
type Result struct {
	Draft      *draft.Draft
	Attachment q.Attachment
}

// Off refuses when the AI isn't configured.
func (s *Service) Off(ctx context.Context) error {
	if s.Enabled() {
		return nil
	}
	return messages.Error(ctx, http.StatusBadRequest, "receipt_ai_off", nil)
}

// Read is receipt_ai.read: it reads a receipt file with the AI, and keeps the file as me's pending attachment. Once the
// read is counted it goes on when the client hangs up, as Python's does.
func (s *Service) Read(ctx context.Context, me *auth.User, filename string, data []byte) (Result, error) {
	if err := s.Off(ctx); err != nil {
		return Result{}, err
	}
	// The file is checked before a read is counted or anything is stored
	parts, err := s.prepare(ctx, filename, data)
	if err != nil {
		return Result{}, err
	}
	ctx = context.WithoutCancel(ctx)
	if err := TakeRead(ctx, s.DB, me.ID, s.Settings.ReadsPerHour, s.Now(), ReceiptReads); err != nil {
		return Result{}, err
	}
	// Kept as a pending attachment: booking the receipt links it, otherwise the sweep removes it after a day
	attachment, err := s.Files.Store(ctx, me, filename, data, nil)
	if err != nil {
		return Result{}, err
	}
	d, err := s.Draft(ctx, parts)
	if err != nil {
		return Result{}, err
	}
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) error { return articlerules.ApplyToDraft(ctx, tx, d) })
	return Result{d, attachment}, err
}

// What became of asking for suggestions.
const (
	StatusOff    = "off"
	StatusOK     = "ok"
	StatusCapped = "capped"
	StatusLimit  = "limit"
	StatusFailed = "failed"
)

// take counts a read; limit is the refusal's text when the hour's reads are used up.
func (s *Service) take(ctx context.Context, userID string) (limit *string, err error) {
	err = TakeRead(ctx, s.DB, userID, s.Settings.ReadsPerHour, s.Now(), ReceiptReads)
	var refused *apierr.Error
	if errors.As(err, &refused) && refused.Status == http.StatusTooManyRequests {
		text := refused.Error()
		return &text, nil
	}
	return nil, err
}

func textOf(ctx context.Context, key string, args messages.Args) *string {
	text := messages.Text(i18n.Of(ctx), key, args)
	return &text
}

// Suggest is suggest: categories for bank texts no rule knows. One call, counted as one read. Only the texts and the
// category names are sent, and not the texts of money between people.
func (s *Service) Suggest(ctx context.Context, me *auth.User, out, in []string) (
	found map[string]string, status string, message *string, err error,
) {
	found = map[string]string{}
	if !s.Enabled() {
		return found, StatusOff, nil, nil
	}
	ctx = context.WithoutCancel(ctx)
	out, in = slices.DeleteFunc(slices.Clone(out), PersonToPerson), slices.DeleteFunc(slices.Clone(in), PersonToPerson)
	status = StatusOK
	if len(out)+len(in) > maxTexts {
		out = out[:min(len(out), maxTexts)]
		in = in[:min(len(in), maxTexts-len(out))]
		status, message = StatusCapped, textOf(ctx, "bank_ai_capped", messages.Args{"count": maxTexts})
	}
	if len(out)+len(in) == 0 {
		return found, status, message, nil
	}
	categories, _, err := s.names(ctx)
	if err != nil {
		return found, "", nil, err
	}
	expense, income := ofKind(categories, "EXPENSE", true), ofKind(categories, "INCOME", true)
	allowed := func(categories []q.Category) map[string]string {
		names := map[string]string{}
		for _, c := range categories {
			for _, name := range i18n.AllNames(named(c)) {
				names[pytext.Casefold(name)] = i18n.CategoryName(i18n.Of(ctx), named(c))
			}
		}
		return names
	}
	limit, err := s.take(ctx, me.ID)
	if err != nil || limit != nil {
		return found, StatusLimit, limit, err
	}
	question := TextPrompt(shown(ctx, expense), shown(ctx, income), out, in, i18n.Of(ctx))
	failed := func() (map[string]string, string, *string, error) {
		return map[string]string{}, StatusFailed, textOf(ctx, "bank_ai_failed", nil), nil
	}
	answer, err := s.complete(ctx, []Part{{Text: question}}, nil)
	if errors.Is(err, ErrUnavailable) {
		return failed()
	}
	if err != nil {
		return found, "", nil, err
	}
	parsed, err := ParseTexts(answer, allowed(expense), allowed(income), out, in)
	if err != nil {
		return failed()
	}
	return parsed, status, message, nil
}

// SuggestArticles is suggest_articles: a category and tags for receipt articles no rule knows. One call, counted as one
// read. Only the article names and the category and tag names are sent.
func (s *Service) SuggestArticles(ctx context.Context, me *auth.User, names []string) (
	found map[string]Article, status string, message *string, err error,
) {
	found = map[string]Article{}
	if !s.Enabled() {
		return found, StatusOff, nil, nil
	}
	ctx = context.WithoutCancel(ctx)
	status = StatusOK
	if len(names) > maxTexts {
		names = names[:maxTexts]
		status, message = StatusCapped, textOf(ctx, "article_ai_capped", messages.Args{"count": maxTexts})
	}
	if len(names) == 0 {
		return found, status, message, nil
	}
	categories, tags, err := s.names(ctx)
	if err != nil {
		return found, "", nil, err
	}
	expense := ofKind(categories, "EXPENSE", true)
	ids, tagIDs := map[string]string{}, map[string]string{}
	for _, c := range expense {
		for _, name := range i18n.AllNames(named(c)) {
			ids[pytext.Casefold(name)] = c.ID
		}
	}
	for _, t := range tags {
		tagIDs[pytext.Casefold(t.Name)] = t.ID
	}
	limit, err := s.take(ctx, me.ID)
	if err != nil || limit != nil {
		return found, StatusLimit, limit, err
	}
	question := ArticlePrompt(shown(ctx, expense), byCasefold(tagNames(tags)), names, i18n.Of(ctx))
	failed := func() (map[string]Article, string, *string, error) {
		return map[string]Article{}, StatusFailed, textOf(ctx, "article_ai_failed", nil), nil
	}
	answer, err := s.complete(ctx, []Part{{Text: question}}, nil)
	if errors.Is(err, ErrUnavailable) {
		return failed()
	}
	if err != nil {
		return found, "", nil, err
	}
	parsed, err := ParseArticles(answer, ids, tagIDs, names)
	if err != nil {
		return failed()
	}
	return parsed, status, message, nil
}
