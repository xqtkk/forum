const { test, expect } = require('@playwright/test');
const { newMember, PASSWORD } = require('./helpers');

// Chrome's virtual authenticator plays a phone or security key with a
// fingerprint, so the whole passkey flow runs without hardware.
test('add a passkey in settings and sign in with it', async ({ page, context }) => {
  const cdp = await context.newCDPSession(page);
  await cdp.send('WebAuthn.enable');
  await cdp.send('WebAuthn.addVirtualAuthenticator', {
    options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true },
  });
  await newMember(page, 'passkey');
  await page.goto('/settings#passkeys');
  await page.locator('[data-passkey-panel] summary').click();
  await page.fill('#passkey-name', 'Virtual key');
  await page.fill('#passkey-password', PASSWORD);
  await page.locator('[data-passkey-register] button[type=submit]').click();
  await expect(page).toHaveURL(/notice=passkey/);
  await expect(page.locator('.session-item', { hasText: 'Virtual key' })).toHaveCount(1);

  await page.locator('form[action="/logout"]').first().evaluate(f => f.requestSubmit()); await page.waitForURL(/localhost:4100\/$/);
  await page.goto('/login');
  await expect(page.locator('[data-passkey-login-box]')).toBeVisible();
  await page.locator('[data-passkey-login]').click();
  await expect(page).toHaveURL(/localhost:4100\/$/);
  await expect(page.locator('[data-notification-link]')).toBeVisible();
});
