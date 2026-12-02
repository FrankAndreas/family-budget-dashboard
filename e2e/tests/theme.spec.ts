import { expect, test } from '@playwright/test';
import { answerConfirmsYourself, appConfirm, call, login, newParent, tab } from './helpers';

// Themes (family-hub design 2026-11-28): the family look from family-hub-theme, with the person's theme from the hub
test('the page loads theme-init.js', async ({ request }) => {
    const response = await request.get('http://localhost:3100/theme-init.js');
    expect(response.status()).toBe(200);
    expect(response.headers()['content-type']).toContain('javascript');
    expect(await response.text()).toContain('family-theme');
});

test('the person theme is applied after login', async ({ page, request }) => {
    const parent = await newParent(request);
    // A static file of the app's origin: '/' without a login goes on to the hub's login at once
    await page.goto('/theme-init.js');
    await page.evaluate(() => localStorage.removeItem('family-theme'));
    const errors = await login(page, parent);
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'aurora');
    // Applied from who is logged in (written to storage), not only from the last page load
    await expect.poll(() => page.evaluate(() => localStorage.getItem('family-theme'))).toBe('aurora');
    const blur = await page.locator('.glass-card').first().evaluate(e => getComputedStyle(e).backdropFilter);
    expect(blur).toContain('blur');
    expect(errors).toEqual([]);
});

// Dialogs on the theme's translucent surface blur what is behind them, so no page text shows through
test('the confirm dialog covers the page', async ({ page, request }) => {
    const parent = await newParent(request);
    await call(request, parent, 'POST', '/accounts', { name: 'Bank', type: 'BANK' });
    await login(page, parent);
    await answerConfirmsYourself(page);
    await page.getByRole('button', { name: 'Delete', exact: true }).first().click();
    const blur = await appConfirm(page).evaluate(e => getComputedStyle(e).backdropFilter);
    expect(blur).toContain('blur');
});

// A short hub outage must not reset a person's look to the default (only a logout or no access does)
test('a hub outage keeps the theme', async ({ page, request }) => {
    let down = false;
    await page.route('**/api/v1/me', async route => {
        if (down) return route.fulfill({ status: 503, json: { code: 'hub_unavailable', detail: 'hub_unavailable' } });
        const response = await route.fetch();
        await route.fulfill({ response, json: { ...(await response.json()), theme: 'pastel' } });
    });
    await login(page, await newParent(request));
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'pastel');
    down = true;
    await page.reload();
    await expect(page.getByRole('heading', { level: 1 }).or(page.getByRole('alert')).first()).toBeVisible();
    await page.waitForTimeout(500);
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'pastel');
});

// The chart's legend names are text: in the theme's ink, not in the series' light colours (unreadable on white)
test('the chart legend is readable in the light themes', async ({ page, request }) => {
    const parent = await newParent(request);
    const account = await call(request, parent, 'POST', '/accounts', { name: 'Haushalt', type: 'BANK' });
    const categories = await call(request, parent, 'GET', '/categories');
    const salary = categories.find((c: { name: string }) => c.name === 'Salary').id;
    await call(request, parent, 'POST', '/transactions', { account_id: account.id, category_id: salary, amount: 5000, description: 'Salary' });
    await page.route('**/api/v1/me', async route => {
        if (route.request().method() !== 'GET') return route.fallback();
        const response = await route.fetch();
        await route.fulfill({ response, json: { ...(await response.json()), theme: 'light' } });
    });
    await login(page, parent);
    await tab(page, 'Analytics');
    const name = page.locator('.recharts-legend-item-text').first();
    await expect(name).toBeVisible();
    const [color, ink] = await name.evaluate(e => {
        const probe = document.createElement('span');
        probe.style.color = 'var(--fh-ink)';
        document.body.append(probe);
        // The element that holds the text (Recharts wraps a formatter's span in its own coloured one)
        const text = e.querySelector('span') ?? e;
        const found = [getComputedStyle(text).color, getComputedStyle(probe).color];
        probe.remove();
        return found;
    });
    expect(color).toBe(ink);
});

// The chart's tooltip values are text too: in the theme's ink, not the series' light colours (review 2026-11-29)
test('the chart tooltip is readable in the light themes', async ({ page, request }) => {
    const parent = await newParent(request);
    const account = await call(request, parent, 'POST', '/accounts', { name: 'Haushalt', type: 'BANK' });
    const categories = await call(request, parent, 'GET', '/categories');
    const salary = categories.find((c: { name: string }) => c.name === 'Salary').id;
    await call(request, parent, 'POST', '/transactions', { account_id: account.id, category_id: salary, amount: 5000, description: 'Salary' });
    await page.route('**/api/v1/me', async route => {
        if (route.request().method() !== 'GET') return route.fallback();
        const response = await route.fetch();
        await route.fulfill({ response, json: { ...(await response.json()), theme: 'light' } });
    });
    await login(page, parent);
    await tab(page, 'Analytics');
    await page.locator('.recharts-bar-rectangle').first().hover();
    const item = page.locator('.recharts-tooltip-item').first();
    await expect(item).toBeVisible();
    const [color, ink] = await item.evaluate(e => {
        const probe = document.createElement('span');
        probe.style.color = 'var(--fh-ink)';
        document.body.append(probe);
        const found = [getComputedStyle(e).color, getComputedStyle(probe).color];
        probe.remove();
        return found;
    });
    expect(color).toBe(ink);
});

// The phone's browser bar takes the theme's page colour, after the login and from the first paint of the next load
test("the phone's browser bar has the theme's colour", async ({ page, request }) => {
    await page.route('**/api/v1/me', async route => {
        const response = await route.fetch();
        await route.fulfill({ response, json: { ...(await response.json()), theme: 'pastel' } });
    });
    const errors = await login(page, await newParent(request));
    const bar = page.locator('meta[name="theme-color"]');
    await expect(bar).toHaveAttribute('content', '#fbf7f1');
    await page.reload();
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'pastel');
    await expect(bar).toHaveAttribute('content', '#fbf7f1');
    expect(errors).toEqual([]);
});
