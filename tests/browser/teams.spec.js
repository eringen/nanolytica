const { test, expect } = require('@playwright/test');
const { execFileSync, spawn } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

let fixture, origin, temp;
const root = path.resolve(__dirname, '../..');
test.beforeAll(async () => {
  test.setTimeout(60000);
  temp = fs.mkdtempSync(path.join(os.tmpdir(), 'nanolytica-teams-browser-'));
  const binary = path.join(temp, 'server.test');
  execFileSync('go', ['test', '-c', '-o', binary, '.'], { cwd: root });
  fixture = spawn(binary, ['-test.run=^TestTeamBrowserFixture$', '-test.timeout=180s'], {
    cwd: root, env: { ...process.env, NANOLYTICA_TEAM_BROWSER_FIXTURE: '1' }, stdio: ['ignore', 'pipe', 'pipe'],
  });
  origin = await new Promise((resolve, reject) => {
    let output = '';
    const timer = setTimeout(() => reject(new Error('Team fixture did not start: ' + output)), 30000);
    fixture.stdout.on('data', chunk => {
      output += chunk;
      const match = output.match(/TEAM_BROWSER_URL=(http:\/\/[^\s]+)/);
      if (match) { clearTimeout(timer); resolve(match[1]); }
    });
    fixture.stderr.on('data', chunk => { output += chunk; });
    fixture.on('exit', code => { clearTimeout(timer); reject(new Error(`Fixture exited ${code}: ${output}`)); });
  });
});
test.afterAll(async () => {
  if (fixture && fixture.exitCode === null) {
    const stopped = new Promise(resolve => fixture.once('exit', resolve));
    fixture.kill('SIGTERM');
    await stopped;
  }
  if (temp) fs.rmSync(temp, { recursive: true, force: true });
});

async function login(page, email) {
  await page.goto(origin + '/login');
  await page.locator('input[name=email]').fill(email);
  await page.locator('input[name=password]').fill('team-password-123');
  await page.locator('form[action="/login"] button[type=submit]').click();
  await expect(page).toHaveURL(/\/dashboard\//);
}

test('email invitation, read-only access, promotion, switching, and removal', async ({ browser }) => {
  test.setTimeout(90000);
  const ownerContext = await browser.newContext();
  const readerContext = await browser.newContext();
  const owner = await ownerContext.newPage();
  const reader = await readerContext.newPage();
  const errors = [];
  owner.on('pageerror', error => errors.push(error.message));
  reader.on('pageerror', error => errors.push(error.message));
  await login(owner, 'owner@teams.test');
  const teamID = await owner.locator('meta[name=team-id]').getAttribute('content');
  await owner.goto(origin + '/dashboard/team?team=' + teamID);
  await owner.getByLabel('Email address', { exact: true }).fill('reader@teams.test');
  await owner.getByRole('button', { name: 'Send invitation' }).click();
  await expect(owner.getByRole('status')).toHaveText('Invitation sent.');
  const { token } = await (await owner.request.get(origin + '/fixture/mail?email=reader@teams.test')).json();
  expect(token).toBeTruthy();
  await reader.goto(origin + '/invite?token=' + token);
  await reader.getByRole('link', { name: 'Sign in', exact: true }).click();
  await reader.locator('input[name=email]').fill('reader@teams.test');
  await reader.locator('input[name=password]').fill('team-password-123');
  await reader.locator('form[action="/login"] button[type=submit]').click();
  await expect(reader).toHaveURL(/\/invite\?token=/);
  await reader.getByRole('button', { name: 'Accept invitation' }).click();
  await expect(reader).toHaveURL(url => url.pathname === '/dashboard/' && url.searchParams.get('team') === teamID);
  await expect(reader.locator('.team-role')).toHaveText('Read only');
  await expect(reader.locator('#delete-site-btn')).toHaveCount(0);
  await expect(reader.getByText('Team analytics fixture')).toBeVisible();
  const fetched = [];
  reader.on('request', req => { if (req.url().includes('/dashboard/fragments/')) fetched.push(req.url()); });
  await reader.getByRole('button', { name: 'Setup', exact: true }).click();
  await expect(reader.getByText('Save tracking', { exact: true })).toHaveCount(0);
  await expect.poll(() => fetched.some(value => new URL(value).searchParams.get('team') === teamID)).toBe(true);
  const status = await reader.evaluate(async (team) => {
    const response = await fetch('/dashboard/api/sites?team=' + team, { method: 'POST', headers: { 'X-CSRF-Token': document.querySelector('meta[name=csrf-token]').content } });
    return response.status;
  }, teamID);
  expect(status).toBe(403);
  await reader.goto(origin + '/dashboard/team?team=' + teamID);
  await expect(reader.getByRole('button', { name: 'Send invitation' })).toHaveCount(0);
  const personalTeam = await reader.locator('#team-selector option').first().getAttribute('value');
  await reader.locator('#team-selector').selectOption(personalTeam);
  await expect(reader).toHaveURL(url => url.pathname === '/dashboard/' && url.searchParams.get('team') === personalTeam);
  await reader.locator('#team-selector').selectOption(teamID);
  await expect(reader).toHaveURL(url => url.pathname === '/dashboard/' && url.searchParams.get('team') === teamID);
  await owner.reload();
  const row = owner.locator('.team-row').filter({ hasText: 'reader@teams.test' });
  await row.getByRole('combobox').selectOption('full');
  await row.getByRole('button', { name: 'Save', exact: true }).click();
  await reader.reload();
  await expect(reader.locator('#delete-site-btn')).toHaveCount(1);
  for (const width of [390, 1280]) {
    await owner.setViewportSize({ width, height: 900 });
    await owner.evaluate(() => document.fonts.ready);
    if (width < 1280) await expect.poll(() => owner.locator('.dashboard-rail').evaluate(el => el.getBoundingClientRect().right)).toBeLessThanOrEqual(0);
    expect(await owner.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    await owner.screenshot({ path: test.info().outputPath(`team-${width}.png`), fullPage: true, animations: 'disabled' });
  }
  await owner.setViewportSize({ width: 1280, height: 900 });
  owner.once('dialog', dialog => dialog.accept());
  await owner.locator('.team-row').filter({ hasText: 'reader@teams.test' }).getByRole('button', { name: 'Remove', exact: true }).click();
  await reader.reload();
  await expect(reader.locator('body')).toContainText('no longer have access');
  expect(errors).toEqual([]);
  await ownerContext.close();
  await readerContext.close();
});

test('new invitee returns to the invitation after email-code signup', async ({ browser }) => {
  const context = await browser.newContext();
  const page = await context.newPage();
  await login(page, 'owner@teams.test');
  const teamID = await page.locator('meta[name=team-id]').getAttribute('content');
  await page.goto(origin + '/dashboard/team?team=' + teamID);
  await page.getByLabel('Email address', { exact: true }).fill('new@teams.test');
  await page.getByRole('button', { name: 'Send invitation' }).click();
  const { token } = await (await page.request.get(origin + '/fixture/mail?email=new@teams.test')).json();
  expect(token).toBeTruthy();
  const newContext = await browser.newContext();
  const invitee = await newContext.newPage();
  await invitee.goto(origin + '/invite?token=' + token);
  await invitee.getByRole('link', { name: 'Create account', exact: true }).click();
  await invitee.locator('input[name=full_name]').fill('New colleague');
  await invitee.locator('input[name=email]').fill('new@teams.test');
  await invitee.locator('input[name=password]').fill('team-password-123');
  await invitee.locator('input[name=password_confirm]').fill('team-password-123');
  await invitee.locator('form[action="/register"] button[type=submit]').click();
  await expect(invitee).toHaveURL(/\/register\/verify/);
  const { code } = await (await page.request.get(origin + '/fixture/mail?email=new@teams.test')).json();
  await invitee.locator('input[name=code]').fill(code);
  await invitee.locator('form[action="/register/verify"] button[type=submit]').click();
  await expect(invitee).toHaveURL(/\/invite\?token=/);
  await invitee.getByRole('button', { name: 'Accept invitation' }).click();
  await expect(invitee).toHaveURL(url => url.pathname === '/dashboard/' && url.searchParams.get('team') === teamID);
  await context.close();
  await newContext.close();
});
