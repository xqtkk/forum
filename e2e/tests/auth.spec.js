const { test, expect } = require('@playwright/test');
const { PASSWORD, uniqueName, register, login } = require('./helpers');

test('registration, wrong password, sign-in, device list and sign-out', async ({ page }) => {
  const name = uniqueName('auth');
  await register(page, name);

  // A weak password is refused and the typed name stays in the form.
  await page.goto('/register');
  await page.fill('input[name=email]', `weak_${name}@example.test`);
  await page.fill('input[name=username]', `w${name}`.slice(0, 20));
  await page.fill('input[name=password]', 'short');
  await page.locator('form:has(input[name=username]) button[type=submit]').click();
  await expect(page.locator('.form-error:visible').first()).toBeVisible();
  await expect(page.locator('input[name=username]')).toHaveValue(`w${name}`.slice(0, 20));

  // Wrong password: an error, still on the login page.
  await page.goto('/login');
  await page.fill('input[name=email]', `${name}@example.test`);
  await page.fill('input[name=password]', 'Wrong-Pass9!');
  await page.locator('form[action="/login"] button[type=submit]').click();
  await expect(page.locator('.form-error:visible').first()).toBeVisible();

  // "Show password" reveals the text.
  await page.fill('input[name=password]', PASSWORD);
  await page.locator('[data-password-toggle]').click();
  await expect(page.locator('input[name=password]')).toHaveAttribute('type', 'text');

  await login(page, `${name}@example.test`);
  await expect(page.locator('[data-notification-link]')).toBeVisible();

  // Settings list this browser as the current sign-in.
  await page.goto('/settings');
  await expect(page.locator('#sessions')).toBeVisible();
  await expect(page.locator('.session-item.current')).toHaveCount(1);

  // Sign out.
  await page.locator('form[action="/logout"]').first().evaluate(f => f.requestSubmit()); await page.waitForURL(/localhost:4100\/$/);
  await expect(page.locator('[data-notification-link]')).toHaveCount(0);
});

test('a second browser shows up in the list and can be signed out from the first', async ({ browser }) => {
  const a = await browser.newContext();
  const b = await browser.newContext();
  const pageA = await a.newPage();
  const pageB = await b.newPage();
  const name = uniqueName('two');
  await register(pageA, name);
  await login(pageA, `${name}@example.test`);
  await login(pageB, `${name}@example.test`);
  await pageA.goto('/settings');
  await expect(pageA.locator('.session-item')).toHaveCount(2);
  pageA.on('dialog', d => d.accept());
  await pageA.locator('.session-item:not(.current) form button').click();
  await expect(pageA.locator('.session-item')).toHaveCount(1);
  await pageB.goto('/settings');
  await expect(pageB).toHaveURL(/\/login/);
  await a.close();
  await b.close();
});
