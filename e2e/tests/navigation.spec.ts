import { expect, test, type APIRequestContext, type Page } from '@playwright/test';
import { addToHub, call, hubLogin, login, newParent, tab, type Parent } from './helpers';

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
