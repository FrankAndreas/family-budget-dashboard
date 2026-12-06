import { expect, test } from '@playwright/test';
import { call, login, newParent } from './helpers';

// Links from the household inventory (/?booking=<id>, /?asset=<id>) and its button. The e2e setup has no
// INVENTORY_URL: the connection is off
test('deep link opens the booking', async ({ page, request }) => {
    const parent = await newParent(request);
    const first = await call(request, parent, 'POST', '/accounts', { name: 'Erstes', type: 'BANK' });
    const second = await call(request, parent, 'POST', '/accounts', { name: 'Zweites', type: 'BANK' });
    const categories = await call(request, parent, 'GET', '/categories');
    const groceries = categories.find((c: { name: string }) => c.name === 'Groceries').id;
    await call(request, parent, 'POST', '/transactions', {
        account_id: first.id, date: '2026-09-01T12:00:00Z', description: 'Kiosk', amount: 10, category_id: groceries,
    });
    const booking = await call(request, parent, 'POST', '/transactions', {
        account_id: second.id, date: '2026-09-03T12:00:00Z', description: 'Muster Laden',
        items: [{ name: 'Brot', amount: 50, category_id: groceries }, { name: 'Käse', amount: 34.3, category_id: groceries }],
    });

    const errors = await login(page, parent);
    await page.goto(`/?booking=${booking.id}`);
    // Its account is selected and its details are open
    await expect(page.getByText('Muster Laden')).toBeVisible();
    await expect(page.getByText('Brot')).toBeVisible();
    await expect(page.getByText('Kiosk')).toHaveCount(0);
    // The link is read once and taken off the address
    await expect(page).toHaveURL(/\/$/);
    // No INVENTORY_URL: no button
    await expect(page.getByRole('link', { name: /inventar|inventory/i })).toHaveCount(0);
    expect(errors).toEqual([]);
});

test('deep link opens the investments tab at the card', async ({ page, request }) => {
    const parent = await newParent(request);
    const me = (await call(request, parent, 'GET', '/me')).id;
    const asset = await call(request, parent, 'POST', '/assets',
        { owner_id: me, name: 'Muster-Kühlschrank', price: 900, purchase_date: '2026-01-10', lifespan_years: 12 });
    const errors = await login(page, parent);
    await page.goto(`/?asset=${asset.id}`);
    await expect(page.getByRole('heading', { name: 'Muster-Kühlschrank' })).toBeInViewport();
    await expect(page).toHaveURL(/\/$/);
    expect(errors).toEqual([]);
});

// Every purchase can be expanded, also a plain one (the inventory button is in its details)
test('a plain expense can be expanded, and a deep link opens it', async ({ page, request }) => {
    const parent = await newParent(request);
    const account = await call(request, parent, 'POST', '/accounts', { name: 'Konto', type: 'BANK' });
    const categories = await call(request, parent, 'GET', '/categories');
    const groceries = categories.find((c: { name: string }) => c.name === 'Groceries').id;
    const book = (description: string, date: string) => call(request, parent, 'POST', '/transactions',
        { account_id: account.id, date, description, amount: 12, category_id: groceries });
    await book('Kiosk Nord', '2026-09-02T12:00:00Z');
    const other = await book('Kiosk Süd', '2026-09-01T12:00:00Z');

    const errors = await login(page, parent);
    const more = (name: string) => page.locator('div', { hasText: name }).getByRole('button', { name: 'details' }).last();
    await expect(page.getByText('Kiosk Nord')).toBeVisible();
    const toggle = more('Kiosk Nord');
    await expect(toggle).toHaveAttribute('aria-expanded', 'false');
    await toggle.click();
    await expect(toggle).toHaveAttribute('aria-expanded', 'true');
    // No INVENTORY_URL: nothing in the details
    await expect(page.getByRole('link', { name: /inventar|inventory/i })).toHaveCount(0);

    await page.goto(`/?booking=${other.id}`);
    await expect(page.getByText('Kiosk Süd')).toBeVisible();
    await expect(more('Kiosk Süd')).toHaveAttribute('aria-expanded', 'true');
    expect(errors).toEqual([]);
});

test('deep link to a missing booking', async ({ page, request }) => {
    const parent = await newParent(request);
    const errors = await login(page, parent);
    await page.goto('/?booking=does-not-exist');
    await expect(page.getByRole('alert')).toContainText('Booking not found');
    await page.goto('/?asset=does-not-exist');
    await expect(page.getByRole('alert')).toContainText('Investment not found');
    // 404s are expected here
    expect(errors.filter(e => !e.includes('404'))).toEqual([]);
});
