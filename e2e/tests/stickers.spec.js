const { test, expect } = require('@playwright/test');
const { newMember, createPost, login, adminCredentials } = require('./helpers');

test('sticker picker: send at once, or attach below text and remove', async ({ page }) => {
  await newMember(page, 'sticker');
  await createPost(page, `Sticker test ${Date.now()}`, 'Answer with a sticker');

  const form = page.locator('.comment-form');
  await form.locator('[data-sticker-toggle]').click();
  await expect(form.locator('.sticker-picker')).toBeVisible();
  await expect(form.locator('.sticker-choice')).toHaveCount(16);
  await form.locator('.sticker-choice[data-sticker="b:fire"]').click();
  await expect(page.locator('.comment-item img.comment-sticker[src="/static/stickers/fire.svg"]')).toHaveCount(1);

  // Text first: the sticker is attached and can be removed again.
  await page.fill('#comment-content', 'Nice!');
  await page.locator('.comment-form [data-sticker-toggle]').click();
  await page.locator('.comment-form .sticker-choice[data-sticker="b:heart"]').click();
  await expect(page.locator('.comment-form [data-sticker-preview]')).toBeVisible();
  await page.locator('.comment-form [data-sticker-clear]').click();
  await expect(page.locator('.comment-form [data-sticker-preview]')).toBeHidden();
  await page.locator('.comment-form .sticker-toggle').click();
  await page.locator('.comment-form .sticker-choice[data-sticker="b:party"]').click();
  await page.locator('.comment-form button[type=submit]').click();
  const last = page.locator('.comment-item').last();
  await expect(last.locator('img.comment-sticker[src="/static/stickers/party.svg"]')).toHaveCount(1);
  await expect(last.locator('.comment-content')).toHaveText('Nice!');
});

test('the administrator uploads a sticker pack that members can use', async ({ page, browser }) => {
  const admin = adminCredentials();
  await login(page, admin.email, admin.password);
  await page.goto('/stickers');
  const packName = `Pack ${Date.now()}`.slice(0, 40);
  await page.fill('#pack-name', packName);
  await page.locator('form:has(#pack-name) button[type=submit]').click();
  const pack = page.locator('.sticker-pack-admin', { hasText: packName });
  await expect(pack).toBeVisible();
  // A tiny transparent PNG.
  const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==', 'base64');
  await pack.locator('input[type=file]').setInputFiles({ name: 'tiny_dot.png', mimeType: 'image/png', buffer: png });
  await pack.locator('button.primary').click();
  await expect(page.locator('.sticker-pack-admin', { hasText: packName }).locator('figcaption')).toHaveText('tiny dot');

  const member = await (await browser.newContext()).newPage();
  await newMember(member, 'packfan');
  await createPost(member, `Pack test ${Date.now()}`, 'x');
  await member.locator('.comment-form [data-sticker-toggle]').click();
  await member.locator('.comment-form .sticker-tab', { hasText: packName }).click();
  await member.locator('.comment-form .sticker-grid:not([hidden]) .sticker-choice').first().click();
  await expect(member.locator('.comment-item img.comment-sticker[src^="/uploads/"]')).toHaveCount(1);
});
