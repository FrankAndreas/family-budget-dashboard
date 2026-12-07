# Familienfinanzen: three areas instead of eight tabs

Design agreed with the user on 2026-12-07 (short design: a navigation change, no new data).

## Intent

The app has grown beyond a budget: eight tabs side by side (Accounts, Budgets, Common, Investments, Yearly bills,
Wishes, Analytics, Settings). The user thinks of it as three questions about the same money:

- **Buchhaltung**: what did we spend?
- **Budget**: what should we spend?
- **Anschaffungen**: what do we want to spend in future?

The app should be organised by those three questions, so it becomes more intuitive, and it gets a name that fits all
three: **Familienfinanzen**.

## Goals

- Three areas, each with its own sub-tabs; Settings is a gear in the header, not a tab.
- A start view per person (a setting, the same on every device).
- The name "Familienfinanzen" / "Family Finances" where people see the app's name.

## Non-goals

- No split into several apps. The three questions share the bookings, the privacy rules and the parents' settlement;
  three apps would copy the rules and query each other all the time (decided in the conversation).
- No rename of the repo, the containers, `budget.local.<domain>`, the API paths or the export format.
- No change to who sees what. Each sub-tab shows exactly what its tab showed before, to the same people.

## Anti-goals

- A sub-tab someone could open before is no longer reachable, or one they couldn't see appears.
- The app opens somewhere unpredictable (for example on the phone where the computer was left).
- Links from the household inventory stop working.

## Approaches

- **Three apps** (Budget, Buchhaltung, Anschaffungen): rejected, see Non-goals.
- **One tab row, grouped with dividers**: little change, but still eight tabs and the "More" menu on the phone.
- **Three areas with sub-tabs** (chosen by the user): the structure follows the three questions; the phone bar has
  three buttons and no "More".

## The design

| Area | Sub-tabs (parent with a second parent) | A child with Jugendlohn |
|---|---|---|
| 📒 Buchhaltung / Bookkeeping | Konten · Auswertungen · Gemeinsam | Konten · Auswertungen |
| 💰 Budget | Budgets · Jahresrechnungen | Budgets |
| 🛒 Anschaffungen / Purchases | Wünsche · Investitionen | Wünsche |
| ⚙️ (gear in the header) | Einstellungen | Einstellungen |

- Sub-tabs exist under the same conditions as today's tabs: Gemeinsam for a parent once a second parent exists;
  Investitionen and Jahresrechnungen for parents.
- An area with only one sub-tab for this person shows no sub-tab row.
- The former tab "📦 Anschaffungen" is the sub-tab **Investitionen** ("Investments"); 📦 now belongs to the
  household inventory. Sub-tabs carry no icon; the areas do.
- **Computer and tablet:** the area row at the top, the sub-tab row below it.
- **Phone:** the bar at the bottom holds the three areas (no "More"); the sub-tab row is a switch at the top.
- **Remembering:** each area remembers its last sub-tab while the page is open: Budget → Bookkeeping lands on
  the sub-tab you left there. After a reload the start view applies again.
- **Start view:** a new setting per person (stored with the person, so the same on every device): one of the
  sub-tabs they can see. Default **Buchhaltung · Konten**, as today. A start view they can no longer see (the second
  parent left the hub) falls back to the default.
- **Settings** opens from the gear; it isn't part of any area, and the area row shows no area as current there.
- **Links from the inventory** keep working: `/?booking=` opens Buchhaltung · Konten with the booking open,
  `/?asset=` opens Anschaffungen · Investitionen.
- **Name:** "Familienfinanzen" (de) and "Family Finances" (en) in the header, the browser tab ("Konten ·
  Familienfinanzen") and `index.html`. The hub tile is renamed by the user in the hub.
- Dependent children (no Jugendlohn) keep their own cost page; nothing changes for them.

## Left to the builder

Component split, the exact look of the sub-tab switch within the existing design (glass cards, accent colours,
three themes), and how the tests navigate.
