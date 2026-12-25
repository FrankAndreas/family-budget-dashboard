package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend/internal/api"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/config"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/seed"
)

func TestServeListensOn8000OrTheGivenPort(t *testing.T) {
	cases := []struct {
		args []string
		addr string
	}{
		{nil, ":8000"},
		{[]string{"--port", "8101"}, ":8101"},
		{[]string{"--port=8101"}, ":8101"},
	}
	for _, c := range cases {
		addr, err := serveAddr(c.args)
		if err != nil || addr != c.addr {
			t.Errorf("%v: %q %v, want %q", c.args, addr, err, c.addr)
		}
	}
	for _, bad := range [][]string{{"--port"}, {"--port", "x"}, {"--port", "0"}, {"--port", "70000"}, {"other"}} {
		if addr, err := serveAddr(bad); err == nil {
			t.Errorf("%v: %q, want an error", bad, addr)
		}
	}
}

// environment points the commands at a database of this test's own, in a folder that isn't there yet; every other
// setting is unset.
func environment(t *testing.T) (url string) {
	t.Helper()
	for _, name := range []string{"ATTACHMENTS_DIR", "CORS_ORIGINS", "DEFAULT_LANGUAGE", "INBOUND_SECRET",
		"INFOMANIAK_AI_TOKEN", "INFOMANIAK_AI_PRODUCT_ID", "RECEIPT_AI_MODEL", "RECEIPT_AI_READS_PER_HOUR", "RECEIPT_AI_FAKE",
		"INVENTORY_URL", "INVENTORY_PUBLIC_URL", "HUB_URL", "HUB_PUBLIC_URL", "HUB_APP_KEY"} {
		t.Setenv(name, "")
	}
	url = "sqlite:///" + filepath.Join(t.TempDir(), "new", "budget.db")
	t.Setenv("DATABASE_URL", url)
	return url
}

func opened(t *testing.T, url string) *sql.DB {
	t.Helper()
	conn, err := db.Open(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func TestBackupAndRestoreUseTheDatabaseOfDatabaseURL(t *testing.T) {
	url := environment(t)
	conn := opened(t, url)
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := backup([]string{"-"}, &out); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(out.Bytes(), []byte("SQLite format 3\x00")) {
		t.Error("not an SQLite file")
	}
	if _, err := conn.Exec("DROP TABLE budgets"); err != nil {
		t.Fatal(err)
	}
	if err := restore([]string{"-"}, &out); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := conn.QueryRow("SELECT count(*) FROM budgets").Scan(&rows); err != nil {
		t.Errorf("after the restore: %v", err)
	}
	for _, bad := range [][]string{nil, {"a", "b"}} {
		if err := backup(bad, &out); err == nil {
			t.Errorf("backup %v: no error", bad)
		}
		if err := restore(bad, &out); err == nil {
			t.Errorf("restore %v: no error", bad)
		}
	}
}

// The container has no tzdata of its own to rely on: time/tzdata is linked in (main.go), so the family's zone loads
// even where ZONEINFO points nowhere.
func TestTimeZoneIsBuiltIn(t *testing.T) {
	t.Setenv("ZONEINFO", t.TempDir())
	if _, err := time.LoadLocation("Europe/Zurich"); err != nil {
		t.Fatal(err)
	}
}

// Building the app does nothing yet; starting it brings the database up.
func TestImportingTheAppTouchesNoDatabase(t *testing.T) {
	url := environment(t)
	settings, err := config.FromEnv(os.LookupEnv)
	if err != nil {
		t.Fatal(err)
	}
	api.New(api.Deps{Settings: settings})
	if _, err := os.Stat(filepath.Dir(strings.TrimPrefix(url, "sqlite:///"))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the database's folder: %v, want it not to exist", err)
	}
}

// wantUntouched: the start never reached the database.
func wantUntouched(t *testing.T, url string) {
	t.Helper()
	if _, err := os.Stat(strings.TrimPrefix(url, "sqlite:///")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the start made the database: %v", err)
	}
}

func TestATakenPortEndsServeBeforeTheStart(t *testing.T) {
	url := environment(t)
	captureLog(t)
	taken, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	ended := make(chan error, 1)
	go func() {
		ended <- serve(t.Context(), []string{"--port", strconv.Itoa(taken.Addr().(*net.TCPAddr).Port)})
	}()
	if err := within(t, "serve", ended); !errors.Is(err, syscall.EADDRINUSE) {
		t.Errorf("serve: %v, want the port in use", err)
	}
	wantUntouched(t, url)
}

func TestAWrongSettingEndsServeBeforeTheStart(t *testing.T) {
	url := environment(t)
	t.Setenv("DATABASE_URL", "postgresql://host/db")
	ended := make(chan error, 1)
	go func() { ended <- serve(t.Context(), []string{"--port", freePort(t)}) }()
	if err := within(t, "serve", ended); err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Errorf("serve: %v, want an error naming DATABASE_URL", err)
	}
	wantUntouched(t, url)
}

// A database of another version is refused at the start, by name; and nothing is written to it.
func TestADatabaseOfAnotherVersionEndsServe(t *testing.T) {
	url := environment(t)
	captureLog(t)
	conn := opened(t, url)
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec("UPDATE alembic_version SET version_num = '0023'"); err != nil {
		t.Fatal(err)
	}
	path := strings.TrimPrefix(url, "sqlite:///")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- serve(t.Context(), []string{"--port", freePort(t)}) }()
	if err := within(t, "serve", ended); err == nil || !strings.Contains(err.Error(), "0023") {
		t.Errorf("serve: %v, want an error naming 0023", err)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, before) {
		t.Errorf("the refused database changed (%v)", err)
	}
}

// freePort is a port that was free a moment ago.
func freePort(t *testing.T) string {
	t.Helper()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer free.Close()
	return strconv.Itoa(free.Addr().(*net.TCPAddr).Port)
}

// started is `family-budget serve` as the environment says, once it answers at base. stop is the stop signal; ended is
// what serve returned.
func started(t *testing.T) (base string, client *http.Client, stop func(), ended <-chan error) {
	t.Helper()
	port := freePort(t)
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	done := make(chan error, 1)
	go func() { done <- serve(ctx, []string{"--port", port}) }()
	// Each request on a connection of its own: one opened ahead and never used would hold the stop
	client = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	base = "http://127.0.0.1:" + port
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		answer, err := client.Get(base + "/health")
		if err == nil {
			answer.Body.Close()
			return base, client, stop, done
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
}

// startedAndStopped is one start of `serve` and its stop; it answers /health in between.
func startedAndStopped(t *testing.T) {
	t.Helper()
	base, client, stop, ended := started(t)
	answer, err := client.Get(base + "/health")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(answer.Body)
	answer.Body.Close()
	if answer.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != `{"status":"ok","db":"connected"}` {
		t.Errorf("health: %s %s", answer.Status, body)
	}
	stop()
	if err := within(t, "the end", ended); err != nil {
		t.Error(err)
	}
}

func TestStartCreatesTheSchema(t *testing.T) {
	url := environment(t)
	logged := captureLog(t)
	for range 2 { // a second start changes nothing
		startedAndStopped(t)
	}
	var version string
	if err := opened(t, url).QueryRow("SELECT version_num FROM alembic_version").Scan(&version); err != nil || version != db.Head {
		t.Errorf("version %q, %v; want %s", version, err, db.Head)
	}
	if want := "Family hub: http://localhost:8086 (logins at http://localhost:8086, app key budget)"; !strings.Contains(logged.String(), want) {
		t.Errorf("logged %q, want %q", logged, want)
	}
}

// tests/test_startup_log.py::test_receipt_mails_configured_is_logged
func TestReceiptMailsConfiguredIsLogged(t *testing.T) {
	environment(t)
	t.Setenv("INBOUND_SECRET", "test-secret")
	logged := captureLog(t)
	startedAndStopped(t)
	if !strings.Contains(logged.String(), "Receipt mails: configured") || strings.Contains(logged.String(), "test-secret") {
		t.Errorf("logged %q", logged)
	}
}

// tests/test_startup_log.py::test_receipt_mails_off_is_logged
func TestReceiptMailsOffIsLogged(t *testing.T) {
	environment(t)
	logged := captureLog(t)
	startedAndStopped(t)
	if !strings.Contains(logged.String(), "Receipt mails: not configured (INBOUND_SECRET empty)") {
		t.Errorf("logged %q", logged)
	}
}

// captureLog collects what is logged through the default logger until the test ends.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	return &out
}

// within is what comes through the channel; the test ends when nothing does.
func within[T any](t *testing.T, what string, c <-chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: nothing after 5 seconds", what)
		panic("unreachable")
	}
}

// blocked is a step that tells when it is reached and then waits to be released, at the latest when the test ends.
type blocked struct{ entered, release chan struct{} }

func newBlocked(t *testing.T) (b blocked, release func()) {
	b = blocked{make(chan struct{}), make(chan struct{})}
	release = sync.OnceFunc(func() { close(b.release) })
	t.Cleanup(release)
	return b, release
}

func (b blocked) wait() {
	close(b.entered)
	<-b.release
}

// running is the app with this handler, serving on an address of its own. stop is the stop signal; ended is what serve
// returned.
func running(t *testing.T, conn *sql.DB, handler http.Handler, grace time.Duration) (addr string, stop func(), ended <-chan error) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	a := &app{conn: conn, handler: handler}
	go func() { done <- a.serve(ctx, listener, grace) }()
	return listener.Addr().String(), cancel, done
}

// wantStopping: the app takes no more connections, but hasn't ended, and its database is still open.
func wantStopping(t *testing.T, conn *sql.DB, addr string, ended <-chan error) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			break
		}
		conn.Close()
		if time.Now().After(deadline) {
			t.Fatal("still takes connections")
		}
	}
	select {
	case err := <-ended:
		t.Fatalf("ended before its work did: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if err := conn.Ping(); err != nil {
		t.Errorf("the database: %v", err)
	}
}

func wantEnded(t *testing.T, conn *sql.DB, ended <-chan error) {
	t.Helper()
	if err := within(t, "the end", ended); err != nil {
		t.Error(err)
	}
	if conn.Ping() == nil {
		t.Error("the database is still open")
	}
}

// A request that is running gets its answer when the app is told to stop, and the database closes after it.
func TestARunningRequestGetsItsAnswerWhenTheAppStops(t *testing.T) {
	conn := opened(t, environment(t))
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	budget := api.New(api.Deps{DB: conn})
	request, release := newBlocked(t)
	addr, stop, ended := running(t, conn, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		request.wait()
		budget.ServeHTTP(rw, r)
	}), 5*time.Second)
	req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/health", nil)
	if err != nil {
		t.Fatal(err)
	}
	answer := make(chan string, 1)
	go func() {
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			answer <- err.Error()
			return
		}
		defer r.Body.Close()
		body, err := io.ReadAll(r.Body)
		if err != nil {
			answer <- err.Error()
			return
		}
		answer <- r.Status + " " + string(body)
	}()
	within(t, "the request", request.entered)
	stop()
	wantStopping(t, conn, addr, ended)
	release()
	if got := within(t, "the answer", answer); !strings.HasPrefix(got, "200 OK") || !strings.Contains(got, `"ok"`) {
		t.Errorf("answered %s", got)
	}
	wantEnded(t, conn, ended)
}

// What never ends is cut off when the grace is over: the stop waits for it, but not longer.
func TestWhatNeverEndsDoesNotHoldTheStop(t *testing.T) {
	conn := opened(t, environment(t))
	logged := captureLog(t)
	entered, cutOff := make(chan struct{}), make(chan struct{})
	addr, stop, ended := running(t, conn, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
		close(cutOff)
	}), 100*time.Millisecond)
	go func() {
		if r, err := http.Get("http://" + addr); err == nil {
			r.Body.Close()
		}
	}()
	within(t, "the request", entered)
	stop()
	wantEnded(t, conn, ended)
	within(t, "the request's end", cutOff)
	if !strings.Contains(logged.String(), "Requests") {
		t.Errorf("logged %q, want a line about the requests", logged)
	}
}

// Poppler's tools are ended only once the requests have had their time: a PDF being read still gets its answer.
func TestWhatStillRunsIsStoppedAfterTheRequests(t *testing.T) {
	conn := opened(t, environment(t))
	request, release := newBlocked(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	a := &app{
		conn: conn, stop: func() { close(stopped) },
		handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) { request.wait() }),
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ended := make(chan error, 1)
	go func() { ended <- a.serve(ctx, listener, 5*time.Second) }()
	go func() {
		if r, err := http.Get("http://" + listener.Addr().String()); err == nil {
			r.Body.Close()
		}
	}()
	within(t, "the request", request.entered)
	cancel()
	select {
	case <-stopped:
		t.Error("stopped while a request was running")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	wantEnded(t, conn, ended)
	select {
	case <-stopped:
	default:
		t.Error("not stopped")
	}
}

// A stop that used up its time says nothing about work that had ended long before.
func TestWorkThatEndedIsNotWarnedAboutAfterALateStop(t *testing.T) {
	conn := opened(t, environment(t))
	logged := captureLog(t)
	ended := make(chan struct{})
	close(ended)
	// Twenty of them: a choice between two ready cases would hide the warning one time in a million
	background := slices.Repeat([]<-chan struct{}{ended}, 20)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// No time at all: the stop's context is over when the background work is looked at
	a := &app{conn: conn, handler: http.NotFoundHandler(), background: background}
	if err := a.serve(ctx, listener, 0); err != nil {
		t.Error(err)
	}
	if strings.Contains(logged.String(), "beside") {
		t.Errorf("logged %q", logged)
	}
}

// The stop waits for Shutdown to finish, up to 8 seconds in all (Docker kills at 10).
func TestTheStopIsGivenEightSeconds(t *testing.T) {
	if stopWithin != 8*time.Second {
		t.Errorf("stopWithin = %v, want 8s", stopWithin)
	}
}

// As main.py: a new database gets the default categories and the preset import rules, in DEFAULT_LANGUAGE; a later
// start adds nothing.
func TestStartSeedsANewDatabase(t *testing.T) {
	for _, c := range []struct{ lang, groceries, rent string }{{"de", "Lebensmittel", "Miete"}, {"en", "Groceries", "Rent"}} {
		t.Run(c.lang, func(t *testing.T) {
			url := environment(t)
			t.Setenv("DEFAULT_LANGUAGE", c.lang)
			t.Cleanup(func() { i18n.SetDefault("de") })
			captureLog(t)
			for start := range 2 {
				startedAndStopped(t)
				conn := opened(t, url)
				var categories, rules int
				err := conn.QueryRow(`SELECT (SELECT count(*) FROM categories WHERE name IN (?, ?, 'Unsorted')),
					(SELECT count(*) FROM import_rules)`, c.groceries, c.rent).Scan(&categories, &rules)
				if err != nil || categories != 3 || (start == 0) != (rules == len(seed.Presets)) || start == 1 && rules != 0 {
					t.Errorf("start %d: %d categories, %d rules, %v", start, categories, rules, err)
				}
				// Deleted presets stay deleted
				if _, err := conn.Exec("DELETE FROM import_rules"); err != nil {
					t.Fatal(err)
				}
				conn.Close()
			}
		})
	}
}

// As main.py: the sweeps of the receipt files and of the inbox run at the start, and a reading cut off by a stop is
// taken up again.
func TestStartSweepsTheAttachments(t *testing.T) {
	url := environment(t)
	captureLog(t)
	startedAndStopped(t)
	conn := opened(t, url)
	// As a database that was there before the files
	if _, err := conn.Exec("PRAGMA user_version = 0"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO attachments (id, filename, content_type, size, sha256, created_at) VALUES
		('old', 'x', 'image/png', 1, 'x', '2020-01-01 00:00:00.000000')`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO inbox_photos (id, taken_at, size, sha256, read_state) VALUES
		('waiting', '2020-01-01 00:00:00.000000', 1, 'x', 'reading')`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO inbox_mails (id, from_addr, subject, received_at, message_id,
		attachment_names, size, sha256) VALUES
		('stale', 'mum@example.ch', 's', '2020-01-01 00:00:00.000000', '<1@example.ch>', '[]', 1, 'y')`); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	folder := filepath.Join(filepath.Dir(strings.TrimPrefix(url, "sqlite:///")), "attachments")
	if err := os.MkdirAll(filepath.Join(folder, "inbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	long := time.Now().Add(-48 * time.Hour)
	for _, name := range []string{"old", "orphan", "inbox/waiting", "inbox/stale", "inbox/orphan"} {
		path := filepath.Join(folder, name)
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, long, long); err != nil {
			t.Fatal(err)
		}
	}
	startedAndStopped(t)
	var rows int
	if err := opened(t, url).QueryRow("SELECT count(*) FROM attachments").Scan(&rows); err != nil || rows != 0 {
		t.Error(rows, err)
	}
	var state string
	err := opened(t, url).QueryRow("SELECT read_state FROM inbox_photos").Scan(&state)
	if err != nil || state != "waiting" {
		t.Error(state, err)
	}
	for name, gone := range map[string]bool{
		"old": true, "orphan": true, "inbox/waiting": false, "inbox/stale": true, "inbox/orphan": true,
	} {
		if _, err := os.Stat(filepath.Join(folder, name)); os.IsNotExist(err) != gone {
			t.Error(name, err)
		}
	}
}

// A new, empty database beside receipts (DATABASE_URL names the wrong file) knows none of them: they stay, at this start
// and at every later one. What was left since the database was made is swept as ever.
func TestANewDatabaseKeepsTheReceiptsItFinds(t *testing.T) {
	url := environment(t)
	logged := captureLog(t)
	folder := filepath.Join(filepath.Dir(strings.TrimPrefix(url, "sqlite:///")), "attachments")
	if err := os.MkdirAll(filepath.Join(folder, "inbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	put := func(name string, age time.Duration) {
		t.Helper()
		path, at := filepath.Join(folder, name), time.Now().Add(-age)
		if err := errors.Join(os.WriteFile(path, []byte("x"), 0o644), os.Chtimes(path, at, at)); err != nil {
			t.Fatal(err)
		}
	}
	wantThere := func(when, name string, there bool) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(folder, name)); (err == nil) != there {
			t.Errorf("%s: %s: %v", when, name, err)
		}
	}
	receipts := []string{"receipt", "inbox/mail"}
	for _, name := range receipts {
		put(name, 48*time.Hour)
	}
	for _, when := range []string{"first start", "second start"} {
		startedAndStopped(t)
		for _, name := range receipts {
			wantThere(when, name, true)
		}
	}
	if !strings.Contains(logged.String(), "older than the database") {
		t.Errorf("logged %q", logged)
	}
	// The database is a day old: what an upload left since then goes
	conn := opened(t, url)
	if _, err := conn.Exec(fmt.Sprintf("PRAGMA user_version = %d", time.Now().Add(-24*time.Hour).Unix())); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	left := []string{"left", "inbox/left"}
	for _, name := range left {
		put(name, 2*time.Hour)
	}
	startedAndStopped(t)
	for _, name := range receipts {
		wantThere("a day later", name, true)
	}
	for _, name := range left {
		wantThere("a day later", name, false)
	}
}

// The sweep runs again and again until serve ends, and serve waits for a run before it closes the database.
func TestTheSweepRunsUntilTheStop(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	runs, running, release := make(chan struct{}, 100), make(chan struct{}), make(chan struct{})
	count := 0
	done := every(ctx, time.Millisecond, func(context.Context) {
		count++
		if count == 3 {
			close(running)
			<-release
		}
		select {
		case runs <- struct{}{}:
		default:
		}
	})
	within(t, "the first run", runs)
	within(t, "the third run", running)
	stop()
	select {
	case <-done:
		t.Error("ended during a run")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	within(t, "the end", done)
}

func TestTheStopWaitsForTheSweep(t *testing.T) {
	conn := opened(t, environment(t))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	swept := make(chan struct{})
	a := &app{conn: conn, handler: http.NotFoundHandler(), background: []<-chan struct{}{swept}}
	ended := make(chan error, 1)
	go func() { ended <- a.serve(ctx, listener, 5*time.Second) }()
	stop()
	select {
	case <-ended:
		t.Fatal("closed during a sweep")
	case <-time.After(50 * time.Millisecond):
	}
	if err := conn.Ping(); err != nil {
		t.Error(err)
	}
	close(swept)
	if err := within(t, "the end", ended); err != nil {
		t.Error(err)
	}
}

// A request that uses up the stop's time is named as that, and the reader, long ended, is not said to be running still.
func TestTheStopNamesOnlyWhatStillRuns(t *testing.T) {
	environment(t)
	t.Setenv("INBOUND_SECRET", "s")
	logged := captureLog(t)
	base, client, stop, ended := started(t)
	// A mail whose body never ends
	body, sending := io.Pipe()
	t.Cleanup(func() { sending.Close() })
	request, err := http.NewRequest(http.MethodPost, base+"/api/v1/inbound", body)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-Inbound-Secret", "s")
	go func() {
		if answer, err := client.Do(request); err == nil {
			answer.Body.Close()
		}
	}()
	// Returns once the body is being read
	if _, err := sending.Write([]byte("From: ")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	stop()
	select {
	case err := <-ended:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(stopWithin + 5*time.Second):
		t.Fatal("not stopped")
	}
	if got := logged.String(); !strings.Contains(got, "Requests were still running") ||
		strings.Contains(got, "Work beside the requests") {
		t.Errorf("logged %q", got)
	}
}
