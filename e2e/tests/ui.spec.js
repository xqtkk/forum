const { test, expect } = require('@playwright/test');
const { newMember, createPost } = require('./helpers');

test('language switch and theme survive a reload', async ({ page }) => {
  await page.goto('/');
  const lang = await page.locator('html').getAttribute('lang');
  await page.locator('a.lang-switch').first().click();
  await expect(page.locator('html')).not.toHaveAttribute('lang', lang);
  await page.locator('a.lang-switch').first().click();
  await expect(page.locator('html')).toHaveAttribute('lang', lang);

  const before = await page.locator('html').getAttribute('data-theme');
  await page.locator('[data-theme-toggle]').first().click();
  const after = await page.locator('html').getAttribute('data-theme');
  expect(after).not.toBe(before);
  await page.reload();
  await expect(page.locator('html')).toHaveAttribute('data-theme', after);
});

test('keyboard shortcuts and the back-to-top button', async ({ page }) => {
  await newMember(page, 'keys');
  await page.goto('/');
  await page.keyboard.press('?');
  await expect(page.locator('dialog.shortcuts-dialog')).toBeVisible();
  await page.keyboard.press('Escape');
  await page.keyboard.press('/');
  await expect(page.locator('input[name=q]').first()).toBeFocused();
  await page.locator('input[name=q]').first().blur();
  await page.keyboard.press('n');
  await expect(page).toHaveURL(/\/create-post/);

  // A long page shows the button after scrolling.
  await page.goto('/');
  await page.evaluate(() => { document.body.style.minHeight = '5000px'; window.scrollTo(0, 2000); });
  await expect(page.locator('.back-to-top')).toBeVisible();
  await page.locator('.back-to-top').click();
  await expect.poll(() => page.evaluate(() => window.scrollY)).toBeLessThan(50);
});

test('phone width: no sideways scrolling on main pages', async ({ browser }) => {
  const context = await browser.newContext({ viewport: { width: 375, height: 740 }, isMobile: true, hasTouch: true });
  const page = await context.newPage();
  await newMember(page, 'phone');
  const post = await createPost(page, `Mobile test ${Date.now()}`, 'Short text');
  for (const url of ['/', post, '/settings', '/notifications', '/messages', '/login']) {
    await page.goto(url);
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
    expect(overflow, `sideways scroll on ${url}`).toBeLessThanOrEqual(1);
  }
  await page.screenshot({ path: test.info().outputPath('mobile-post.png'), fullPage: true });
  await context.close();
});

test('print version hides the header and buttons', async ({ page }) => {
  await newMember(page, 'printer');
  await createPost(page, `Print test ${Date.now()}`, 'Printable text https://example.com');
  await page.emulateMedia({ media: 'print' });
  await expect(page.locator('body > .site-header')).toBeHidden();
  await expect(page.locator('.post-content')).toBeVisible();
});

test('error page for a missing post', async ({ page }) => {
  const response = await page.goto('/post?id=999999');
  expect(response.status()).toBe(404);
  await expect(page.locator('body > .site-header, main')).not.toHaveCount(0);
});
