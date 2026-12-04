const { test, expect } = require('@playwright/test');
const { spawn, execFileSync } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const net = require('node:net');

let temp, server, origin, output = '';
test.beforeAll(async () => {
  test.setTimeout(90000);
  temp = fs.mkdtempSync(path.join(os.tmpdir(), 'nanolytica-selfhost-'));
  const binary = path.join(temp, 'nanolytica');
  execFileSync('go', ['build', '-tags=embed', '-o', binary, '.']);
  const listener = net.createServer();
  await new Promise(resolve => listener.listen(0, '127.0.0.1', resolve));
  const port = listener.address().port;
  await new Promise(resolve => listener.close(resolve));
  origin = `http://127.0.0.1:${port}`;
  // Running outside the repository proves all assets, fonts and WASM are embedded.
  server = spawn(binary, [], { cwd: temp, env: { ...process.env, PORT: String(port), BASE_URL: origin,
    NANOLYTICA_MODE: 'all', NANOLYTICA_USERNAME: 'admin', NANOLYTICA_PASSWORD: 'selfhost-test-password',
    NANOLYTICA_DB_PATH: path.join(temp, 'old', 'nanolytica.db'), NANOLYTICA_USER_DB: path.join(temp, 'users.sqlite'),
    NANOLYTICA_ANALYTICS_DB: path.join(temp, 'analytics.sqlite'), GEOIP_DB: '', COOKIE_SECURE: 'false', SMTP_HOST: '' } });
  server.stdout.on('data', data => output += data); server.stderr.on('data', data => output += data);
  await expect.poll(async () => { try { return (await fetch(origin + '/health')).status; } catch { return 0; } }, { timeout: 20000 }).toBe(200);
});

test.afterAll(async () => {
  if (server && server.exitCode === null) {
    const exited = new Promise(resolve => server.once('exit', resolve));
    server.kill('SIGTERM'); await exited;
  }
  fs.mkdirSync('test-results', { recursive: true });
  fs.writeFileSync('test-results/selfhost-server.log', output);
  if (temp) fs.rmSync(temp, { recursive: true, force: true });
});

test('embedded SQLite app collects legacy events, updates live, zooms and shares', async ({ page, request }) => {
  test.setTimeout(100000);
  const errors = []; page.on('pageerror', error => errors.push(error.message));
  const collected = await request.post(origin + '/api/analytics/collect', { headers: { 'Content-Type': 'text/plain' }, data: JSON.stringify({ site: 'default', path: '/legacy-page', user_agent: 'Mozilla/5.0 Firefox/120.0', screen_size: '1440x900' }) });
  expect(collected.status(), output).toBe(204);
  await expect.poll(async () => (await (await request.get(origin + '/health')).json()).write_written).toBe('1');
  await page.goto(origin + '/admin/analytics/');
  await page.locator('input[name=email]').fill('admin');
  await page.locator('input[name=password]').fill('selfhost-test-password');
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await expect(page.locator('#views-chart canvas')).toBeVisible();
  await page.getByRole('button', { name: 'My Sites', exact: true }).click();
  await expect(page.locator('.overview-card').first(), output).toBeVisible({ timeout: 10000 });
  await page.locator('.overview-card').first().click();
  await expect(page.locator('#content')).toHaveAttribute('aria-busy', 'false');
  await expect(page.locator('#views-chart canvas')).toBeVisible();
  await expect(page.locator('#views-chart')).toHaveAttribute('data-chart-points', '100');
  const site = await page.evaluate(() => Alpine.store('dash').site);
  const detail = page.waitForResponse(response => response.url().includes('/api/chart?'));
  await page.getByRole('button', { name: 'Zoom in', exact: true }).click();
  expect((await detail).status()).toBe(200);
  await expect(page.locator('.chart-detail-status')).toContainText('Zoomed');
  const selection = await page.locator('.chart-detail-status').textContent();
  const canvas = await page.locator('#views-chart canvas').elementHandle();
  await page.evaluate(() => { document.querySelector('#content details').open = true; });
  const live = await request.post(origin + '/api/collect', { headers: { 'Content-Type': 'text/plain' }, data: JSON.stringify({ site_id: site, path: '/live-page', user_agent: 'Mozilla/5.0 Firefox/120.0' }) });
  expect(live.status()).toBe(204);
  await expect(page.locator('#content')).toContainText('/live-page', { timeout: 75000 });
  expect(await canvas.evaluate(element => element.isConnected)).toBe(true);
  await expect(page.locator('#content details').first()).toHaveJSProperty('open', true);
  await expect(page.locator('.chart-detail-status')).toHaveText(selection);
  const csrf = await page.evaluate(() => document.querySelector('meta[name="csrf-token"]').content);
  const goal = await page.request.post(origin + '/dashboard/api/goals', { headers: { 'X-CSRF-Token': csrf }, data: { site_id: site, name: 'Signup', kind: 'event', event_name: 'signup' } });
  expect(goal.status(), await goal.text()).toBe(201);
  const event = await request.post(origin + '/api/collect', { data: { site_id: site, path: '/live-page', event_name: 'signup', value: 12, user_agent: 'Mozilla/5.0 Firefox/120.0' } });
  expect(event.status()).toBe(204);
  for (const route of ['journey', 'retention', 'sessions', 'goals', 'funnels']) {
    const response = await page.request.get(origin + `/dashboard/fragments/insights/${route}?site=${site}&period=week`);
    expect(response.status(), await response.text()).toBe(200);
  }
  const report = await page.request.get(origin + `/dashboard/api/report-data?site=${site}&period=week`);
  expect(report.status(), await report.text()).toBe(200);
  const share = async enabled => {
    const response = await page.request.put(origin + '/dashboard/api/sites/public', { headers: { 'X-CSRF-Token': csrf }, form: { site_id: site, public: String(enabled) } });
    expect(response.status(), await response.text()).toBe(200);
  };
  await share(true);
  expect((await request.get(origin + `/public/${site}`)).status()).toBe(200);
  expect((await request.get(origin + `/public/${site}/api/chart?period=week`)).status()).toBe(200);
  await share(false);
  expect((await request.get(origin + `/public/${site}`)).status()).toBe(404);
  for (const width of [390, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    const closeMenu = page.getByRole('button', { name: 'Close navigation', exact: true });
    if (await closeMenu.isVisible()) await closeMenu.click();
    await page.screenshot({ path: `test-results/selfhost-${width}.png` });
  }
  const assets = ['/static/wasm/wllama-single-thread.wasm', '/static/fonts/inter.woff2'];
  for (const asset of assets) expect((await request.get(origin + asset)).status()).toBe(200);
  expect(errors).toEqual([]);
});
