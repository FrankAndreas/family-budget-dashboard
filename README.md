# Familienfinanzen (Family Finances)

A self-hosted finance app for a family, running on a home NAS (repository and containers keep the old name
"budget"). It is organised by three questions about the same bookings:

- **📒 Bookkeeping**, what did we spend: accounts and bookings, analytics, the parents' common costs. Each account
  is checked against reality: balances, transfers between own accounts, clearing accounts (e.g. Migros) with a
  monthly check.
- **💰 Budget**, what should we spend: budgets per category and month, yearly bills.
- **🛒 Purchases**, what do we want to spend: wishes and investments.

Settings sit behind the gear; each person picks the view the app opens with.

Bookings come in by hand, or in bulk from bank and Migros exports through small converters and an import preview.

## Family model

- **Logins** come from the family hub (FrankAndreas/family-hub): one PIN for all family apps, and the hub decides
  who uses this app. **Parents**' money is private unless they share it with another parent
  (view, or view and manage) in Settings.
- **Common budget:** costs the parents share are split by a ratio (e.g. 50/50 or by income); the Common tab shows who
  owes whom and books settling up.
- **Children** either have an own allowance (Jugendlohn: own accounts and budgets) or are dependents whose costs are
  household expenses tagged with them; a dependent child sees their own costs, read-only.
- People are added and removed in the family hub (see [README_DOCKER.md](README_DOCKER.md)); someone removed there is
  hidden here with their data until a parent deletes it.

## Stack

- **Backend:** Python 3.14, FastAPI, SQLAlchemy, SQLite; Alembic migrations applied on start-up
  (`backend/app/migrations`). Money is stored in integer cents; the API uses francs. The `*_api.py` modules only hold
  routes; the rules live in plain modules (`privacy.py` who sees what, `bookings.py`, `ownership.py`, `assets.py`, …),
  and no module imports a router (checked by `tests/test_architecture.py`).
- **Frontend:** React 19, TypeScript, Vite, Tailwind 4.
- **Deployment:** Docker images (GitHub Container Registry), a nightly update script for the NAS.

## Running it

- **On a NAS or any Docker host:** [README_DOCKER.md](README_DOCKER.md).
- **Two backends:** `backend/` (Python, image `backend`) and `backend-go/` (the same app in Go, image `backend-go`,
  for a NAS with little memory). Both use the same database and receipt files, so the NAS can switch either way by
  the image name: [Trying the Go backend](README_DOCKER.md#trying-the-go-backend). The Go one is on trial; until it
  has replaced the Python one, neither gets new features or database changes.
- **For development:**

  ```sh
  cd backend && pip install -r requirements.txt && uvicorn app.main:app --reload   # http://localhost:8000
  cd frontend && npm ci && npm run dev                                             # http://localhost:3000
  ```

  Logins come from a family hub (`HUB_URL`, default `http://localhost:8086`; run family-hub's backend there, with
  `COOKIE_INSECURE=1` on plain http). Vite forwards `/api` to `API_PROXY` (default `http://localhost:8000`), so the
  hub's cookie reaches the backend. The database is `backend/data/budget.db` unless `DATABASE_URL` says otherwise.
  Asking the hub, and the tests' fake hub, come from family-hub's client package (`family-hub-client`, pinned to a
  commit in `backend/requirements.txt`; family-hub's `client/README.md`).

  The app speaks German and English: each person picks a language in the family hub. `DEFAULT_LANGUAGE`
  (`de` if unset, or `en`) is the language of messages before a login when the browser asks for neither, and of a
  new database's default categories. The default categories (Groceries/Lebensmittel,
  …) show in each person's language until a parent renames one; imports and converter rules accept both names.

  Reading receipts with the Infomaniak AI (optional): `scripts/dev-backend.sh` starts the backend with the token
  and product ID from `pass` (`andreas/infomaniak_ai_api_token`, `andreas/infomaniak_ai_product_id`); see
  README_DOCKER.md for the settings. Receipt mails forwarded to the app (Cloudflare Email Worker in
  `cloudflare/email-worker`) are set up as described in README_DOCKER.md, "Receipt mails".

## Tests

- **Backend:** `pip install -r tests/requirements.txt`, then `pytest -n auto` from the repository root (about 25 s on 8 cores; plain `pytest` runs them one
  after another, about 60 s).
- **Browser:** Playwright end-to-end tests in [e2e/](e2e/README.md).
- **Go backend** ([`backend-go/`](backend-go/), the same app in Go, see
  [Trying the Go backend](README_DOCKER.md#trying-the-go-backend)), in Docker, nothing to install:
  - `scripts/go-dev.sh go test ./...`
  - `scripts/test-parity.sh`: every Python test has its Go test, or a reason in `backend-go/parity-exceptions.txt`.
  - `scripts/python-values.py`: the tables of Python's answers that the Go tests compare with (its header says how).
  - `scripts/contract-check.sh`: the same requests to both backends, comparing answers and stored rows.

  The last two also need a Python with `backend/requirements.txt` and `tests/requirements.txt` (`PYTHON=…`, else `venv/`).

  A fix goes into both backends. CI notices a change of Python alone only where the tables hold it, as with its texts and
  many rules.
- **Frontend:** `npm run lint`, `npm run type-check`, `npm run build` in `frontend/`.
- CI runs all of them on every pull request (`.github/workflows/`).

## Documentation

- [Import format](docs/import-format.md): the CSV/JSON files the import accepts, with the JSON Schema for tools.
- [Bank and Migros converters](tools/converters/README.md): from bank and receipt exports to import files.
- [Deployment and updates](README_DOCKER.md), including database updates and rolling back.
- Design specs and implementation plans: [docs/superpowers/](docs/superpowers/).
- Backlog: GitHub Issues.

## Pre-commit checks

`.githooks/pre-commit` runs the fast checks CI runs (lint, types) for the parts a commit touches. `npm install` in `frontend/` enables it; or once per clone: `git config core.hooksPath .githooks`. Skip once with `git commit --no-verify`.

## License

[MIT](LICENSE)
