# Familienfinanzen Navigation Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Reorganise the dashboard's eight tabs into three areas with sub-tabs, a settings gear, a per-person
start view, and the name "Familienfinanzen".

**Architecture:** One backend addition (the start view stored in `users.settings`, read through `GET /me`, set
through `PUT /me/start-view`). The frontend gets a pure navigation module (which areas and sub-tabs a person sees,
which sub-tab to start on), a navigation component for both layouts, and a settings section; `Dashboard.tsx` keeps
rendering each sub-tab's content exactly as it rendered the tab before.

**Tech Stack:** FastAPI + SQLAlchemy (SQLite), pytest; React + TypeScript + Tailwind, i18next; Playwright e2e.

**Spec:** `docs/superpowers/specs/2026-12-07-familienfinanzen-navigation-design.md`

## Global Constraints

- Who sees which sub-tab is exactly today's rule: `common` only for a parent when another active parent exists;
  `investments` and `bills` only for parents; everything else for everyone who sees the dashboard.
- Sub-tab keys stay today's tab keys: `overview`, `analytics`, `common`, `budgets`, `bills`, `wishes`,
  `investments` (plus `settings`, which is no sub-tab).
- Areas, in this order: `bookkeeping` = [`overview`, `analytics`, `common`]; `budget` = [`budgets`, `bills`];
  `purchases` = [`wishes`, `investments`].
- Default start view `overview`. A stored start view the person can't see falls back to `overview`.
- Texts (de / en), all in `frontend/src/locales/{de,en}.ts` (the lint's check-texts forbids text in components):
  - `common.appName`: `Familienfinanzen` / `Family Finances`
  - `dashboard.areas`: `📒 Buchhaltung` / `📒 Bookkeeping`, `💰 Budget` / `💰 Budget`,
    `🛒 Anschaffungen` / `🛒 Purchases`
  - `dashboard.tabs` (no icons): overview `Konten` / `Accounts`, analytics `Auswertungen` / `Analytics`,
    common `Gemeinsam` / `Common`, budgets `Budgets` / `Budgets`, bills `Jahresrechnungen` / `Yearly bills`,
    wishes `Wünsche` / `Wishes`, investments `Investitionen` / `Investments`, settings `Einstellungen` / `Settings`
  - `dashboard.areasLabel`: `Bereiche` / `Areas` (the landmark name of both area navs)
  - `startView.title`: `Startansicht` / `Start view`; `startView.intro`:
    `Womit die App öffnet, auf jedem Gerät.` / `What the app opens with, on every device.`;
    `startView.saveFailed`: `Startansicht konnte nicht gespeichert werden` / `Could not save the start view`
  - Remove `dashboard.moreTabs`, `dashboard.moreTabsShort`, `dashboard.tabsLabel` once unused.
- `index.html` `<title>`: `Familienfinanzen`.
- Not renamed (spec non-goal): repo, containers, compose, README_DOCKER, API paths, export files, backend titles,
  the Cloudflare worker.
- `*_api.py` holds routes only; rules live in plain modules (`tests/test_architecture.py`).
- Repo is public: test data is made up.

## Review Focus

1. A parent whose second parent leaves the hub, with start view `common`: opens on Konten, no error (Task 3 e2e).
2. A Jugendlohn child: Budget and Anschaffungen show no sub-tab row, and no parent-only sub-tab is reachable
   (Task 2 e2e).
3. The hub sync on every login rewrites `settings` with language and theme; it must keep `start_view` (Task 1 test).
4. The phone at 390 px: area bar at the bottom, German sub-tab row (`Konten · Auswertungen · Gemeinsam`) without
   sideways scrolling of the page (Task 2 e2e, existing phone test).
5. `/?asset=` and `/?booking=` deep links land in the right area and sub-tab, also when the start view is another
   area (Task 3 e2e).

---

### Task 1: The start view stored per person

**Files:**
- Create: `backend/app/start_view.py`
- Modify: `backend/app/models.py` (User: property `start_view`), `backend/app/schemas.py` (User, new `StartView`),
  `backend/app/users_api.py` (route)
- Test: `tests/test_start_view.py`

**Interfaces:**
- Produces: `GET /api/v1/me` → adds `"start_view": str | null`.
  `PUT /api/v1/me/start-view` body `{"start_view": "<key>" | null}` → the updated `schemas.User`.
  `start_view.KEYS: tuple[str, ...] = ("overview", "analytics", "common", "budgets", "bills", "wishes", "investments")`;
  `start_view.set_start_view(db, user, key: str | None) -> models.User`.

- [ ] **Step 1: Write the failing tests** in `tests/test_start_view.py` (helpers: `register`, `add_member`,
  `set_language`, `BASE_URL` from `helpers`):
  - `test_no_start_view_by_default`: `GET /me` of a new parent → `start_view is None`.
  - `test_a_person_sets_their_start_view`: `PUT /me/start-view {"start_view": "budgets"}` → 200, response and
    a later `GET /me` both have `"budgets"`.
  - `test_null_resets_to_the_default`: after `"budgets"`, `PUT … {"start_view": null}` → `GET /me` `None`.
  - `test_unknown_key_is_rejected`: `{"start_view": "settings"}` and `{"start_view": "x"}` → 422; stored value
    unchanged.
  - `test_the_hub_sync_keeps_the_start_view`: set `"wishes"`, then `set_language(headers, "de")` (the next request
    syncs the person from the hub) → `GET /me` has `language == "de"` and `start_view == "wishes"`.
  - `test_a_jugendlohn_child_sets_their_own`: `register(client, "kid", role="CHILD")` → 200.
  - `test_a_dependent_child_cannot`: a dependent child (`add_member`) → 403 (`read_only_child`).
  - `test_it_is_only_ones_own`: the route has no user id; mum setting hers leaves dad's `None`.

- [ ] **Step 2: Run** `venv/bin/pytest tests/test_start_view.py -v` → FAIL (404 / missing field).

- [ ] **Step 3: Implement.**
  - `models.User.start_view` property: `(self.settings or {}).get("start_view")`, like `theme`.
  - `schemas.User`: `start_view: Optional[str] = None`. `schemas.StartView`: `start_view: Optional[Literal[...the
    seven keys...]]`, `extra = "forbid"`.
  - `start_view.set_start_view`: assign a **new dict** to `user.settings` (`{**settings, "start_view": key}`, the
    key removed for `None`) so SQLAlchemy sees the change; commit; refresh.
  - `users_api.py`: `@router.put("/me/start-view", response_model=schemas.User)` calling it.

- [ ] **Step 4: Run** `venv/bin/pytest tests/test_start_view.py tests/test_architecture.py tests/test_language.py -v`
  → PASS; then `venv/bin/pytest -n auto -q` → all pass.

- [ ] **Step 5: Commit** `feat: a start view per person`.

---

### Task 2: Three areas with sub-tabs, the gear, the new name

**Files:**
- Create: `frontend/src/navigation.ts`, `frontend/src/components/DashboardNav.tsx`, `e2e/tests/navigation.spec.ts`
- Modify: `frontend/src/pages/dashboard/Dashboard.tsx`, `frontend/src/locales/de.ts`, `frontend/src/locales/en.ts`,
  `frontend/index.html`, `e2e/tests/helpers.ts`, and every e2e spec that navigates tabs or names the app:
  `accessibility`, `asset-purchase`, `edit-far-down`, `hub-login`, `investments`, `leasing`, `month-check`,
  `phone-layout`, `receipt-mails`, `restore-twice`, `settings-layout`, `theme` (`grep -ln "tab(page\|'Tabs'\|Family
  Budget" e2e/tests/*.ts` must list only updated files)

**Interfaces:**
- Produces (`frontend/src/navigation.ts`):
  ```ts
  export type SubTab = 'overview' | 'analytics' | 'common' | 'budgets' | 'bills' | 'wishes' | 'investments';
  export type Area = 'bookkeeping' | 'budget' | 'purchases';
  export interface Viewer { isParent: boolean; hasOtherParent: boolean }
  export function visibleAreas(viewer: Viewer): { area: Area; tabs: SubTab[] }[]; // fixed order, no empty area
  export function areaOf(tab: SubTab): Area;
  export function startTab(stored: string | null | undefined, viewer: Viewer): SubTab; // stored if visible, else 'overview'
  ```
- Produces (`DashboardNav.tsx`): props `{ areas: { area: Area; tabs: SubTab[] }[]; active: SubTab | 'settings';
  onSelect: (tab: SubTab) => void }`; renders the desktop area row + sub-tab row (`hidden sm:block`) and, on the
  phone, the sub-tab switch at the top + the bottom area bar (`sm:hidden`). Area buttons sit in `<nav
  aria-label={t('dashboard.areasLabel')}>` and mark the active area `aria-current="page"` (none while on
  settings); the sub-tab row is `<nav aria-label={area name without icon}>` with `aria-current="page"` on the
  active sub-tab, rendered only when the area has 2+ tabs.
- Consumed by Task 3: `startTab`, `visibleAreas`, and Dashboard's `lastTab` state (below).

- [ ] **Step 1: Rewrite the e2e helper** `tab(page, name)` in `e2e/tests/helpers.ts`: `name` is a sub-tab's
  English text (`'Accounts'`, `'Analytics'`, `'Common'`, `'Budgets'`, `'Yearly bills'`, `'Wishes'`,
  `'Investments'`) or `'Settings'`. A fixed map gives the area (`'📒 Bookkeeping'`, `'💰 Budget'`,
  `'🛒 Purchases'`); click the visible area button in the `Areas` nav, then the sub-tab in the nav named after the
  area if that row is shown. `'Settings'` clicks the header button named `Settings`. Update all call sites
  (drop the old icons: `'📦 Investments'` → `'Investments'`, `'⚙️ Settings'` → `'Settings'`, …).

- [ ] **Step 2: Write the failing e2e** `e2e/tests/navigation.spec.ts`:
  - `a parent sees three areas and their sub-tabs`: family with two parents (`newParent` + a second parent, as in
    the existing Common tests) → `Areas` nav has exactly `📒 Bookkeeping`, `💰 Budget`, `🛒 Purchases`;
    Bookkeeping's row: `Accounts`, `Analytics`, `Common`; Budget's: `Budgets`, `Yearly bills`; Purchases':
    `Wishes`, `Investments`; document title `Accounts · Family Finances`.
  - `a child with Jugendlohn sees no parent sub-tabs and no single-tab rows`: Bookkeeping row `Accounts`,
    `Analytics`; Budget and Purchases show no sub-tab nav; no `Common`, `Yearly bills`, `Investments` button.
  - `each area remembers its sub-tab`: Bookkeeping → Analytics, Budget, back to Bookkeeping → `Analytics` has
    `aria-current="page"`.
  - `settings open from the gear`: click `Settings` → the settings content shows, no area has `aria-current`.
  - `the phone has the areas at the bottom`: viewport 390×844 → the `Areas` nav is in the viewport with its bottom
    edge below y=830, three buttons, no `More tabs`; switching to Bookkeeping's `Common` works without page-wide
    horizontal scroll (`scrollWidth <= 390`).

- [ ] **Step 3: Run** `cd e2e && npx playwright test tests/navigation.spec.ts` → FAIL.

- [ ] **Step 4: Implement** `navigation.ts`, `DashboardNav.tsx`, the locale texts and `index.html` title
  (Global Constraints). In `Dashboard.tsx`: `activeTab: SubTab | 'settings'`; a `lastTab: Record<Area, SubTab>`
  state (initially each area's first visible tab) updated on every selection; selecting an area opens its
  `lastTab`; the header gets a gear button (`aria-label` and `title` = `t('dashboard.tabs.settings')`, text `⚙️`)
  next to Logout; `document.title` = `${sub-tab or Settings name} · ${appName}`; delete the scroll-arrow and
  "More" code. The content blocks for each key stay as they are; the deep-link code still sets `overview` /
  `investments`.

- [ ] **Step 5: Update the existing specs** so they assert the new structure instead of the old: `month-check`
  (the first area button is `📒 Bookkeeping`, `Accounts` current), `phone-layout` (the bottom bar part: three
  areas, no "More"; heading `Family Finances`), `accessibility` (Budgets current, Accounts not, via the sub-tab
  navs), and every `'Family Budget'` heading → `'Family Finances'`.

- [ ] **Step 6: Run** `cd frontend && npm run lint && npm run build`, then the whole e2e suite
  `cd e2e && npx playwright test` → all pass (axe checks included).

- [ ] **Step 7: Commit** `feat: three areas with sub-tabs and the name Familienfinanzen`.

---

### Task 3: Choosing the start view

**Files:**
- Create: `frontend/src/components/StartViewSettings.tsx`
- Modify: `frontend/src/pages/dashboard/Dashboard.tsx`, `frontend/src/AuthContext.tsx` (User type gets
  `start_view: string | null`), locales, `e2e/tests/navigation.spec.ts`, `README.md` (one line: the app's name
  and the three areas)

**Interfaces:**
- Consumes: Task 1's `PUT /api/v1/me/start-view`, `GET /me` `start_view`; Task 2's `visibleAreas`, `startTab`.
- `StartViewSettings` props: `{ areas: { area: Area; tabs: SubTab[] }[] }`; a `Section` with a labelled `<select>`
  (label `startView.title`) whose options read `📒 Buchhaltung · Konten` (area text + ` · ` + sub-tab text), one
  per visible sub-tab, value = sub-tab key; changing it PUTs and then calls `refreshUser()`; a failure shows
  `startView.saveFailed`.

- [ ] **Step 1: Write the failing e2e** in `navigation.spec.ts`:
  - `the start view is the person's and applies after a reload`: set `Start view` to `💰 Budget · Budgets` in
    Settings → reload → `Budgets` current; `GET /me` (API) has `start_view: "budgets"`.
  - `a start view no longer visible falls back to Accounts`: parent A with second parent B sets `common` through the
    API; B loses access in the hub (`giveAccess(request, bId, false)` from `e2e/tests/helpers.ts`) → A logs in and lands on `Accounts`, no error alert.
  - `deep links beat the start view`: start view `wishes`; `/?asset=<id>` opens Purchases · Investments;
    `/?booking=<id>` opens Bookkeeping · Accounts with the booking open.

- [ ] **Step 2: Run** `cd e2e && npx playwright test tests/navigation.spec.ts` → the three new tests FAIL.

- [ ] **Step 3: Implement.** `Dashboard.tsx`: the first `activeTab` is `startTab(user.start_view, viewer)` and
  that area's `lastTab` starts there; a deep link overrides it as today. Settings renders `<StartViewSettings>`
  above `<HubSettings />`. `README.md`: name and the three areas in its intro.

- [ ] **Step 4: Run** `cd frontend && npm run lint && npm run build`; `cd e2e && npx playwright test`;
  `venv/bin/pytest -n auto -q` → all pass.

- [ ] **Step 5: Commit** `feat: each person chooses the start view`.
