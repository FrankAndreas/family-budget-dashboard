package api

// schemas.py's bookings: the answer (Transaction) and the bodies of a new one and of a change, where "not sent" and
// null differ.

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/bookings"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/finance"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reconcile"
)

// ItemOut is a line of a receipt as answered.
type ItemOut struct {
	ID         string   `json:"id"`
	Position   int64    `json:"position"`
	Name       string   `json:"name"`
	Amount     float64  `json:"amount"`
	CategoryID string   `json:"category_id"`
	PersonID   *string  `json:"person_id" nullable:"true"`
	TagIDs     []string `json:"tag_ids"`
}

// BankRowOut is a line of an imported bank statement.
type BankRowOut struct {
	ID       string  `json:"id"`
	BookedOn string  `json:"booked_on" format:"date"`
	ValutaOn *string `json:"valuta_on" format:"date" nullable:"true"`
	Text     string  `json:"text"`
	Amount   float64 `json:"amount"`
}

// BankRowListed is a bank line with the booking it is linked to.
type BankRowListed struct {
	BankRowOut
	TransactionID *string `json:"transaction_id" nullable:"true"`
}

// bookedShares is {parent's id: percent} as a booking has it: null when not shared.
type bookedShares struct{ finance.Shares }

// Schema implements huma.SchemaProvider.
func (bookedShares) Schema(huma.Registry) *huma.Schema {
	return &huma.Schema{
		Type: huma.TypeObject, Nullable: true, AdditionalProperties: &huma.Schema{Type: huma.TypeInteger},
	}
}

// Transaction is schemas.Transaction: a booking as every route answers it.
type Transaction struct {
	Amount             float64          `json:"amount"`
	Description        *string          `json:"description" nullable:"true"`
	Date               string           `json:"date" format:"date-time"`
	MemberID           *string          `json:"member_id" nullable:"true"`
	SplitID            *string          `json:"split_id" nullable:"true"`
	AssetID            *string          `json:"asset_id" nullable:"true"`
	AssetPurchase      bool             `json:"asset_purchase"`
	Reference          *string          `json:"reference" nullable:"true"`
	ID                 string           `json:"id"`
	AccountID          string           `json:"account_id"`
	CategoryID         string           `json:"category_id"`
	SplitShares        *bookedShares    `json:"split_shares"`
	Items              []ItemOut        `json:"items"`
	Attachments        []AttachmentOut  `json:"attachments"`
	BankRows           []BankRowOut     `json:"bank_rows"`
	ReceiptExpected    bool             `json:"receipt_expected"`
	Difference         *float64         `json:"difference" nullable:"true"`
	DifferenceAccepted bool             `json:"difference_accepted"`
	State              *reconcile.State `json:"state"`
}

// TransactionOut is a booking as answered; the API's description calls it Transaction, as Python's.
type TransactionOut = Transaction

// utcTime is a stored time as answered: marked as UTC, with the microseconds only when there are some (pydantic).
func utcTime(t time.Time) string {
	if t.Nanosecond() == 0 {
		return t.UTC().Format("2006-01-02T15:04:05Z")
	}
	return t.UTC().Format("2006-01-02T15:04:05.000000Z")
}

func bankRowOf(r q.BankRow) BankRowOut {
	out := BankRowOut{ID: r.ID, BookedOn: r.BookedOn.Format("2006-01-02"), Text: r.Text, Amount: money.FromStored(r.Amount)}
	if r.ValutaOn.Valid {
		day := r.ValutaOn.V.Format("2006-01-02")
		out.ValutaOn = &day
	}
	return out
}

// transactionsOut are the bookings as answered, with their items.
func transactionsOut(ctx context.Context, tx *q.Queries, found []reconcile.Annotated) ([]TransactionOut, error) {
	items := map[string][]ItemOut{}
	ids := make([]string, len(found))
	for i, t := range found {
		ids[i] = t.ID
	}
	for start := 0; start < len(ids); start += db.Chunk {
		part := ids[start:min(start+db.Chunk, len(ids))]
		rows, err := tx.ItemsOfTransactions(ctx, part)
		if err != nil {
			return nil, err
		}
		links, err := tx.ItemTagsOfTransactions(ctx, part)
		if err != nil {
			return nil, err
		}
		tags := map[string][]string{}
		for _, l := range links {
			tags[l.ItemID] = append(tags[l.ItemID], l.TagID)
		}
		for _, r := range rows {
			items[r.TransactionID] = append(items[r.TransactionID], ItemOut{
				ID: r.ID, Position: r.Position, Name: r.Name, Amount: money.FromStored(r.Amount), CategoryID: r.CategoryID,
				PersonID: pointer(r.PersonID), TagIDs: tags[r.ID],
			})
		}
	}
	out := make([]TransactionOut, len(found))
	for i, t := range found {
		if !t.Date.Valid {
			return nil, errors.New("a booking without a date")
		}
		o := TransactionOut{
			Amount: money.FromStored(t.Amount.Int64), Description: pointer(t.Description), Date: utcTime(t.Date.V.Time),
			MemberID: pointer(t.MemberID), SplitID: pointer(t.SplitID), AssetID: pointer(t.AssetID),
			AssetPurchase: t.AssetPurchase, Reference: pointer(t.Reference), ID: t.ID, AccountID: t.AccountID.String,
			CategoryID: t.CategoryID.String, Items: items[t.ID], ReceiptExpected: t.ReceiptExpected,
			DifferenceAccepted: t.DifferenceAccepted, State: t.State,
		}
		if t.SplitShares.V != nil {
			o.SplitShares = &bookedShares{t.SplitShares.V}
		}
		if t.Difference.Valid {
			difference := money.FromStored(t.Difference.Int64)
			o.Difference = &difference
		}
		for _, a := range t.Attachments {
			o.Attachments = append(o.Attachments, attachmentOf(a))
		}
		for _, r := range t.BankRows {
			o.BankRows = append(o.BankRows, bankRowOf(r))
		}
		out[i] = o
	}
	return out, nil
}

// nonNull is a field with a default that takes no null (Huma would take null for not sent).
type nonNull[T any] struct{ V T }

// UnmarshalJSON implements json.Unmarshaler.
func (n *nonNull[T]) UnmarshalJSON(raw []byte) error {
	if string(raw) == "null" {
		return errors.New("null is not allowed")
	}
	return json.Unmarshal(raw, &n.V)
}

// Schema implements huma.SchemaProvider.
func (nonNull[T]) Schema(r huma.Registry) *huma.Schema {
	return r.Schema(reflect.TypeFor[T](), true, "")
}

// dateTimeText is pydantic's datetime from a text: a day, or a day and a time, with or without a zone (none is UTC).
type dateTimeText struct{ time.Time }

var dateTimePattern = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})(?:[Tt _](\d{2}:\d{2})(:\d{2}(?:[.,]\d+)?)?` +
	`([Zz]|[+\-−]\d{2}:?\d{2})?)?$`)

// parseDateTime is what pydantic takes for a datetime, apart from numbers (timestamps).
func parseDateTime(text string) (time.Time, error) {
	m := dateTimePattern.FindStringSubmatch(text)
	invalid := errors.New("not a date and time")
	if m == nil {
		return time.Time{}, invalid
	}
	clock, seconds := m[2], m[3]
	if clock == "" {
		clock = "00:00"
	}
	if seconds == "" {
		seconds = ":00"
	}
	// Digits beyond the microsecond are cut off
	if len(seconds) > 10 {
		seconds = seconds[:10]
	}
	t, err := time.Parse("2006-01-02 15:04:05", m[1]+" "+clock+strings.Replace(seconds, ",", ".", 1))
	if err != nil || t.Year() < 1 {
		return time.Time{}, invalid
	}
	zone := strings.Replace(m[4], "−", "-", 1)
	if zone == "" || zone == "Z" || zone == "z" {
		return t, nil
	}
	digits := strings.Replace(zone[1:], ":", "", 1)
	hours, _ := strconv.Atoi(digits[:2])
	minutes, _ := strconv.Atoi(digits[2:])
	if hours > 23 || minutes > 59 {
		return time.Time{}, invalid
	}
	offset := time.Duration(hours)*time.Hour + time.Duration(minutes)*time.Minute
	if zone[0] == '+' {
		offset = -offset
	}
	return t.Add(offset), nil
}

// UnmarshalJSON implements json.Unmarshaler.
func (d *dateTimeText) UnmarshalJSON(raw []byte) (err error) {
	var text string
	if err = json.Unmarshal(raw, &text); err != nil {
		return err
	}
	d.Time, err = parseDateTime(text)
	return err
}

// Schema implements huma.SchemaProvider. No format: Huma would refuse a date alone, which Python takes.
func (dateTimeText) Schema(huma.Registry) *huma.Schema {
	return &huma.Schema{Type: huma.TypeString, Nullable: true}
}

func (d *dateTimeText) time() *time.Time {
	if d == nil {
		return nil
	}
	return &d.Time
}

// itemName is a line's name: 1 to 120 characters once stripped.
type itemName string

// Resolve implements huma.ResolverWithPath.
func (n *itemName) Resolve(_ huma.Context, path *huma.PathBuffer) []error {
	return stripped((*string)(n), 120, path)
}

const maxItems = 100

// ItemIn is a line of a receipt as sent. Positive = cost, 0 = free, negative = discount or deposit refund; only the
// receipt's total must be above 0.
type ItemIn struct {
	Name       itemName          `json:"name"`
	Amount     float64           `json:"amount"`
	CategoryID string            `json:"category_id"`
	PersonID   *string           `json:"person_id,omitempty" nullable:"true"`
	TagIDs     nonNull[[]string] `json:"tag_ids,omitempty"`
}

// itemsIn is the items of a body. Names are stripped and checked here: Huma finds no resolver inside a custom schema.
type itemsIn []ItemIn

func (items itemsIn) of() []bookings.Item {
	out := make([]bookings.Item, len(items))
	for i, item := range items {
		out[i] = bookings.Item{
			Name: string(item.Name), Amount: item.Amount, CategoryID: item.CategoryID, PersonID: item.PersonID,
			TagIDs: item.TagIDs.V,
		}
	}
	return out
}

func zeroAmount(amount *float64) []error {
	if amount != nil && *amount == 0 {
		return []error{&huma.ErrorDetail{Location: "body.amount", Message: "Amount must not be zero"}}
	}
	return nil
}

// TransactionCreate is a new booking.
type TransactionCreate struct {
	Amount        *float64      `json:"amount,omitempty" nullable:"true"`
	Description   *string       `json:"description,omitempty" nullable:"true"`
	Date          *dateTimeText `json:"date,omitempty"`
	MemberID      *string       `json:"member_id,omitempty" nullable:"true"`
	SplitID       *string       `json:"split_id,omitempty" nullable:"true"`
	AssetID       *string       `json:"asset_id,omitempty" nullable:"true"`
	AssetPurchase nonNull[bool] `json:"asset_purchase,omitempty"`
	Reference     *string       `json:"reference,omitempty" nullable:"true" maxLength:"200"`
	AccountID     string        `json:"account_id"`
	// The person's own pending uploads (e.g. the receipt just read) to keep with the booking
	AttachmentIDs nonNull[[]string] `json:"attachment_ids,omitempty"`
	// Required for a plain booking; with items, both come from the items
	CategoryID *string  `json:"category_id,omitempty" nullable:"true"`
	Items      *itemsIn `json:"items,omitempty" nullable:"true" maxItems:"100"`
	// Money back in an expense category (a refund); ignored for income and transfers
	Refund nonNull[bool] `json:"refund,omitempty"`
}

// Resolve implements huma.Resolver: the model's validators.
func (t *TransactionCreate) Resolve(huma.Context) []error {
	found := zeroAmount(t.Amount)
	if t.Items == nil && (t.Amount == nil || t.CategoryID == nil) {
		found = append(found, &huma.ErrorDetail{
			Location: "body", Message: "amount and category_id are required without items",
		})
	}
	return found
}

func (t TransactionCreate) in() bookings.In {
	in := bookings.In{
		AccountID: t.AccountID, CategoryID: t.CategoryID, Amount: t.Amount, Description: t.Description,
		Date: t.Date.time(), MemberID: t.MemberID, SplitID: t.SplitID, AssetID: t.AssetID,
		AssetPurchase: t.AssetPurchase.V, Reference: t.Reference, AttachmentIDs: t.AttachmentIDs.V, Refund: t.Refund.V,
	}
	if t.Items != nil {
		items := t.Items.of()
		in.Items = &items
	}
	return in
}

// sent is a field of a change: Set when it was sent, and then Value is nil for null.
type sent[T any] struct {
	Set   bool
	Value *T
}

// UnmarshalJSON implements json.Unmarshaler.
func (s *sent[T]) UnmarshalJSON(raw []byte) error {
	s.Set = true
	return json.Unmarshal(raw, &s.Value)
}

// Schema implements huma.SchemaProvider: T's, or null.
func (sent[T]) Schema(r huma.Registry) *huma.Schema {
	var zero T
	switch any(zero).(type) {
	case dateTimeText:
		return dateTimeText{}.Schema(r)
	case itemsIn:
		items := r.Schema(reflect.TypeFor[ItemIn](), true, "")
		limit := maxItems
		return &huma.Schema{Type: huma.TypeArray, Items: items, Nullable: true, MaxItems: &limit}
	case bool:
		return &huma.Schema{Type: huma.TypeBoolean, Nullable: true}
	case float64:
		return &huma.Schema{Type: huma.TypeNumber, Nullable: true}
	}
	return &huma.Schema{Type: huma.TypeString, Nullable: true}
}

func field[T any](s sent[T]) bookings.Field[T] { return bookings.Field[T]{Set: s.Set, Value: s.Value} }

// TransactionUpdate changes what is sent.
type TransactionUpdate struct {
	// Reconciliation flags; can change on any booking
	ReceiptExpected    sent[bool]         `json:"receipt_expected,omitempty"`
	DifferenceAccepted sent[bool]         `json:"difference_accepted,omitempty"`
	Amount             sent[float64]      `json:"amount,omitempty"`
	Description        sent[string]       `json:"description,omitempty"`
	Date               sent[dateTimeText] `json:"date,omitempty"`
	CategoryID         sent[string]       `json:"category_id,omitempty"`
	// Send null to remove the tag
	MemberID sent[string] `json:"member_id,omitempty"`
	// Send null to stop sharing / unlink
	SplitID       sent[string] `json:"split_id,omitempty"`
	AssetID       sent[string] `json:"asset_id,omitempty"`
	AssetPurchase sent[bool]   `json:"asset_purchase,omitempty"`
	// Replaces the items; [] turns a receipt back into a plain booking (then amount and category_id are needed)
	Items sent[itemsIn] `json:"items,omitempty"`
	// Money back in an expense category; unset keeps what the booking is
	Refund sent[bool] `json:"refund,omitempty"`
	// More of the person's pending uploads to keep with the booking
	AttachmentIDs nonNull[*[]string] `json:"attachment_ids,omitempty"`
}

// Resolve implements huma.Resolver: the amount, and the items' names, which are stripped here.
func (t *TransactionUpdate) Resolve(huma.Context) []error {
	found := zeroAmount(t.Amount.Value)
	if t.Items.Value != nil {
		for i := range *t.Items.Value {
			name := &(*t.Items.Value)[i].Name
			*name = itemName(strip(string(*name)))
			if n := utf8.RuneCountInString(string(*name)); n < 1 || n > 120 {
				found = append(found, &huma.ErrorDetail{
					Location: "body.items[" + strconv.Itoa(i) + "].name", Message: "1 to 120 characters",
				})
			}
		}
	}
	return found
}

func (t TransactionUpdate) change() bookings.Change {
	c := bookings.Change{
		ReceiptExpected: field(t.ReceiptExpected), DifferenceAccepted: field(t.DifferenceAccepted),
		Amount: field(t.Amount), Description: field(t.Description), CategoryID: field(t.CategoryID),
		MemberID: field(t.MemberID), SplitID: field(t.SplitID), AssetID: field(t.AssetID),
		AssetPurchase: field(t.AssetPurchase), Refund: field(t.Refund),
		Date:          bookings.Field[time.Time]{Set: t.Date.Set, Value: t.Date.Value.time()},
		AttachmentIDs: bookings.Field[[]string]{Set: t.AttachmentIDs.V != nil, Value: t.AttachmentIDs.V},
	}
	c.Items.Set = t.Items.Set
	if t.Items.Value != nil {
		items := t.Items.Value.of()
		c.Items.Value = &items
	}
	return c
}
