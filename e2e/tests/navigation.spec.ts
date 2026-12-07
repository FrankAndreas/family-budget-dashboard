import { expect, test, type APIRequestContext, type Page } from '@playwright/test';
import { addToHub, call, giveAccess, hubLogin, login, newParent, setHubLanguage, tab, type Parent } from './helpers';

// Three areas instead of eight tabs (design 2026-12-07): Bookkeeping, Budget, Purchases, each with its sub-tabs

const areas = (page: Page) => page.getByRole('navigation', { name: 'Areas' }).and(page.locator(':visible'));
const row = (page: Page, area: string) => page.getByRole('navigation', { name: area, exact: true }).and(page.locator(':visible'));

async function twoParents(request: APIRequestContext): Promise<Parent> {
    const parent = await newParent(request);
    await addToHub(request, `${parent.name}b`, 'PARENT');
    return parent;
}

// A child with their own money (Jugendlohn), switched on by the parent
async function childWithAllowance(request: APIRequestContext): Promise<Parent> {
    const parent = await newParent(request);
    const name = `${parent.name}k`;
    await addToHub(request, name, 'CHILD');
    const people = await call(request, parent, 'GET', '/users');
    const kid = people.find((p: { username: string }) => p.username === name);
    await call(request, parent, 'PUT', `/users/${kid.id}`, { has_allowance: true });
    return hubLogin(request, name);
}

test('a parent sees three areas and their sub-tabs', async ({ page, request }) => {
    const errors = await login(page, await twoParents(request));
    await expect(areas(page).getByRole('button')).toHaveText(['📒 Bookkeeping', '💰 Budget', '🛒 Purchases']);
    await expect(page).toHaveTitle('Accounts · Family Finances');
    await expect(row(page, 'Bookkeeping').getByRole('button')).toHaveText(['Accounts', 'Analytics', 'Common']);
    await areas(page).getByRole('button', { name: '💰 Budget' }).click();
    await expect(row(page, 'Budget').getByRole('button')).toHaveText(['Budgets', 'Yearly bills']);
    await areas(page).getByRole('button', { name: '🛒 Purchases' }).click();
    await expect(row(page, 'Purchases').getByRole('button')).toHaveText(['Wishes', 'Investments']);
    expect(errors).toEqual([]);
});

test('a child with Jugendlohn sees no parent sub-tabs and no single-tab rows', async ({ page, request }) => {
    // No console check: the dashboard asks for /splits and /assets, which are the parents' (403), already before
    // this change
    await login(page, await childWithAllowance(request));
    await expect(row(page, 'Bookkeeping').getByRole('button')).toHaveText(['Accounts', 'Analytics']);
    await areas(page).getByRole('button', { name: '💰 Budget' }).click();
    await expect(page).toHaveTitle('Budgets · Family Finances');
    await expect(row(page, 'Budget')).toHaveCount(0);
    await areas(page).getByRole('button', { name: '🛒 Purchases' }).click();
    await expect(page).toHaveTitle('Wishes · Family Finances');
    await expect(row(page, 'Purchases')).toHaveCount(0);
    for (const name of ['Common', 'Yearly bills', 'Investments']) {
        await expect(page.getByRole('button', { name, exact: true })).toHaveCount(0);
    }
});

test('each area remembers its sub-tab', async ({ page, request }) => {
    await login(page, await newParent(request));
    await tab(page, 'Analytics');
    await areas(page).getByRole('button', { name: '💰 Budget' }).click();
    await areas(page).getByRole('button', { name: '📒 Bookkeeping' }).click();
    await expect(row(page, 'Bookkeeping').getByRole('button', { name: 'Analytics' })).toHaveAttribute('aria-current', 'page');
    await expect(page).toHaveTitle('Analytics · Family Finances');
});

test('settings open from the gear', async ({ page, request }) => {
    await login(page, await newParent(request));
    await page.getByRole('button', { name: 'Settings', exact: true }).click();
    await expect(page.getByRole('heading', { name: 'Data Management' })).toBeVisible();
    await expect(page).toHaveTitle('Settings · Family Finances');
    await expect(areas(page).locator('[aria-current]')).toHaveCount(0);
});

const current = (page: Page, area: string, name: string) =>
    expect(row(page, area).getByRole('button', { name, exact: true })).toHaveAttribute('aria-current', 'page');

test('the start view is the person\'s and applies after a reload', async ({ page, request }) => {
    const parent = await newParent(request);
    const errors = await login(page, parent);
    await tab(page, 'Settings');
    await page.getByRole('combobox', { name: 'Start view' }).selectOption({ label: '💰 Budget · Budgets' });
    await expect.poll(async () => (await call(request, parent, 'GET', '/me')).start_view).toBe('budgets');
    // Choosing it doesn't leave Settings
    await expect(page).toHaveTitle('Settings · Family Finances');
    await page.reload();
    await expect(page).toHaveTitle('Budgets · Family Finances');
    await expect(areas(page).getByRole('button', { name: '💰 Budget' })).toHaveAttribute('aria-current', 'page');
    await current(page, 'Budget', 'Budgets');
    expect(errors).toEqual([]);
});

test('Common as start view waits for the family, and falls back to Accounts without a second parent', async ({ page, request }) => {
    const parent = await newParent(request);
    const second = await addToHub(request, `${parent.name}b`, 'PARENT');
    await call(request, parent, 'PUT', '/me/start-view', { start_view: 'common' });
    const errors = await login(page, parent);
    await expect(page).toHaveTitle('Common · Family Finances');
    await current(page, 'Bookkeeping', 'Common');

    await giveAccess(request, second, false);
    await page.reload();
    await expect(page.getByRole('button', { name: 'Common', exact: true })).toHaveCount(0);
    await expect(page).toHaveTitle('Accounts · Family Finances');
    await current(page, 'Bookkeeping', 'Accounts');
    await expect(page.getByRole('alert')).toHaveCount(0);
    expect(errors).toEqual([]);
});

test('links from the inventory beat the start view', async ({ page, request }) => {
    const parent = await newParent(request);
    const me = (await call(request, parent, 'GET', '/me')).id;
    await call(request, parent, 'PUT', '/me/start-view', { start_view: 'wishes' });
    const asset = await call(request, parent, 'POST', '/assets',
        { owner_id: me, name: 'Muster-Velo', price: 900, purchase_date: '2026-01-10', lifespan_years: 8 });
    const account = await call(request, parent, 'POST', '/accounts', { name: 'Haushalt', type: 'BANK' });
    const categories = await call(request, parent, 'GET', '/categories');
    const groceries = categories.find((c: { name: string }) => c.name === 'Groceries').id;
    const booking = await call(request, parent, 'POST', '/transactions', {
        account_id: account.id, date: '2026-09-03T12:00:00Z', description: 'Muster Laden',
        items: [{ name: 'Brot', amount: 50, category_id: groceries }],
    });
    const errors = await login(page, parent);
    await expect(page).toHaveTitle('Wishes · Family Finances');

    await page.goto(`/?asset=${asset.id}`);
    await expect(page.getByRole('heading', { name: 'Muster-Velo' })).toBeInViewport();
    await expect(page).toHaveTitle('Investments · Family Finances');
    await current(page, 'Purchases', 'Investments');

    await page.goto(`/?booking=${booking.id}`);
    await expect(page.getByText('Brot')).toBeVisible();
    await expect(page).toHaveTitle('Accounts · Family Finances');
    await current(page, 'Bookkeeping', 'Accounts');
    expect(errors).toEqual([]);
});

test.describe('on a phone', () => {
    test.use({ viewport: { width: 390, height: 844 }, hasTouch: true });

    test('the areas are at the bottom', async ({ page, request }) => {
        await login(page, await twoParents(request));
        const bar = areas(page);
        await expect(bar).toBeInViewport();
        const box = (await bar.boundingBox())!;
        expect(box.y + box.height).toBeGreaterThan(830);
        await expect(bar.getByRole('button')).toHaveCount(3);
        await expect(page.getByRole('button', { name: 'More tabs' })).toHaveCount(0);
        await tab(page, 'Common');
        await expect(page.getByRole('heading', { name: 'Common budget' })).toBeVisible();
        expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
    });
});

// German is the longer language: the header and the sub-tab row must fit small phones too (final review 2026-12-07)
for (const width of [390, 360]) test.describe(`in German at ${width} px`, () => {
    test.use({ viewport: { width, height: 800 }, hasTouch: true });

    test('the header and the sub-tab row fit', async ({ page, request }) => {
        const parent = await twoParents(request);
        await setHubLanguage(request, parent, 'de');
        await login(page, parent);
        const subTabs = row(page, 'Buchhaltung').getByRole('button');
        await expect(subTabs).toHaveText(['Konten', 'Auswertungen', 'Gemeinsam']);
        for (const button of await subTabs.all()) {
            const box = (await button.boundingBox())!;
            expect(box.x).toBeGreaterThanOrEqual(0);
            expect(box.x + box.width).toBeLessThanOrEqual(width);
            // The whole label is shown, not cut off
            expect(await button.evaluate(b => b.scrollWidth <= b.clientWidth)).toBe(true);
        }
        const header = page.locator('header');
        expect((await header.boundingBox())!.height).toBeLessThan(80);
        for (const name of ['Einstellungen', 'Abmelden']) {
            const box = (await header.getByRole('button', { name, exact: true }).boundingBox())!;
            expect(box.x + box.width).toBeLessThanOrEqual(width);
        }
        expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
    });
});
