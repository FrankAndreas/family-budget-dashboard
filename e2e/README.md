# Browser tests

End-to-end tests with [Playwright](https://playwright.dev): a real browser against the real backend and frontend.

Playwright starts them itself (`playwright.config.ts`):
- the family hub's backend on port 8120 (logins), from its Docker image (`HUB_IMAGE`, default
  `ghcr.io/frankandreas/family-hub/backend:latest`; `docker pull` it for a newer hub), with a fresh database in `e2e/.tmp/hub/` and the Admin PIN 1111;
- the backend on port 8100, with a fresh SQLite database, logging in through that hub: the Python one (database in
  `e2e/.tmp/`), or with `E2E_BACKEND=go` the Go one from a Docker image (below);
- the frontend with Vite on port 3100, forwarding `/api` to the backend.

A dev server on 8000/3000 and its data are never touched. Each test adds a parent of its own in the hub (with access
to the app's tile, key `budget`), so tests don't depend on each other; a browser gets the hub's cookie directly.

## Run

Once:

```sh
python3 -m venv .venv-e2e && .venv-e2e/bin/pip install -r backend/requirements.txt   # from the repository root
cd frontend && npm ci && cd ..
cd e2e && npm ci && npx playwright install chromium
```

Then, in `e2e/`:

```sh
E2E_PYTHON=../.venv-e2e/bin/python npm test
```

`E2E_PYTHON` is any Python 3.11+ with the backend's packages (default: `python3`).

## Against the Go backend

The same tests run against `backend-go/` while both backends exist (CI runs both). Build its image, from the
repository root, and name it:

```sh
docker build -t family-budget-go-e2e backend-go
cd e2e && E2E_BACKEND=go E2E_GO_IMAGE=family-budget-go-e2e E2E_PYTHON=../.venv-e2e/bin/python npm test
```

The image is started as on the NAS with another user than its own (1031:100), reachable on this machine's 127.0.0.1
only, with its data folder in memory, the same fake AI and no other settings of this machine; it reaches the hub as
`host.docker.internal` (Linux: a firewall must let containers reach port 8120). Each run prints which backend answered
and stops if it isn't the one `E2E_BACKEND` asks for. If a killed run has left the container, the next one says so:
`docker rm -f budget-e2e-go`. Python stays needed for the
converters' test. The image isn't rebuilt by the tests: build it again after a change in `backend-go/`.

## Options

- `npx playwright test wishes`: one file.
- `npx playwright test --headed`: watch the browser.
- `npm run report`: the HTML report after a run.

On a failure, `test-results/` has a screenshot and a trace (`npx playwright show-trace <trace.zip>`).

## Tests

| File | Covers |
|---|---|
| `accounts.spec.ts` | accounts and bookings through the forms |
| `backup.spec.ts` | the backup leaves out view-only shared accounts |
| `bank-import.spec.ts` | bank statement upload: account by IBAN, rules, AI categories, balance check |
| `categories.spec.ts` | managing categories in Settings |
| `common-budget.spec.ts` | common budget with more than two parents |
| `german.spec.ts` | the app in German, chosen in the family hub |
| `hub-login.spec.ts` | not logged in → sent to the hub; a person added in the hub appears in Settings; removed in the hub → their data deleted after confirming; a dependent child sees only their own costs |
| `import-rules.spec.ts` | category changed in the preview, remembered as a rule, used by the next import, the schema's `x-rules` |
| `month-check.spec.ts` | Accounts tab, clearing account, month check books the gap |
| `receipt-mails.spec.ts` | a forwarded receipt mail is released, read and booked |
| `receipt-onto-payment.spec.ts` | a receipt read after the statement goes onto the bank booking that paid it |
| `receipt-scan.spec.ts` | a pile of receipts scanned (one failed upload retried), with thumbnails and a duplicate flag, then checked against the photo and booked one after another; a pile scanned without the AI; a photo that can't be read; the other parent's photo explains the missing account; a photo removed on the scan screen (after a confirmation) |
| `phone-layout.spec.ts` | the overview at phone width: no sideways scrolling, compact summary cards, the tab row's "more tabs" arrow, one Scan button, amounts on one line, tap-sized edit and delete; Settings sections folded, the import rules folded with a search |
| `edit-far-down.spec.ts` | editing a booking, investment or yearly bill far down a long list brings the filled-in form into view; the owner list says why other people are missing |
| `inventory-links.spec.ts` | links from the household inventory: /?booking= opens the booking, /?asset= the investment card, a missing one says so; no inventory button without INVENTORY_URL |
| `investments.spec.ts` | investments grouped by tag with totals per group and overall, a due-soon marker, a new tag from the form, archived out of the totals and restored, Settings counts the investments on a tag; an investment with two tags in both groups, counted once in the total; several new tags added at once (Enter or Add), made on saving |
| `asset-purchase.spec.ts` | a booking marked as the purchase gives an investment its price and date (no longer an estimate); Analytics shows the tag's spending and its monthly set-aside |
| `leasing.spec.ts` | a leased car entered in the form: monthly load = rate + the buy-out saved up over the term, kept when editing; a lease ending within a year flagged on its card and group, with the month |
| `migros-import.spec.ts` | the Cumulus receipt export uploaded as it is: a receipt onto its TWINT payment (till corrections merged, voucher as a discount line), one booked new, articles by the fake AI or a change, proposed as article suggestions that are added or ignored in Settings; the same file again is already imported |
| `receipts.spec.ts` | receipt read by the AI, an item with two tags, analytics and a tag budget |
| `reconciliation.spec.ts` | a statement confirms a receipt typed in before it; badges and open points |
| `reports.spec.ts` | budget spending and analytics totals |
| `transfers.spec.ts` | bank converter output imported, transfer direction, deleting a transfer |
| `wishes.spec.ts` | wish lists, order, family plan with running total, search links, bought, best price |

New tests: one file per feature, start with `newParent()` and `login()` from `tests/helpers.ts`, and use invented
data only (the repository is public).
