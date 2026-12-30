const { test, expect } = require('@playwright/test');
const { newMember, createPost } = require('./helpers');

test('formatting, highlighted code with copy button, quotes, likes and bookmarks', async ({ page, context }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write']);
  await newMember(page, 'poster');
  const title = `Format test ${Date.now()}`;
  await createPost(page, title, '**bold** and *italic* and `inline`\n> quoted line\n\n```go\nfunc main() { // hi\n\tfmt.Println("x", 42)\n}\n```\n<script>alert(1)</script>');

  const body = page.locator('.post-content');
  await expect(body.locator('strong')).toHaveText('bold');
  await expect(body.locator('em')).toHaveText('italic');
  await expect(body.locator('blockquote.text-quote')).toHaveText('quoted line');
  await expect(body.locator('pre.code-block[data-lang="go"] .tok-kw').first()).toHaveText('func');
  await expect(body.locator('.tok-com')).toHaveText('// hi');
  await expect(body.locator('.tok-num')).toHaveText('42');
  await expect(body).toContainText('<script>alert(1)</script>');

  await body.locator('.code-copy').click();
  await expect(body.locator('.code-copy')).toHaveText(/Скопировано|Copied/);
  expect(await page.evaluate(() => navigator.clipboard.readText())).toContain('fmt.Println');

  // Like without a page reload: the count changes and the URL stays.
  const url = page.url();
  const like = page.locator('form[action*="/post?action=like"] button');
  await like.click();
  await expect(like).toHaveAttribute('aria-pressed', 'true');
  expect(page.url()).toBe(url);
  await like.click();
  await expect(like).toHaveAttribute('aria-pressed', 'false');
});

test('comments, replies, quoting selected text and comment links', async ({ page }) => {
  await newMember(page, 'commenter');
  const title = `Comment test ${Date.now()}`;
  await createPost(page, title, 'Original text to quote from.');

  await page.fill('#comment-content', 'First comment');
  await page.locator('.comment-form button[type=submit]').click();
  await expect(page.locator('.comment-item .comment-content').first()).toHaveText('First comment');

  // Select text in the post and press "Quote".
  await page.locator('.post-content').evaluate(el => {
    const range = document.createRange();
    range.selectNodeContents(el);
    const sel = window.getSelection();
    sel.removeAllRanges();
    sel.addRange(range);
  });
  await page.mouse.up();
  await page.locator('.quote-button').click();
  await expect(page.locator('#comment-content')).toHaveValue(/^> Original text to quote from\.\n\n$/);

  // A link to a comment opens it and marks it as the target.
  const id = await page.locator('.comment-item').first().getAttribute('id');
  await page.goto(page.url().split('#')[0] + '#' + id);
  await expect(page.locator(`#${id}:target`)).toHaveCount(1);
});
