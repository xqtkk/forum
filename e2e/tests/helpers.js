// Shared steps for the browser tests.
const fs = require('fs');
const path = require('path');
const { expect } = require('@playwright/test');

const PASSWORD = 'Testing-Pass9!';
let counter = 0;

/** A unique, valid username for this run. */
function uniqueName(prefix) {
  counter += 1;
  return `${prefix}_${Date.now().toString(36)}${counter}`.slice(0, 20);
}

async function register(page, name) {
  await page.goto('/register');
  await page.fill('input[name=email]', `${name}@example.test`);
  await page.fill('input[name=username]', name);
  await page.fill('input[name=password]', PASSWORD);
  await page.locator('form[action="/register"] button[type=submit], form:has(input[name=username]) button[type=submit]').first().click();
  await expect(page).toHaveURL(/\/login/);
}

async function login(page, email, password = PASSWORD) {
  await page.goto('/login');
  await page.fill('input[name=email]', email);
  await page.fill('input[name=password]', password);
  await page.locator('form[action="/login"] button[type=submit]').click();
  await expect(page).toHaveURL(/localhost:4100\/$/);
}

/** Registers and signs in a new member; returns their name. */
async function newMember(page, prefix = 'user') {
  const name = uniqueName(prefix);
  await register(page, name);
  await login(page, `${name}@example.test`);
  return name;
}

/** The development administrator the server created at start. */
function adminCredentials() {
  const text = fs.readFileSync(path.join(__dirname, '..', '..', '.local', 'dev-admin.txt'), 'utf8');
  return { email: text.match(/Email: (.+)/)[1].trim(), password: text.match(/Password: (.+)/)[1].trim() };
}

/** Creates a post and opens it; returns its page URL. */
async function createPost(page, title, content) {
  await page.goto('/create-post');
  await page.fill('input[name=title]', title);
  await page.fill('textarea[name=content]', content);
  await page.locator('input[name=category_ids]').first().check({ force: true });
  await page.locator('form:has(input[name=title]) button[type=submit]').first().click();
  await page.goto('/');
  await page.getByRole('link', { name: title, exact: true }).first().click();
  await expect(page).toHaveURL(/\/post\?id=\d+/);
  return page.url();
}

module.exports = { PASSWORD, uniqueName, register, login, newMember, adminCredentials, createPost };
