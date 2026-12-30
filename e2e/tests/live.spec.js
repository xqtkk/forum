const { test, expect } = require('@playwright/test');
const { newMember, createPost } = require('./helpers');

test('a new comment rings the bell and the tab title without a reload', async ({ browser }) => {
  const author = await (await browser.newContext()).newPage();
  const reader = await (await browser.newContext()).newPage();
  await newMember(author, 'owner');
  const post = await createPost(author, `Live test ${Date.now()}`, 'Waiting for comments');
  await author.goto('/');
  await newMember(reader, 'visitor');
  await reader.goto(post);
  await reader.fill('#comment-content', 'Hello from another browser');
  await reader.locator('.comment-form button[type=submit]').click();

  await expect(author.locator('[data-notification-count]').first()).toHaveText('1', { timeout: 20_000 });
  await expect(author).toHaveTitle(/^\(1\) /);
});

test('private messages arrive without a reload', async ({ browser }) => {
  const a = await (await browser.newContext()).newPage();
  const b = await (await browser.newContext()).newPage();
  const nameA = await newMember(a, 'alice');
  await newMember(b, 'bob');
  // Bob finds Alice through her post's author link.
  const post = await createPost(a, `DM test ${Date.now()}`, 'Write to me');
  await b.goto(post);
  const href = await b.locator('.post-meta a[href^="/profile?id="], a.author-link[href^="/profile?id="], a[href^="/profile?id="]').filter({ hasText: nameA }).first().getAttribute('href');
  const id = href.match(/id=(\d+)/)[1];
  await b.goto(`/messages?with=${id}`);
  const bobURL = b.url();
  // Alice opens the conversation with Bob from her side.
  await b.fill('#message-body', 'first message');
  await b.locator('.message-form button[type=submit]').click();
  await a.goto('/messages');
  await a.locator('a[href*="/messages?with="]').first().click();
  await expect(a.locator('.message-body').last()).toHaveText('first message');
  await b.goto(bobURL);
  await b.fill('#message-body', 'second, live');
  await b.locator('.message-form button[type=submit]').click();
  await expect(a.locator('.message-body').last()).toHaveText('second, live', { timeout: 20_000 });
});
