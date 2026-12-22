// Package people is hub_people.py: the app's people come from the family hub.
//
// Everyone the hub lets use this app gets a row here, linked by hub_id; name, role, language and theme follow the hub. A
// row the hub no longer lists is hidden (is_active 0) with all its data, until the person comes back or a parent deletes
// the data here. Rows from before the hub are linked by name the first time.
//
// The refresh state is a Refresher's, not the package's: each test gets its own.
package people

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/mattn/go-sqlite3"

	"github.com/frankandreas/family-hub/go/hub"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pyjson"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
)

const (
	RefreshSeconds = 60
	// BackoffSeconds: after the hub failed to answer, the next try waits this long (requests go on with the people
	// kept here).
	BackoffSeconds = 10
)

const (
	roleParent = "PARENT"
	roleChild  = "CHILD"
)

// Refresher takes the people from the hub: at most every RefreshSeconds unless forced, one refresh at a time.
type Refresher struct {
	DB  *sql.DB
	Hub *hub.Client
	// IntervalNow is the clock of the refresh interval (nil: time.Now, which reads the monotonic clock).
	IntervalNow func() time.Time

	// mu guards the fields below
	mu      sync.Mutex
	last    time.Time     // when the last refresh finished; zero: not yet
	running chan struct{} // closed when the running refresh has ended; nil: none runs
}

func (r *Refresher) now() time.Time {
	if r.IntervalNow != nil {
		return r.IntervalNow()
	}
	return time.Now()
}

// Forget makes the next chance refresh (tests).
func (r *Refresher) Forget() {
	r.mu.Lock()
	r.last = time.Time{}
	r.mu.Unlock()
}

// Refresh takes this app's people from the hub. Asked with the login of the person using the app; when the hub answers
// no one (that person has no access), nothing changes. Other requests meanwhile go on with the people kept here instead
// of waiting for a slow hub. ran says whether it went to the hub (false: skipped). Never call it inside a transaction.
func (r *Refresher) Refresh(ctx context.Context, login hub.Login, force bool) (ran bool, err error) {
	r.mu.Lock()
	if r.running != nil || !force && !r.last.IsZero() && r.now().Sub(r.last) < RefreshSeconds*time.Second {
		r.mu.Unlock()
		return false, nil
	}
	done := make(chan struct{})
	r.running = done
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.running = nil
		r.mu.Unlock()
		close(done)
	}()

	people, err := r.Hub.FetchPeople(login)
	if err != nil {
		if errors.Is(err, hub.ErrUnavailable) {
			r.finished(r.now().Add(-(RefreshSeconds - BackoffSeconds) * time.Second))
		}
		return true, err
	}
	if len(people) == 0 {
		return true, nil
	}
	// The request that started it may hang up meanwhile: the write still ends
	ctx = context.WithoutCancel(ctx)
	err = r.apply(ctx, people)
	var sqliteErr sqlite3.Error
	if errors.As(err, &sqliteErr) && sqliteErr.Code == sqlite3.ErrConstraint {
		// Another process got there first: start from what it wrote
		err = r.apply(ctx, people)
	}
	if err != nil {
		return true, err
	}
	r.finished(r.now())
	return true, nil
}

func (r *Refresher) finished(at time.Time) {
	r.mu.Lock()
	r.last = at
	r.mu.Unlock()
}

// WaitForRunning waits until a refresh another request is running has finished, at most max. Only for a person the app
// doesn't know yet: their first requests often come together, and the one that didn't refresh would answer "no access" a
// moment before the other one adds them. Everyone else goes on without waiting.
func (r *Refresher) WaitForRunning(ctx context.Context, max time.Duration) {
	r.mu.Lock()
	running := r.running
	r.mu.Unlock()
	if running == nil {
		return
	}
	timer := time.NewTimer(max)
	defer timer.Stop()
	select {
	case <-running:
	case <-ctx.Done():
	case <-timer.C:
	}
}

func (r *Refresher) apply(ctx context.Context, people []hub.Person) error {
	for _, person := range people {
		if person.Role != roleParent && person.Role != roleChild {
			return fmt.Errorf("people: the hub sent the unknown role %q", person.Role)
		}
	}
	return db.InTx(ctx, r.DB, func(tx *q.Queries) error {
		rows, err := tx.AllUsers(ctx)
		if err != nil {
			return err
		}
		byHub := map[int64]int{} // the row's place in rows
		for i, row := range rows {
			if row.HubID.Valid {
				byHub[row.HubID.Int64] = i
			}
		}
		// Rows from before the hub are linked by name at the switch only (while no row has a hub id yet), and only to a
		// hub person of the same role: later, a new person with an old name would take over that row and its money
		unlinked := map[string]int{}
		if len(byHub) == 0 {
			for i, row := range rows {
				if row.Username.String != "" {
					unlinked[pytext.Casefold(row.Username.String)] = i
				}
			}
		}
		matched := map[int]int{}       // the hub person's id: the row's place
		hubName := map[string]string{} // the listed rows' ids: their names in the hub
		for _, person := range people {
			i, ok := byHub[int64(person.ID)]
			if !ok {
				key := pytext.Casefold(person.Name)
				if candidate, found := unlinked[key]; found && rows[candidate].Role.String == person.Role {
					i, ok = candidate, true
					delete(unlinked, key)
				}
			}
			if ok {
				matched[person.ID] = i
				hubName[rows[i].ID] = person.Name
			}
		}

		// Names are unique here too: before renaming, every row in the way steps aside (names may be swapped in the
		// hub, or a hidden person's name taken by someone new, who then keeps it)
		wanted := map[string]bool{}
		for _, name := range hubName {
			wanted[name] = true
		}
		for _, person := range people {
			if _, ok := matched[person.ID]; !ok {
				wanted[person.Name] = true
			}
		}
		for _, row := range rows {
			name, listed := hubName[row.ID]
			var aside string
			switch {
			case listed && (!row.Username.Valid || row.Username.String != name):
				aside = "~" + row.ID
			case !listed && row.Username.Valid && wanted[row.Username.String]:
				aside = fmt.Sprintf("%s (%s)", row.Username.String, pytext.Cut(row.ID, 4))
			default:
				continue
			}
			if err := tx.SetUsername(ctx, q.SetUsernameParams{Username: text(aside), ID: row.ID}); err != nil {
				return err
			}
		}

		// Changed rows before new ones, as SQLAlchemy writes them
		for _, person := range people {
			i, ok := matched[person.ID]
			if !ok {
				continue
			}
			row := rows[i]
			allowance, private := row.HasAllowance, row.PrivacyEnabled
			if row.Role.String == roleParent && person.Role == roleChild {
				// A parent's money stays theirs: as a child with privacy on, the other parents don't see it
				allowance, private = flag(true), flag(true)
			}
			settings, err := mergeSettings(row.Settings, person.Language, person.Theme)
			if err != nil {
				return err
			}
			err = tx.UpdateUserFromHub(ctx, q.UpdateUserFromHubParams{
				HubID: sql.NullInt64{Int64: int64(person.ID), Valid: true}, Username: text(person.Name),
				Role: text(person.Role), HasAllowance: allowance, PrivacyEnabled: private, Settings: text(settings),
				IsActive: flag(true), ID: row.ID,
			})
			if err != nil {
				return err
			}
		}
		for _, row := range rows {
			if _, listed := hubName[row.ID]; !listed {
				if err := tx.HideUser(ctx, row.ID); err != nil {
					return err
				}
			}
		}
		for _, person := range people {
			if _, ok := matched[person.ID]; ok {
				continue
			}
			settings, err := mergeSettings(sql.NullString{}, person.Language, person.Theme)
			if err != nil {
				return err
			}
			err = tx.InsertUser(ctx, q.InsertUserParams{
				ID: db.NewID(), Username: text(person.Name), HubID: sql.NullInt64{Int64: int64(person.ID), Valid: true},
				// A new child starts dependent: they only read their costs until a parent switches on Jugendlohn
				Role: text(person.Role), HasAllowance: flag(person.Role != roleChild), PrivacyEnabled: flag(false),
				IsActive: flag(true), Settings: text(settings),
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func text(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }
func flag(b bool) sql.NullBool     { return sql.NullBool{Bool: b, Valid: true} }

// object is a JSON object with its members in their order.
type object []pyjson.Pair

func (o object) MarshalJSON() ([]byte, error) {
	out := []byte{'{'}
	for i, member := range o {
		key, err := json.Marshal(member.Key)
		if err != nil {
			return nil, err
		}
		if i > 0 {
			out = append(out, ',')
		}
		out = append(append(append(out, key...), ':'), member.Value...)
	}
	return append(out, '}'), nil
}

// set puts value under key: at the key's place if it is there, else at the end (Python's dict).
func (o object) set(key string, value string) object {
	raw, _ := json.Marshal(value) // a string always has JSON
	for i := range o {
		if o[i].Key == key {
			o[i].Value = raw
			return o
		}
	}
	return append(o, pyjson.Pair{Key: key, Value: raw})
}

// mergeSettings is {**(row.settings or {}), "language": ..., "theme": ...} as the column stores it: every other key
// stays, in its order.
func mergeSettings(old sql.NullString, language, theme string) (string, error) {
	var members object
	if old.Valid && old.String != "null" {
		pairs, ok := pyjson.Members([]byte(old.String))
		if !ok {
			return "", errors.New("people: a row's settings are not a JSON object")
		}
		members = pairs
	}
	return stored.Dumps(members.set("language", language).set("theme", theme))
}
