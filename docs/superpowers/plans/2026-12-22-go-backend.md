# Budget backend in Go — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development to implement this plan
> task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A drop-in Go backend in `backend-go/` that serves the budget's 118 routes exactly as the Python one does, on the
same database, receipt files and environment, so the NAS can switch either way by the image name.

**Architecture:** `backend-go/` sits next to the untouched Python backend: Huma on `net/http`, sqlc over SQLite with one
connection. Rules live in plain packages; only `internal/api` and `internal/auth` know HTTP. PDFs are read by Poppler's
tools in short processes, pictures by the shared module (libvips), logins through its hub client.

**Tech Stack:** Go and library versions exactly as `~/work/meal-planer/backend/go.mod` (Huma v2.41.0, go-sqlite3 v1.14.55,
`github.com/frankandreas/family-hub/go` v0.3.0, `golang.org/x/net`, `golang.org/x/text`), sqlc v2, `log/slog`, `time/tzdata`.

**Spec:** `docs/superpowers/specs/2026-12-22-go-backend-design.md`

## Global Constraints

- **Python is the reference.** `backend/`, `tests/`, `tools/`, `frontend/` and `e2e/tests/` aren't changed by any task. Where
  this plan and the Python code disagree, Python wins, except for the spec's "Deliberate differences". A new difference
  goes into the task's report, never silently into the code.
- **No new features, no schema change.** Alembic head is `0024`; any other version is refused by name.
- **Names:** module `github.com/frankandreas/family-budget-dashboard/backend-go`, binary `family-budget`, image
  `ghcr.io/frankandreas/family-budget-dashboard/backend-go`.
- **Places:** "Meals" is `~/work/meal-planer/backend/`, "Hub" is `~/work/family-hub/backend/`. "Trial tools" are
  `git -C ~/work/meal-planer show f906575:scripts/<f>` (`test-parity.sh`, `contract-check.sh`, `contract_session.py`,
  `measure-memory.sh`) and `git -C ~/work/family-hub show 1d411b4:scripts/dump-schema.sh`.
- **Refusals:** `{"detail": "<text in the person's language>"}`, and `{"detail": …, "code": …}` for `messages.CodedError`. A 422
  never repeats what was sent.
- **Guard order,** before the body is read: `Cf-Connecting-Ip` present or no token → 401 `not_logged_in` with
  `WWW-Authenticate: Bearer`; cookie login changing without `X-Requested-With: budget` → 403 `csrf`; hub down → 503
  `hub_unavailable`; no access → 403 `no_access`; dependent child outside `GET /api/v1/me`, `GET /api/v1/my-costs` → 403
  `read_only_child`; then the route's own rule (parents only, account access).
- **One database connection.** Checks and writes of one change run in one `db.InTx`, using only its `tx`. No AI, hub or
  inventory call, picture, PDF or file work inside it.
- **Files and rows:** a new receipt file is written first, then its row; if the row fails, the file is removed. A file to be
  deleted goes after the commit.
- **Stored values byte-identical to Python's:** cents as integers, times `YYYY-MM-DD HH:MM:SS.ffffff` (naive UTC), dates
  `YYYY-MM-DD`, booleans 0/1, enum names, lower-case UUID4, JSON as `json.dumps` writes it (`4.0` stays `4.0`).
- **All rounding and float sums go through `internal/money`.** Products inside sums are written `float64(a*b)`.
- **Writes finish when the client hangs up** (detached context).
- **Limits:** receipts and mails 10 MiB; imports 1 MiB and 1000 rows; AI pictures 1600 px at q85; thumbnails 160 px at q80; at
  most 178,956,970 pixels; 5 PDF pages; AI timeout 60 s, 200 texts, 100 items, `RECEIPT_AI_READS_PER_HOUR` (default 30).
- **Porting a test file** means every test, same assertions, `test_foo_bar` → `TestFooBar`. A test that needs a route of a later
  task goes into `backend-go/pending-tests.txt` (`file::test — task N`); task N ports it and removes the line. A test that
  can't apply to Go goes into `backend-go/parity-exceptions.txt` with its reason. Skipping silently is a defect.
- **Tables made by Python** come from `scripts/python-values.py` (run with the repo's `venv/bin/python`), committed as JSON in
  the package's `testdata/`.
- **Tooling:** `GO_DIR=backend-go scripts/go-dev.sh <cmd>`; nothing is installed on the host. Check `df -h /home` before building
  images, stop under 3 GB. Never `docker prune`; never touch containers this work didn't start.
- **Invented data only.** Never read `data/`, `backend/data`, a real database, keys, `.env` or `.deploy.env`.
- **Every task ends with** gofmt, `go vet ./...`, `go test -race ./...` and `sqlc generate` without a diff, then a commit staged
  by path (`git add <files>`, never `-A`/`-a`) with the session's trailers, then a review by `migration-reviewer`. Its
  Critical and Important findings are fixed before the next task.

## Review Focus

1. **The same bank file is imported twice at the same moment** (a double tap): every line is booked once, and the second answer
   reports duplicates, not an error. → Task 11 (`TestSameFileTwiceAtOnce`).
2. **A PDF that is broken, locked with a password, has a gigantic page or never finishes:** it is refused as `file_type_unsupported`
   within 30 seconds, and others can book meanwhile. → Task 9 (`TestHostilePDFs`, `TestBookingWhileAPDFIsRead`).
3. **A booking late in the evening on a month's last day:** `2026-10-31T23:30:00Z` counts for November, `2026-10-31T22:30:00Z` for
   October, in reports, budgets and the month check. → Tasks 6 and 8 (`TestMonthEndInSwitzerland`).
4. **The disk is full while a receipt is scanned:** the phone gets an error, and no entry without a picture is left. → Task 10
   (`TestPhotoThatCannotBeStoredLeavesNothing`).
5. **The phone loses its connection while saving a booking:** it is saved completely with items and receipt, or not at all. → Task 6
   (`TestBookingSurvivesAHangUp`).

## Files

Paths are in `backend-go/` unless they start with `scripts/`, `.github/` or `e2e/`, which are in the repo's root.

| Where | What (Python module) |
|---|---|
| `cmd/family-budget` | `serve`, `healthcheck`, `backup <path\|->`, `restore <path\|->` |
| `internal/{config,db,apierr,pytext,memtrim}` | from Meals, adapted |
| `internal/money`, `internal/finance`, `internal/swisstime` | `money`, `finance`; Swiss days and months from `reports` |
| `internal/messages`, `internal/i18n` | `messages`, `i18n` |
| `internal/auth`, `internal/people`, `internal/privacy` | `auth`, `hub_people`, `privacy` |
| `internal/seed`, `internal/ownership` | `seed`, `rule_presets`, `ownership` |
| `internal/attachments`, `internal/articlerules` | `attachments`, `article_rules` |
| `internal/bookings`, `internal/reconcile`, `internal/monthcheck` | `bookings`, `items`, `crud`'s bookings, `reconcile`, `month_check` |
| `internal/assets`, `internal/plannedcosts`, `internal/common`, `internal/childcosts` | same names, `common_budget` |
| `internal/reports`, `internal/wishes`, `internal/export`, `internal/inventory` | same names, `inventory_client`, `inventory_view` |
| `internal/receiptfiles`, `internal/pdf`, `internal/ai`, `internal/ask` | `receipt_files`, `receipt_ai`, `spending_ask` |
| `internal/mail`, `internal/inbox`, `internal/scans` | mail reading from Meals; `inbox`, `emails`, `scans` |
| `internal/bankcsv`, `internal/importrules`, `internal/importer`, `internal/migros` | `bank_csv`, `ibans`, `import_rules`, `import_api`, `migros_csv`, `migros_import` |
| `internal/api`, `internal/apitest` | routes and JSON types, one file per area; the tests' world |

---

### Task 1: Skeleton, database, commands and CI

**Files:**
- Create: `go.mod`, `sqlc.yaml`, `Dockerfile`, `dev.Dockerfile`, `.dockerignore`, `parity-exceptions.txt`, `pending-tests.txt`,
  `cmd/family-budget/{main,main_test}.go`, `internal/{config,db,apierr,pytext,memtrim}/*`, `internal/api/{api,health_test}.go`,
  `scripts/{go-dev,dump-schema}.sh`
- Modify: `.github/workflows/{pr-checks,ci-cd}.yml`, `.github/dependabot.yml`

**Interfaces — Produces:**
- `config.FromEnv(getenv func(string) string) (Settings, error)`; `Settings{DatabaseURL, AttachmentsDir, DefaultLanguage,
  InboundSecret, AIToken, AIProductID, AIModel string; CORSOrigins []string; AIReadsPerHour int; AIFake bool;
  InventoryURL, InventoryPublicURL string}`. Python's defaults; `AttachmentsDir` defaults to `attachments` beside the database;
  a bad reads number means 30. A URL that isn't SQLite is an error.
- `db.Open(url) (*sql.DB, error)`, `db.Setup(*sql.DB) error`, `db.InTx(ctx, *sql.DB, func(tx *q.Queries) error) error`,
  `db.Backup`, `db.Restore` with Meals' signatures; `stored.Time`, `stored.Date`, `stored.JSON[T]`, `stored.Dumps`.
- `api.Deps{DB *sql.DB; Settings config.Settings; Now func() time.Time}` (later tasks add fields), `api.New(Deps) http.Handler`.
- `pytext.Strip`, `Casefold`, `Len`, `Cut`, and `pytext.Key(s) string` (= `names.key`).

- [ ] **Step 1:** Copy the packages and tooling from Meals (go-dev.sh with `GO_DIR=backend-go`). Dump the schema at `0024` from
  Alembic with an empty temporary database into `internal/db/{create,schema}_0024.sql`.
- [ ] **Step 2: failing tests.** Port from `test_database.py` the tests on enforced links and calculated balances that need no route;
  Alembic's own go to `parity-exceptions.txt`. Port `test_startup_log.py`. Add:
  - `TestSetupRefusesOtherVersions` (`0023`, `0025`, none on a filled database), `TestFreshSchemaMatchesAlembic`;
  - `TestStoredLikePython`: time `2026-12-20 07:05:03.000400`, JSON `{"a": 4.0, "b": "\u00c4"}`;
  - `TestBackupRestore`, `TestRestoreRefusesWhatIsNoBudget` (text file, damaged file, another app's database, version `0023`);
  - `TestUnknownPathsAndMethods` (404 `{"detail":"Not Found"}`, 405), `TestCORS` (default `http://localhost:3000` and
    `http://127.0.0.1:3000`, no credentials), `TestRootAndHealth` (Python's bodies).
- [ ] **Step 3:** Implement. `serve --port N` (default 8000) waits for `Shutdown`, at most 8 s, and logs Python's two start lines
  (`Receipt mails: …`, `Family hub: …`). `Dockerfile` as Meals' plus `poppler-utils`; user 999:999; `MALLOC_ARENA_MAX=2`,
  `VIPS_BLOCK_UNTRUSTED=1`; `HEALTHCHECK` stays in compose.
- [ ] **Step 4:** Build the image; `docker run --rm <image> pdftotext -v` answers and `family-budget healthcheck` exits 0 in a running
  container, also as user 1031:100.
- [ ] **Step 5:** CI: job "Go backend tests" (gofmt, vet, test -race, sqlc diff); `backend-go` in the image matrix of `build`, `publish` and
  `release-tags`; Dependabot entries `gomod` and `docker` for `/backend-go` with the repo's cooldown.
- [ ] **Step 6:** Commit `feat(go): skeleton, database, commands and CI job`.

### Task 2: Money, dates, texts and languages

**Files:**
- Create: `internal/{money,finance,swisstime,messages,i18n}/*` with tests and `testdata/`, `scripts/python-values.py`

**Interfaces — Produces:**
- `money.Cents(v float64) float64`, `money.Round1(v float64) float64`, `money.ToStored(v float64) int64`,
  `money.FromStored(c int64) float64`, `money.Sum(vs ...float64) float64` (Python's compensated `sum()`),
  `money.Decimal` with `ParseDecimal(s) (Decimal, bool)`, `Add`, `Abs`, `Sign`, `Fixed2() string`, `Float() float64`.
- `finance.MonthlyEquivalent`, `NextDue`, `IsDueSoon`, `SplitAmount(amount float64, shares Shares) Amounts`, `Balances`, `AddYears`,
  `AddMonths`, `AssetPlan`, `AssetStats`: Python's arguments. `finance.Shares` is an ordered list of `{UserID string; Percent int}`,
  since Python's dicts keep their order.
- `swisstime.Day(t time.Time) stored.Date`, `Start(d) time.Time` (UTC), `Today(now time.Time)`, `MonthStart(d, back int)`.
- `i18n.Lang` (`"de"`, `"en"`), `i18n.FromHeader(value string) (Lang, bool)`, `i18n.With(ctx, Lang)`, `i18n.Of(ctx) Lang`,
  `i18n.CategoryName(Lang, Category)`, `i18n.AllNames(Category) []string`.
- `messages.Text(Lang, key string, args messages.Args) string`, `messages.Plural(Lang, key string, n int, args)`,
  `messages.Error(ctx, status int, key string, args) error`, `messages.Coded(ctx, status int, key string) error`.

- [ ] **Step 1:** `python-values.py` writes `testdata/` tables: 300 rounding cases (halves such as `2.675`, `0.125`, `1.005`, negatives, `-0.0`,
  thirds, sums of 1000 amounts), splits (`33/33/34`, `70/30`, `100/0`), asset plans, `casefold` cases (`Straße`, `İ`, `ẞ`), and every message key in
  both languages with sample parameters and counts 0, 1, 2.
- [ ] **Step 2: failing tests.** Port `test_finance.py`, and `test_messages.py`/`test_language.py` as far as no route is needed. Add a table test per
  file of `testdata/`, `TestAllMessagesAsPython` (same keys, none missing or extra) and `TestSwissDays` (`2026-10-31T22:30Z` → 31 Oct,
  `2026-10-31T23:30Z` → 1 Nov, both sides of the clock changes `2026-03-29` and `2026-10-25`).
- [ ] **Step 3:** Implement. A CI job on `ubuntu-24.04-arm` runs `go test ./internal/money ./internal/finance`, because Go calculates `a*b+c`
  differently there.
- [ ] **Step 4:** Commit `feat(go): money, dates, texts and languages as Python has them`.

### Task 3: Logins, people, privacy and users

**Files:**
- Create: `internal/{auth,people,privacy,apitest}/*`, `internal/api/{users,emails}.go`
- Test: `test_hub_login.py`, `test_hub_review_fixes.py`, `test_budget_issues.py`, `test_start_view.py`, `test_shares.py`, `test_person_emails.py`,
  `test_language.py`, `test_messages.py`

**Interfaces — Produces:**
- `auth.User` (the row: `ID`, `Username`, `Role`, `HasAllowance`, `PrivacyEnabled`, `IsActive`, …, `IsParent()`, `IsDependent()`), middlewares
  `auth.LoggedIn(api)` and `auth.Optional(api)`, `auth.From(ctx) *auth.User`. The language of the context is the person's.
- `people.Refresher{…}` with `Refresh(ctx, login hub.Login, force bool) (ran bool, err error)` and `WaitForRunning(ctx, max)`.
- `privacy.Level` (`None`, `View`, `Edit`, `Own`), `privacy.Access(ctx, tx, me, target *auth.User) (Level, error)`,
  `privacy.CheckUser(ctx, tx, me, id, write bool)`, `privacy.CheckAccount(ctx, tx, me, id, write bool)`,
  `privacy.AccessibleAccounts(ctx, tx, me)`, `privacy.CanList(me, target) bool`, `privacy.ActiveParents(ctx, tx)`.
- `apitest.New(t) *World` with `Client(headers)`, `Register(name, role) Person`, `AddMember(name) string`, `Hub`, `Clock`, `DB`, and the helpers of
  `tests/helpers.py` under the same names in Go casing.

- [ ] **Step 1: failing tests.** Port the files. Add:
  - `TestAccessTable`: role × Jugendlohn × privacy × share × removed, against a table made by Python;
  - `TestGuardOrder`: a broken body without a login → 401; a dependent child with a broken body → 403 `read_only_child`; a cookie change
    without the header → 403 `csrf`; Bearer and cookie both sent → Bearer counts and no header is needed;
  - `TestOnlyTheseRoutesAreOpen`: walks all registered routes without a login; only `/`, `/health`, `GET /api/v1/hub`,
    `GET /api/v1/categories` and `POST /api/v1/inbound` don't answer 401.
- [ ] **Step 2:** Implement `_resolve` with every branch, including the forced refresh per person and theme and `X-Hub-Renew`. Routes: `/me`,
  `/me/start-view`, `/me/privacy`, `/users`, `PUT /users/{id}`, `/users/removed`, `/hub`, `/shares`, `/emails`, `/users/{id}/emails`.
  `DELETE /users/{id}` follows in Task 7.
- [ ] **Step 3:** Commit `feat(go): logins, people, privacy and users`.

### Task 4: Categories, tags, accounts and splits

**Files:**
- Create: `internal/{seed,ownership}/*`, `internal/api/{categories,tags,accounts,splits}.go`
- Test: `test_categories.py`, `test_default_category_names.py`, `test_system_category_names.py`, `test_tags.py`, `test_account_iban.py`, `test_rule_presets.py`
  (seeding), `test_api.py` (accounts, categories)

**Interfaces — Produces:**
- `seed.NewDatabase(ctx, *sql.DB, Lang) error` (`rule_presets.seed_new_database`), `seed.SystemCategory(ctx, tx, key string) (q.Category, error)`,
  constants `seed.Transfer`, `SettleUp`, `Unsorted`, `UnknownExpense`, `OtherIncome`.
- `ownership.Visible`, `CheckOwner`, `CheckTags`, `MonthlyShares`, as in Python.
- `accounts.Balance` is always the sum in cents from the database.

- [ ] **Step 1: failing tests.** Port the files. Add `TestFreshDatabaseAsPython`: the seeded categories and import rules in `de` and `en` equal a table
  made by Python, ids and times aside.
- [ ] **Step 2:** Implement the routes of `/categories`, `/tags`, `/accounts` (list, create, change, delete) and `/splits`. The accounts' reconciliation
  summary (`reconcile.summary`) follows in Task 6.
- [ ] **Step 3:** Commit `feat(go): categories, tags, accounts and splits`.

### Task 5: Receipt files and article rules

**Files:**
- Create: `internal/{attachments,articlerules}/*`, `internal/api/{attachments,articlerules}.go`
- Test: `test_attachments.py`, `test_article_rules.py`, `test_article_suggestions.py`, `test_receipt_model.py`

**Interfaces — Produces:**
- `attachments.Files{Dir string}` with `Write(id, data) error`, `Open(id)`, `Remove(ids ...string)`; `attachments.Detect(data, filename) (string, bool)`,
  `Check(ctx, data, filename) (string, error)`, `Store(ctx, me, filename, data, transactionID *string) (q.Attachment, error)`,
  `Link(ctx, tx, me, transactionID string, ids []string) (removeAfterCommit []string, err error)`, `Sweep(ctx, now) (int, error)`,
  `RemoveOrphans(dir, known map[string]bool, now) (int, error)`.
- `articlerules.Load`, `Learn`, `Suggest(ctx, tx, me, lines []Line) (int, error)`, `ApplyToDraft(ctx, tx, *ai.Draft)`; `ai.Draft` is declared here in
  `internal/ai/draft.go` with Python's field order (`shop`, `date`, `total`, `items`, `difference`).

- [ ] **Step 1: failing tests.** Port the files. Add `TestAttachmentHeaders` (an e-mail is a download, a photo inline, `nosniff`, names with umlauts and
  quotes as Python sends them) and `TestIdsAreNoPaths` (`..%2Fbudget.db` → 404).
- [ ] **Step 2:** Implement the 4 attachment routes and 8 article-rule routes; the sweep at start and every 24 hours in `serve`.
- [ ] **Step 3:** Commit `feat(go): receipt files and article rules`.

### Task 6: Bookings, bank lines and the month check

**Files:**
- Create: `internal/{bookings,reconcile,monthcheck}/*`, `internal/api/{transactions,bankrows,monthcheck}.go`
- Test: `test_items.py`, `test_transfers.py`, `test_one_save_per_request.py`, `test_month_check.py`, `test_reconcile_states.py`, `test_bank_rows.py`,
  `test_receipt_matching.py`, `test_family.py`, `test_review_fixes.py`, `test_api.py` (bookings), `test_database.py` (with routes)

**Interfaces — Produces:**
- `bookings.Create(ctx, tx, me, In) (Saved, error)`, `Update(ctx, tx, me, id, Change) (Saved, error)`, `Delete`. `Change` tells "not sent" from `null` for each
  field. `Saved` holds the booking's id and the files to remove after the commit.
- `bookings.SignedAmount`, `Cost`, `IsRefund`, `ToNaiveUTC`, `CheckMemberTag`, `CheckShared`, `CheckAsset`, `ApplyItems`, `MarkPurchase`, as in Python.
- `reconcile.Annotate(ctx, tx, []q.Transaction) ([]Annotated, error)`, `Summary`, `Fit`, `CandidatesForLine`, `PaymentsForReceipt`, `CoveredUntil`.
- `api.TransactionOut`, the JSON of `schemas.Transaction`, used by every route that answers a booking.

- [ ] **Step 1: failing tests.** Port the files. Add `TestBookingSurvivesAHangUp` (the client leaves during the request; the booking has all items and its
  receipt, or doesn't exist), and `TestMonthEndInSwitzerland` for the month check.
- [ ] **Step 2:** Implement the 5 booking routes, 5 bank-line routes, 2 month-check routes, and the reconciliation summary on `/accounts`. Every check runs before
  the first write, in Python's order, inside one transaction.
- [ ] **Step 3:** Commit `feat(go): bookings, bank lines and the month check`.

### Task 7: Common budget, planned costs, investments and removing people

**Files:**
- Create: `internal/{assets,plannedcosts,common,childcosts}/*`, `internal/api/{assets,plannedcosts,common,mycosts}.go`
- Test: `test_common.py`, `test_planned_costs.py`, `test_assets.py`, `test_asset_purchase.py`, `test_child_costs.py`, `test_removed_people.py`

**Interfaces — Produces:**
- `assets.Out(ctx, tx, q.Asset) (assets.View, error)`, `assets.Get`, `assets.CommonItems`; `plannedcosts.Out`; `common.SharedTransactions(ctx, tx, limit int)`,
  `common.Balances`; `people.Delete(ctx, tx, id string) (removeAfterCommit []string, err error)`; `ownership.ApplyDecisions`.

- [ ] **Step 1: failing tests.** Port the files. Add `TestSettlingLeavesNothing`: amounts like 0.01, 33.33 and 100.10 split 33/33/34, settled as proposed →
  every balance is exactly 0, as in a table made by Python.
- [ ] **Step 2:** Implement: 7 investment routes, 4 planned-cost routes, `/common/*`, `/settlements`, `/users/{id}/items`, `/my-costs`,
  `DELETE /users/{id}`.
- [ ] **Step 3:** Commit `feat(go): common budget, planned costs, investments and removing people`.

### Task 8: Reports, budgets, wishes, export and inventory

**Files:**
- Create: `internal/{reports,wishes,export,inventory}/*`, `internal/export/export_readme.md` (copied, embedded),
  `internal/api/{reports,budgets,wishes,export,inventory}.go`
- Test: `test_reports.py`, `test_item_reports.py`, `test_asset_tags.py`, `test_functional_review.py`, `test_wishes.py`, `test_export.py`, `test_performance.py`,
  `test_inventory_view.py`, `test_inventory_links.py`

**Interfaces — Produces:**
- `reports.Lines(ctx, tx, ownerID string, since, until *stored.Date) ([]Line, error)`, `reports.Summary`, `reports.BudgetOut`.
- `export.Cell(v any) string` and `export.CSV(header []string, rows [][]any) string`, byte for byte as Python's `csv` writes.
- `inventory.Client{URL string; Transport http.RoundTripper}`: no redirects, Python's timeout.

- [ ] **Step 1: failing tests.** Port the files. Add `TestMonthEndInSwitzerland` for reports and budgets; `TestCellAsPython` (`84.0`, `1e+16`, `True`, empty,
  `=1+1` → `'=1+1`, quotes, line breaks) against a table made by Python; `TestExportQueriesDontGrow`.
- [ ] **Step 2:** Implement `/reports/summary`, 4 budget routes, 10 wish routes, `/export/analysis.zip`, 3 inventory routes. `/reports/ask` follows in Task 9.
- [ ] **Step 3:** Commit `feat(go): reports, budgets, wishes, export and inventory`.

### Task 9: Reading receipts: pictures, PDFs, mails and the AI

**Files:**
- Create: `internal/{pdf,receiptfiles,mail,ai,ask}/*`, `internal/api/{receipts,ask}.go`, invented PDFs and mails in `testdata/`
- Test: `test_receipt_files.py`, `test_receipt_ai.py`, `test_receipt_concurrency.py`, `test_ask.py`, `test_spending_ask.py`

**Interfaces — Produces:**
- `pdf.Reader{Timeout time.Duration; MaxOutput int64}`: `Text(ctx, data []byte, pages int) (string, error)`,
  `Pages(ctx, data []byte, pages, maxSide int) ([][]byte, error)`; `pdf.ErrUnreadable`.
- `receiptfiles.Content(ctx, contentType string, data []byte) ([]ai.Part, error)`; `receiptfiles.WithoutPersonal(text string, layout bool) string`.
- `ai.Client` interface `Complete(ctx, parts []Part, schema *Schema) (string, error)`, with `ai.Infomaniak` and `ai.Fake`; `ai.ErrUnavailable`;
  `ai.TakeRead(ctx, userID string, now) error`; `ai.Service` with `Enabled()`, `Draft(ctx, parts) (*Draft, error)`, `Read(ctx, me, filename, data)`,
  `Suggest(ctx, me, out, in []string) (map[string]string, status string, message *string, err error)` and `SuggestArticles(ctx, me, names)`.

- [ ] **Step 1: failing tests for the files.** Port `test_receipt_files.py`. Add:
  - `TestHostilePDFs`: truncated, password, a page of 200 × 200 inches, a stand-in `pdftotext` that sleeps → `ErrUnreadable` within the timeout, no
    process left behind;
  - `TestPDFToolsGetNoSecrets`: the child's environment has only `PATH`, `LANG`, `HOME=/tmp`;
  - `TestPersonalTextAsPython`: the filters against a table made by Python (`Überweisung an …`, `Zahlung von Zoë`, `079 123 45 67`, `0041 …`, `é@…`);
  - `TestTwoColumnPDF`: `An: Max Muster` in the middle of a line and `079   123   45   67` are gone, the amount in the next column stays;
  - `TestPhotoStandsUpright` (EXIF orientation 6), at most 1600 px.
- [ ] **Step 2:** Implement `pdf`: `pdftotext -layout -enc UTF-8 -l 5 - -`; if that has neither an amount nor more than 20 characters, `pdftoppm -jpeg` at 150 dpi,
  with `-scale-to 1600` for larger pages. Input through stdin or a temporary file that is always removed; its own process group, killed at 30 s;
  one PDF at a time.
- [ ] **Step 3: failing tests for the AI.** Port the other files, with the HTTP fake at `ai.Infomaniak`'s transport. Add `TestBookingWhileAPDFIsRead` (a booking
  answers within 1 s while the PDF tool or the AI hangs), `TestNoSecretsInLogs` (token and product ID appear in no log line or answer on 400, 401, 500, timeout),
  `TestAIRedirectIsNotFollowed`.
- [ ] **Step 4:** Implement. Prompts verbatim from `receipt_ai.py` and `spending_ask.py`, compared with Python's in a table. The read is counted in its own
  short transaction, the file stored, then the AI asked. `memtrim.Soon()` after each file. Routes `/receipts/status`, `/receipts/read`, `/reports/ask`.
- [ ] **Step 5:** Commit `feat(go): reading receipts and asking about spending`.

### Task 10: Receipt mails and scanned photos

**Files:**
- Create: `internal/{inbox,scans}/*`, `internal/api/{inbound,inbox,scans}.go`
- Test: `test_inbound.py`, `test_inbox.py`, `test_scans.py`, with `tests/mails.py`'s mails as `testdata/`

**Interfaces — Produces:**
- `inbox.Receive(ctx, raw []byte) (*q.InboxMail, error)`, `inbox.SuggestedAccount`, `inbox.Sweep`; `scans.Reader{…}.ReadWaiting(ctx) int`, `Resume(ctx)`,
  `Start(ctx)` (now, every 15 minutes, and after an upload), `Wait()` for tests and the stop.

- [ ] **Step 1: failing tests.** Port the files. Add:
  - `TestPhotoThatCannotBeStoredLeavesNothing`: the folder can't be written → 500, no row, no file;
  - `TestMailSummaryAsPython`: encoded words, broken charsets, nested parts, two `From` addresses, no date, against a table made by Python;
  - `TestInboundSecret`: none, wrong, of the right length, empty setting (503); compared in constant time;
  - `TestThumbnailsAreCached`: Python's headers;
  - `TestStopDuringAReading`: after a restart the photo is read again.
- [ ] **Step 2:** Implement `/inbound`, 3 inbox routes and 5 photo routes. The body limit holds before and while reading. `memtrim.Soon()` after mails, uploads
  and readings.
- [ ] **Step 3:** Commit `feat(go): receipt mails and scanned photos`.

### Task 11: Import from the bank and from files

**Files:**
- Create: `internal/{bankcsv,importrules,importer}/*`, `internal/api/{import,importrules}.go`
- Test: `test_import.py`, `test_import_rules.py`, `test_rule_presets.py`, `test_bank_import.py`, `test_bank_matching.py`, `test_bank_links.py`, `test_bank_ai.py`, and from
  `test_converters.py` the two that import into the app (with converter output made once by `tools/converters` as `testdata/`)

**Interfaces — Produces:**
- `bankcsv.Decode(data) (string, bool)`, `IsBank`, `Rows`, `Clean(text) (string, *When)`, `Number(text) (money.Decimal, bool)`.
- `importer.Check(ctx, me, file, choices) (Preview, error)`, `importer.Run(ctx, me, file, choices) (Result, error)`.
- `importrules.Load`, `Find`, `Remember`, `Fits`.

- [ ] **Step 1: failing tests.** Port the files. Add:
  - `TestReferencesAsPython`: 200 invented bank lines → the same dates, amounts, texts and `bank:` references as a table made by Python (UTF-8, BOM,
    Windows-1252, umlauts at a word's edge, IBANs and card numbers in the text);
  - `TestSameFileTwiceAtOnce`: two imports of one file in parallel → each line booked once, both answers 200;
  - `TestTextsAsPython`: JSON values `5`, `5.0`, `true`, `null`, lists → Python's `str()`.
- [ ] **Step 2:** Implement. The AI is asked before the transaction; duplicates and matches are checked again inside it. Routes: `/import`, `/import/preview`,
  `/import/schema` (same JSON), `/import/template.csv`, 4 rule routes, `/import/rules/presets`.
- [ ] **Step 3:** Commit `feat(go): import from the bank and from files`.

### Task 12: Migros receipts

**Files:**
- Create: `internal/migros/*`, `internal/api/migros.go`
- Test: `test_migros_csv.py`, `test_migros_import.py`, `test_article_ai.py`

**Interfaces — Produces:** `migros.Read(text) ([]Receipt, error)`, `migros.Check(…)`, `migros.Run(…)`, in the style of `importer`.

- [ ] **Step 1: failing tests.** Port the files. Add `TestMigrosKeysAsPython` (keys, times over both clock changes, sums of till corrections and vouchers, against a
  table made by Python).
- [ ] **Step 2:** Implement `/import/migros/preview` and `/import/migros`. `pending-tests.txt` must be empty now; delete it.
- [ ] **Step 3:** Commit `feat(go): Migros receipts`.

### Task 13: Browser tests and layering

**Files:**
- Create: `internal/api/layering_test.go`
- Modify: `e2e/playwright.config.ts` (the backend's command only), `e2e/README.md`, `.github/workflows/ci-cd.yml`

- [ ] **Step 1:** `E2E_BACKEND=go` starts the image named by `E2E_GO_IMAGE` with the same environment on port 8100, as the hub is started there. Default: Python.
- [ ] **Step 2:** Run the whole suite against Go; fix in `backend-go/` only. Expected: the same number of tests pass as with Python.
- [ ] **Step 3:** CI: "Browser Tests" as a matrix `backend: [python, go]`; the integration test also as a matrix, so `tests/smoke_test.py` runs against the Go image
  as user 1031:100. `release-tags` waits for both. The browser job builds the Go
  image itself, since pull requests publish none.
- [ ] **Step 4:** In place of `test_architecture.py`: `TestOnlyAPIKnowsHTTP`: only `internal/api`, `internal/auth`, `internal/apierr`, `internal/messages` and `cmd` import Huma or serve HTTP; `ai` and
  `inventory` are clients. Commit `test: the browser tests run against the Go backend too`.

### Task 14: Proof against Python (`migration-verifier`)

**Files:**
- Create: `scripts/{test-parity.sh,contract-check.sh,contract_session.py,measure-memory.sh,compare-openapi.py}`
- Modify: the spec's "Deliberate differences"; `.github/workflows/pr-checks.yml` (parity check)

- [ ] **Step 1: Parity.** All 733 Python tests have a Go test or a reason; `test_converters.py`'s other tests are listed as staying Python.
- [ ] **Step 2: Contract.** One session over all 118 routes with two parents, a Jugendlohn child, a dependent child, a removed person and a visitor. It compares
  values, every refusal of `messages.py` that a request can cause, export CSV bytes and all table rows. Routes or refusals not met are listed.
- [ ] **Step 3: Crossing over.** Python → Go → Python on one folder, with bookings, a bank import, a Migros import, a scan and a mail at each stop. A file
  imported by one is entirely "duplicate" in the other. Balances match at each stop.
- [ ] **Step 4: Deliberate faults.** One cent off, one status, one missing field: the check fails each time. Undo.
- [ ] **Step 5: API shapes.** `compare-openapi.py`: paths, methods, parameters, and field names and types wherever Python declares a response model.
- [ ] **Step 6: Memory** of both images with `GOMEMLIMIT=64MiB`: at rest, and during and 30 s after a 10 MB photo, a scanned 5-page PDF, a 1000-row import and an export.
- [ ] **Step 7:** Bugs are fixed in Go; an accepted difference gets a line in the spec. Commit `test: proof of the Go backend against Python`.

### Task 15: The switch

**Files:**
- Modify: `scripts/nas-update.sh`, `docker-compose.yml`, `README_DOCKER.md`, `README.md`
- Create: `scripts/test-nas-update.sh`, its CI job

- [ ] **Step 1: failing tests.** Take `scripts/test-nas-update.sh` from Meals (`git -C ~/work/meal-planer show 646456e:…`) with this app's names. It covers both directions, an image
  that never gets healthy, a power cut, and a backend that restarts during the backup. Add: receipt files newer than the backup are in
  `db-backups/undone-files-<stamp>/` after an undone update, also after a power cut; a cut-off backup never looks finished; the frontend is restarted
  after the backend.
- [ ] **Step 2:** Adapt the script from the same commit: containers `budget-backend`/`budget-frontend`, backups `budget-*.sqlite.gz`, `BACKUP_KEEP=5`, `BACKUP_MIN_DAYS=7`, and
  the lock and `.partial` handling of today's script. If the files of `data/attachments` can't be copied, the undo stops before it changes the database, and says so.
- [ ] **Step 3:** Compose: `GOMEMLIMIT=64MiB` and the healthcheck
  `family-budget healthcheck 2>/dev/null || python3 -c 'import urllib.request; urllib.request.urlopen("http://localhost:8000/health")' 2>/dev/null || exit 1`.
- [ ] **Step 4:** `README_DOCKER.md`, "Trying the Go backend": make the package public; edit the NAS `compose.yaml` once; run `deploy-nas.sh`; always the script, never
  `docker compose up`; the checklist from the spec; the way back by the image name, which keeps the database; what `undone-files-…` is; old backups below
  `0024` need the last Python image. `README.md` gets a short "Two backends" note.
- [ ] **Step 5:** Commit `feat: the NAS can switch between the Python and the Go backend`.

### Finish

- [ ] Security review of the branch: logins, privacy, inbound secret, uploads and file paths, PDF processes, what goes to the AI, logs.
- [ ] Whole-branch `migration-reviewer` run; findings fixed, then Task 14's checks again.
- [ ] Merge `origin/main`, push, PR `feat: the backend in Go, next to Python`; report it ready only when CI is green on its last commit.
- [ ] Andreas merges, makes the package public and switches the NAS.
