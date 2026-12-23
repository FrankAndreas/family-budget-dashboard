# The budget's backend in Go — design

Date: 2026-12-22 · Size: **large / critical** (go-migration skill) · Status: approved (2026-12-22)

## Why

The NAS has 1.75 GB RAM and swaps. The family's apps move from Python to Go one by one, because the same work takes a
fraction of the memory (inventory 76 → 9 MiB, hub ~100 → 22, brightville ~58 → 12.5 at rest). The budget is next. It is
the largest so far (about 11,000 lines with its migrations, 118 routes, 733 Python tests), and it holds the family's money.

## Goals

- A **drop-in** Go backend in `backend-go/`. It keeps:
  - the same API: every route, the same JSON values, the same refusals with the same status and `code`, and the same
    German and English texts;
  - the same database file and schema (Alembic `0024`), and the same `attachments/` and `attachments/inbox/` folders;
  - the same frontend, nginx configuration and Cloudflare email worker;
  - the same environment variables: `DATABASE_URL`, `ATTACHMENTS_DIR`, `CORS_ORIGINS`, `DEFAULT_LANGUAGE`, `HUB_URL`,
    `HUB_PUBLIC_URL`, `HUB_APP_KEY`, `INVENTORY_URL`, `INVENTORY_PUBLIC_URL`, `INFOMANIAK_AI_TOKEN`,
    `INFOMANIAK_AI_PRODUCT_ID`, `RECEIPT_AI_MODEL`, `RECEIPT_AI_READS_PER_HOUR`, `RECEIPT_AI_FAKE`, `INBOUND_SECRET`.
- **Every amount to the cent as Python has it**, in answers, in the database and in the export.
- **The way back stays open.** Python can take over the database and the files at any time.
- The NAS can switch Python ↔ Go with `scripts/nas-update.sh`, with a backup and an automatic way back.

## Non-goals

- New features, API clean-ups, or a schema change. The backend is frozen from this design until the NAS switch;
  dependency updates and urgent fixes go on, and a fix is made in both backends.
- A migration runner in Go. It comes with the first schema change after the switch.
- Databases other than SQLite.
- The converters in `tools/` (scripts for a computer, not part of the backend) and `tests/smoke_test.py`. They stay
  Python, with their tests, also after Python's backend is gone. The two converter tests that import into the app
  (`test_converters.py`) become Go tests that read files the converters made.

## Anti-goals (a failure even if it "works")

- An amount, balance, split or report that differs by a cent.
- Somebody sees or changes money that Python would refuse them: privacy, shares, children, removed people.
- An imported bank line or receipt that isn't recognised when it is imported again.
- Personal text sent to the AI that Python holds back.
- A scanned receipt lost: the paper is already thrown away.
- Real data touched: the NAS database, `data/`, `backend/data`, `.env` files, real keys.

## Approaches

**The backend**

1. **A complete Go port beside Python, switched by the image name (picked).** Six family apps moved this way.
2. Go in front of Python, taking over route by route. Both would run on the NAS: more memory during the whole move.
3. Rewriting in place. It loses the reference that everything is compared with, and the way back.

**Reading PDF receipts** (new: no Go sibling does it)

1. **Poppler's command-line tools, one short process per PDF (Andreas's choice, 2026-12-21).** From Debian, memory is
   returned when they end, and a broken PDF can't take the backend down. The text is spaced differently from pypdf's;
   only the AI reads it.
2. PDFium inside the backend: today's renderer, but not packaged in Debian, and a bad PDF could crash the backend.

## How

### Stack: the siblings'

Huma on `net/http`, sqlc, `mattn/go-sqlite3`, slog, the shared module `github.com/frankandreas/family-hub/go` v0.3.0 (hub
client, fake hub, pictures), all in the versions `meal-planer/backend` uses. Images: `golang:…-trixie` to build and
`debian:trixie-slim` to run, with `libvips42t64`, `poppler-utils` and `ca-certificates`, `MALLOC_ARENA_MAX=2` and
`VIPS_BLOCK_UNTRUSTED=1`. The binary is `family-budget`; the image `ghcr.io/frankandreas/family-budget-dashboard/backend-go`.

Taken over from the siblings instead of written again: `pytext` (casefold, strip), `pyjson` (Python's JSON as stored),
`mail`, `memtrim`, `apierr`, `apitest` from the meal planner; `scripts/go-dev.sh` from the hub.

Commands: `serve`, `healthcheck`, `backup <path|->`, `restore <path|->`.

### Database

- Go opens the file, reads `alembic_version` and refuses anything but `0024`. In an empty database it creates the schema
  as Alembic leaves it, plus the default categories and import rules in the default language (`dump-schema.sh`
  compares the schema, the contract check the rows).
- An older database is first upgraded by the last Python image. The NAS runs `0024` already; this only matters for
  restoring an old backup, and README_DOCKER.md says so.
- Stored values are as Python writes them: money as whole cents, times as `YYYY-MM-DD HH:MM:SS.ffffff` in UTC, booleans 0/1,
  enum names, JSON columns (`settings`, `split_shares`, `draft`, `attachment_names`) byte for byte, lower-case UUIDs.
- One connection, foreign keys on. **No AI, hub or inventory call, no picture, PDF or file work while it is held or inside a
  transaction.**
- A booking request saves once, after every check passed (`test_one_save_per_request`). Reading receipts saves in steps, as
  today: the read is counted and the file kept before the AI is asked, and both stay when it fails. A write finishes when the client hangs up.

### Money and dates: what must match exactly

- **Rounding.** Python's `round(x, 2)` rounds the exact binary value; `round(x * 100)` rounds halves to even. Go does the same
  in one `money` package, which also has the rounding to one decimal (ages, budget percentages); nothing else rounds.
- **Exact decimals** where Python uses `Decimal`: the amounts of bank files and the sums of Migros articles.
- **The same order of calculation in float64** as Python's code. Go may fuse `a*b+c` into one step on arm64, so products are
  written `float64(a*b)`. Python's `sum()` over floats compensates rounding errors; where the code uses it, Go has the
  same sum.
- A table of amounts made by Python (halves, negatives, thirds, large sums, splits like 33/33/34) is checked against
  both.
- **References of bank lines, Migros receipts and imports** come out the same character for character. A test imports a file
  with Python and again with Go, and the other way round: everything must count as known.
- "Today" and the months are Swiss (`Europe/Zurich`, with the zone data built in). Tests set the clock.
- Names compare by Python's `casefold` and `strip`. Lists keep Python's order, also for equal keys (stable sorting).

### Logins and who sees what

- The hub client of the shared module, and on top of it, as in `auth.py`:
  - home only: a request with `Cf-Connecting-Ip` is never logged in;
  - `Authorization: Bearer` goes first, else the last `hub_session` cookie;
  - changes made with the cookie need `X-Requested-With: budget`;
  - `not_logged_in`, `csrf`, `no_access`, `hub_unavailable`, `read_only_child`, and `X-Hub-Renew`.
- A dependent child reaches only `GET /api/v1/me` and `GET /api/v1/my-costs`. The rule is part of the login
  that every route uses, so a new route is closed to them unless it is named.
- **Open without a login,** as today: `/`, `/health`, `GET /api/v1/hub` and `GET /api/v1/categories` (which uses the login's
  language if there is one, and answers a dependent child too). `POST /api/v1/inbound` has its own secret. A test lists
  all routes that answer without a login, so none is added by accident.
- `/openapi.json` is open without a login too, as in Python. nginx passes only `/api/` on to the backend, so only
  containers on the same network reach it.
- The people copied from the hub follow `hub_people.py`, including linking by name only at the first switch, swapped
  names, and a parent who becomes a child.
- `privacy.py`'s access levels become one package that every route asks. A table test compares all combinations of role,
  Jugendlohn, privacy, share and removed person with a list made by Python.

### Receipts

- **Types** are told by content, as in `attachments.detect`; at most 10 MiB; files are stored under their id. Mails are
  downloads, never shown. Both sweeps and their one-hour rule stay.
- **Photos** for the AI: at most 1600 px, JPEG quality 85. Thumbnails: 160 px, quality 80. Both through the shared `pictures`
  module, one at a time, with at most 178,956,970 pixels (where Pillow refuses).
- **PDFs:** `pdftotext` for the first 5 pages, keeping the layout (*my call*: an item and its price stay on one line). With an
  amount or more than 20 characters it counts as text; otherwise `pdftoppm` renders at most 5 pages, never larger than
  1600 px. One PDF at a time, 30 seconds and a size limit on the output, and a small environment without the app's
  secrets. A PDF Poppler can't read is `file_type_unsupported`, as today.
- **Mails:** headers and attachment names on arrival, contents only when a parent opens it. Python's `email` package and Go's
  differ on malformed mails; the ported tests plus invented mails (encoded words, charsets, nested parts) set what must
  match.
- **Before anything goes to the AI,** addresses, phone numbers and From/To lines are removed from receipt texts, and texts of
  payments between people are held back. Python's patterns know letters like `Ü` as letters (`\b`, `\w`); Go's
  `regexp` does not, so `\bÜberweisung` would never match. These filters get their own word borders and a test list with
  umlauts and accents, checked against Python.
- **In PDF texts the filters are stricter than Python's** (*my call*, privacy before completeness). Keeping the layout puts
  columns side by side, so `An:` can stand in the middle of a line and a phone number can have wide gaps. The filters
  therefore also work after a gap, up to the next gap, and across wide spaces. Tested with two-column PDFs.
- **The AI client:** same requests, limits, fallback without `response_format`, and fake (`RECEIPT_AI_FAKE=1`). Neither token,
  product ID, answer nor URL reaches a log or an answer. No redirects are followed.
- **Reading scanned photos in the background:** one reader, oldest first, a limit per person, every 15 minutes and after an
  upload; what a restart cut off is read again.
- **Memory** is given back after uploads, mails and picture work (`memtrim`).

### Import and export

- Bank CSV, Migros CSV, the general CSV/JSON import, their previews and the rules learnt from them: same rows, same statuses,
  same messages, all or nothing.
- The export's CSV files are identical byte for byte, including Python's way of writing numbers (`84.0`), true and false
  (`True`), quoting, and the `'` before a formula. The ZIP container itself may differ.

### Errors and language

`messages.py` is taken over completely: a test compares every key, text and plural in both languages with Python's. The
language comes from the person, else the browser, else `DEFAULT_LANGUAGE`, and is passed along with the request.

## Tests and proof

- Each Python test gets a Go test with the same assertions, or a written reason in an exceptions list; CI checks that
  (`test-parity.sh`). `test_architecture` becomes a Go test on package imports. Alembic's own tests have no counterpart
  beyond the schema comparison.
- **Contract check:** one scripted session against both backends, comparing values, refusals and stored rows, with two parents,
  a child with Jugendlohn, a dependent child and a removed person. Every allowed difference is named; any other fails.
- **Crossing over:** the same data folder, Python → Go → Python, with bookings, imports and receipts at each step.
- **Browser tests** run against both backends in CI until Python goes (a switch in `playwright.config.ts`).
- **API types:** the repo has none generated from the API. `compare-openapi.py` compares both `openapi.json` files.
- **Memory:** at rest, and 30 seconds after a 10 MB photo, a scanned 5-page PDF, a 1000-row import and an export.
- A review after every task, then a security review and a whole-branch review.

All data is invented. Go runs only in Docker. Before building images, `/home` needs at least 3 GB free.

## The switch

- `nas-update.sh` becomes brightville's version (`7d6810a`), adapted, with its test: it can switch both ways, backs up
  through either backend, returns to the old image and database if the new one doesn't get healthy, and survives a
  power cut.
- **Receipts survive a way back** (*my call*). The database backup doesn't hold the files, and a file without a row is swept
  after an hour. So before the script puts an older database back, it copies all receipt files changed since that backup to
  `db-backups/undone-files-…/`, and says so in its log. They stay until Andreas deletes them.
- **Each update keeps a snapshot of the receipt files** beside its backup (`db-backups/budget-<time>.files/`, hard links).
  An undo puts back from it what the new version deleted or changed, and keeps it as
  `db-backups/undone-before-<time>/`. The script runs as root, so it follows no link in the receipt folder, and stops if
  the folder itself, or one between it and the mounted data folder, is a link.
- **A version that was undone isn't installed again** the next night (`db-backups/refused-images`), until another one is
  published or the script runs with `--force`.
- **Going back by hand never restores a database:** only the image name changes, and Python goes on with everything entered
  since.
- Kept from today's script: a cut-off backup never looks finished, and the frontend restarts with a new backend.
- `docker-compose.yml`: a healthcheck that works with both, and `GOMEMLIMIT=64MiB`.
- `README_DOCKER.md`, "Trying the Go backend": the steps, the way back, and a checklist (log in, book, split, import a bank
  file, scan a photo, open a PDF and a mail, compare balances with a note taken before, memory, next morning's log).
- CI publishes `backend-go` for amd64 and arm64 beside `backend`, after the same tests.

**Pull requests:** 1. this move, all at once (nothing changes on the NAS by merging it); 2. after the trial, on Andreas's
word: Go becomes `backend/`, Python goes, both image names are published; 3. once the NAS names `backend`: `backend-go`
leaves the CI.

**Andreas's alone:** approving design and plan, merging, making the package public, everything on the NAS.

## Deliberate differences

Most of these are never met. The ones you may notice: photos stand upright, a whole amount is `4` instead of `4.0`
(the page shows the same), PDF texts reach the AI in another shape, and a few odd mails are refused.

A line without a mark was checked by sending the same request to both (`scripts/contract-check.sh`, stage `deliberate`
and the sessions). ° marks what was checked only by reading code, by tests or by an earlier review.

**Requests**

- **Requests are read strictly:** no `"5"` or `5.0` for a whole number, no `1` for true, no number as a booking date, no
  day with a time where a day is asked (wishes), no `" 1"` as a total. The frontend never sends these. Texts of a 422
  differ; its status doesn't (except a split's percentage sent as text: 422, Python 400).
- **`null` in a change means "not said":** person, category, tag, account and budget settings and a booking's date
  (privacy and a booking's category°). Python answered 500, or stored an empty value that broke later answers. A new
  account with `"type": null` becomes a bank account (Python: 422).
- **Login comes before the body:** a broken body or upload form from somebody not logged in is a 401.
- **Odd requests get other refusals:** a broken upload form (422, Python 400), a broken `Range` (416, Python 400), a
  number too large in the address (422, Python 500).
- **`HEAD` is answered** wherever `GET` is. **`/docs`, `/redoc` and a slash at a path's end** don't exist. The API
  description (`/openapi.json`) names no limits or defaults.

**Answers**

- **Whole amounts are answered as `4`,** not `4.0`. To JavaScript it is the same number. The export and stored JSON keep
  `4.0`.
- **JSON answers end with a line break.**
- **The export ZIP has other bytes;** its files and their contents are the same. Where two tags of one receipt line tie
  in a report, their order is fixed (Python: random)°.

**Money and data**

- **Numbers beyond any amount** (an exponent over 1000; infinity°) are refused. A price that would round to 0.00 is
  refused (a planned cost too°).
- **An investment or lease that ends after the year 9999** is not stored; the answer is an error 500, as in Python.
  Python stored it anyway, and the list of investments failed from then on.
- **Receipt files°:** written to disk before their row; removed right away when a person is removed or a settlement
  deleted (Python: at the nightly sweep). A settlement is deleted in one step. A waiting mail or photo keeps its file if
  the booking is refused (Python lost it).
- **Faults of Python that Go doesn't have:** removing a person and deleting their tagged investment works; a receipt
  with the same article twice books in any order°; the nightly sweep goes on after an error°.

**Photos, PDFs and the AI**

- **Photos stand upright°** for the AI and in the scan list. Python ignores the phone's rotation mark.
- **Pictures aren't byte-identical°** to Pillow's; transparency becomes white. A mail attachment is opened only if it is
  JPEG, PNG, WebP or GIF.
- **PDF texts are spaced differently, and more is removed from them°** before they go to the AI (see Receipts). A PDF
  with AES protection goes as filtered text (Python sent unfiltered page pictures).
- **Limits for PDFs°:** one at a time, 512 MiB, 30 s per tool, 45 s for preparing a file. A huge page is drawn small.
  Whoever hangs up meanwhile leaves nothing behind.
- **The AI°:** no redirects are followed (Python followed them, with the token), 60 s in all, an answer of at most
  8 MiB. An answer with `NaN` counts as unreadable.

**Mail**

- **The sender is read more strictly** (403 where Python may take the mail): a second, empty `From` header, an unclosed
  quote, blanks inside an address, groups, a name encoded in UTF-7, UTF-16° or ISO-2022-JP. A real mail program that
  writes one of these would be refused: look for it in the NAS trial.
- **A mail whose text is in an unknown charset or in UTF-7** can't be read for the AI (400).
- **Kept whole°:** a `Message-ID` or a file name with blanks. The same mail arriving twice at once is a "duplicate"
  (Python 500).

**Import and inventory**

- **Migros preview°:** the articles come sorted; a preview that is refused doesn't ask the AI first. A new rule's
  "receipt expected" takes only true or false.
- **The inventory°:** its answer may be 1 MiB and take 5 s in all. A cut-off answer or an address without `http://` is
  "not reachable". The setting is read at the start.

**Running it**

- **Settings are read once at the start°.** An empty `DATABASE_URL` means the usual database (Python fails to start).
  A `DATABASE_URL` that isn't SQLite stops the start°. So does a database that is not at today's schema version (Python
  upgrades an older one).
- **No log line for each request.**

### To try on the NAS

1. One forwarded receipt mail from each person's mail program.
2. A bank statement and a Migros file that are already imported: the preview shows every line as known.
3. A few real receipts read by the AI: are all articles there, with their prices?
4. A scanned PDF of several pages.
5. A short bill with text printed sideways along its edge: are articles and prices still together?

## Left to the builder

Packages inside `backend-go/`, how queries are split between sqlc and hand-written SQL, commits, test helpers, how the
tasks are cut (expected: about 12 to 14).
