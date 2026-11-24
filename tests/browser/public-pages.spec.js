const { test, expect } = require('@playwright/test');
const { execFileSync } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const http = require('node:http');
const { PDFDocument, PDFRawStream, decodePDFRawStream } = require('pdf-lib');

let server, origin, fixtures, pageErrors;
const root = path.resolve(__dirname, '../..');
test.beforeAll(async () => {
  fixtures = fs.mkdtempSync(path.join(os.tmpdir(), 'nanolytica-public-'));
  execFileSync('go', ['run', './tests/fixtures/public-pages', fixtures], { cwd: root });
  const routes = { '/': 'home', '/documents': 'docs', '/login': 'login', '/register': 'register', '/vs/plausible': 'vs-plausible', '/vs/umami': 'vs-umami', '/local-ai-analytics': 'local-ai-analytics', '/privacy-architecture': 'privacy-architecture', '/plausible-alternative': 'plausible-alternative', '/umami-alternative': 'umami-alternative', '/posthog-alternative': 'posthog-alternative', '/privacy-friendly-analytics': 'privacy-friendly-analytics', '/self-hosted-analytics': 'self-hosted-analytics', '/cookieless-analytics': 'cookieless-analytics', '/analytics-for-saas': 'analytics-for-saas', '/fragments/documents': 'docs-fragment', '/fragments/login': 'login-fragment', '/fragments/register': 'register-fragment', '/dashboard/': 'dashboard' };
  server = http.createServer((req, res) => {
    const url = new URL(req.url, 'http://localhost');
    let file;
    if (routes[url.pathname]) file = path.join(fixtures, routes[url.pathname] + '.html');
    else if (url.pathname.startsWith('/static/')) file = path.join(root, url.pathname);
    else if (url.pathname.startsWith('/dashboard/fragments/')) {
      res.setHeader('Content-Type', 'text/html');
      if (url.pathname.endsWith('/reports')) res.end(fs.readFileSync(path.join(fixtures, 'reports-fragment.html')));
      else res.end('<p id="initial-stats">Initial stats</p>');
      return;
    }
    if (!file || !fs.existsSync(file)) { res.writeHead(404).end(); return; }
    const types = { '.html': 'text/html', '.js': 'application/javascript', '.css': 'text/css', '.woff2': 'font/woff2', '.wasm': 'application/wasm' };
    res.setHeader('Content-Type', types[path.extname(file)] || 'application/octet-stream');
    res.end(fs.readFileSync(file));
  });
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  origin = `http://127.0.0.1:${server.address().port}`;
});
test.afterAll(async () => {
  if (server) { server.closeAllConnections(); await new Promise(resolve => server.close(resolve)); }
  if (fixtures) fs.rmSync(fixtures, { recursive: true, force: true });
});
test.beforeEach(async ({ page }) => {
  pageErrors = [];
  page.on('pageerror', error => pageErrors.push(error.message));
  await page.route('https://**/*', route => route.abort());
});

test.afterEach(() => { expect(pageErrors).toEqual([]); });

test('public layouts fit phones, tablets and desktop header boundaries', async ({ page }) => {
  test.setTimeout(90000);
  for (const route of ['/', '/documents', '/login', '/register']) {
    for (const width of [320, 390, 768, 1024, 1151, 1152, 1280, 1440]) {
      await page.setViewportSize({ width, height: 900 });
      await page.goto(origin + route);
      await page.evaluate(() => document.fonts.ready);
      const geometry = await page.evaluate(() => {
        const items = Array.from(document.querySelector('.public-nav-bar').children)
          .filter(el => getComputedStyle(el).display !== 'none')
          .map(el => { const b = el.getBoundingClientRect(); return { left: b.left, right: b.right, top: b.top, bottom: b.bottom }; });
        return { overflow: document.documentElement.scrollWidth > innerWidth, items };
      });
      expect(geometry.overflow, `${route} at ${width}px overflows`).toBe(false);
      for (let i = 0; i < geometry.items.length; i++) {
        expect(geometry.items[i].left).toBeGreaterThanOrEqual(0);
        expect(geometry.items[i].right).toBeLessThanOrEqual(width);
        if (i) expect(geometry.items[i].left).toBeGreaterThanOrEqual(geometry.items[i - 1].right);
      }
      if (width < 1152) await expect(page.getByRole('button', { name: 'Open menu' })).toBeVisible();
      else await expect(page.locator('.public-nav-desktop')).toBeVisible();
    }
  }
});

test('public landing resources explain comparisons, local AI and privacy', async ({ page }) => {
  for (const route of ['/vs/plausible', '/vs/umami', '/local-ai-analytics', '/privacy-architecture', '/plausible-alternative', '/umami-alternative', '/posthog-alternative', '/privacy-friendly-analytics', '/self-hosted-analytics', '/cookieless-analytics', '/analytics-for-saas']) {
    await page.goto(origin + route);
    await expect(page.locator('h1')).toBeVisible();
    await expect(page.locator('footer')).toBeVisible();
  }
  await page.goto(origin);
  await expect(page.locator('h1')).toContainText('without surveillance.');
  await expect(page.locator('.public-hero-actions a').nth(1)).toHaveText('Open dashboard');
  await expect(page.locator('#why-free')).toContainText('Your analytics, on your server.');
  await expect(page.locator('a[href="/plausible-alternative"]')).toBeVisible();
  await expect(page.locator('a[href="/analytics-for-saas"]')).toBeVisible();
  await page.goto(origin + '/local-ai-analytics');
  await expect(page.locator('a[href*="?tab=reports"]')).toBeVisible();
  await page.goto(origin + '/privacy-architecture');
  await expect(page.locator('body')).toContainText('Raw IP addresses');
});

test('mobile menu closes with Escape, navigation and breakpoint changes', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 320 });
  await page.goto(origin);
  const button = page.locator('.burger-btn');
  await button.click();
  await expect(button).toHaveAttribute('aria-expanded', 'true');
  await page.keyboard.press('Escape');
  await expect(button).toBeFocused();
  await expect(button).toHaveAttribute('aria-expanded', 'false');
  await button.click();
  await page.locator('.public-mobile-actions a[href="/login"]').click();
  await expect(page).toHaveURL(origin + '/login');
  await expect(page.locator('.mobile-menu')).toBeHidden();
  await button.click();
  await page.setViewportSize({ width: 1280, height: 900 });
  await page.setViewportSize({ width: 390, height: 900 });
  await expect(button).toHaveAttribute('aria-expanded', 'false');
});

test('fragment navigation preserves the animation canvas and browser history', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  await page.goto(origin);
  await page.evaluate(() => { window.originalCanvas = document.getElementById('c'); });
  await page.locator('.public-nav-desktop a[href="/documents"]').click();
  await expect(page).toHaveURL(origin + '/documents');
  await expect(page).toHaveTitle('Documentation — Nanolytica');
  await expect(page.locator('.public-nav-desktop a[href="/documents"]')).toHaveAttribute('aria-current', 'page');
  await page.locator('.docs-toc a[href="#events-goals"]').click();
  await expect(page).toHaveURL(origin + '/documents#events-goals');
  await expect.poll(() => page.locator('#events-goals').evaluate(el => el.getBoundingClientRect().top)).toBeGreaterThan(80);
  await page.locator('.public-nav-actions a[href="/login"]').click();
  await expect(page).toHaveURL(origin + '/login');
  await expect(page.getByRole('button', { name: 'Sign in', exact: true })).toBeVisible();
  await page.goBack();
  await expect(page.locator('#docs-top')).toBeVisible();
  await expect(page).toHaveTitle('Documentation — Nanolytica');
  await page.goBack();
  await expect(page.locator('h1')).toContainText('without surveillance.');
  expect(await page.evaluate(() => document.getElementById('c') === window.originalCanvas)).toBe(true);
  await expect(page.locator('footer')).toBeVisible();
});

test('home section links on docs navigate to home, not a matching docs anchor', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  await page.goto(origin + '/documents');
  await page.locator('.public-explore summary').click();
  await page.locator('.public-explore a[href="/#ai-reports"]').click();
  await expect(page).toHaveURL(origin + '/#ai-reports');
  await expect(page.locator('#ai-reports h2')).toHaveText('Reports and answers.Generated in your browser.');
});

test('dashboard subscribes the content receiver and receives talkDOM socket updates', async ({ page }) => {
  let socket, receiver, subscriptions = 0;
  await page.routeWebSocket('**/dashboard/ws', ws => {
    socket = ws;
    ws.onMessage(message => {
      const parsed = JSON.parse(message);
      if (parsed.action === 'subscribe') { subscriptions++; receiver = parsed.receiver; }
      if (parsed.action === 'subscribe') ws.send(JSON.stringify({ receiver: parsed.receiver, op: 'inner', content: '<p id="live-stats">Live country stats</p>' }));
    });
  });
  await page.goto(origin + '/dashboard/');
  await expect(page.locator('#content')).toHaveAttribute('receiver', /^content content-live-\d+ ws: ws:\/\//);
  await expect.poll(() => page.evaluate(() => Alpine.store('dash')._wsConnected)).toBe(true);
  await expect.poll(() => subscriptions).toBeGreaterThan(0);
  // Send another update after the initial HTTP request finishes.
  socket.send(JSON.stringify({ receiver, op: 'inner', content: '<p id="live-stats">Updated country stats</p>' }));
  await expect(page.locator('#live-stats')).toHaveText('Updated country stats');
  await page.evaluate(() => talkDOM.send('content text: HTTP fragment target still works'));
  await expect(page.locator('#content')).toHaveText('HTTP fragment target still works');
});

test('yearly chart preserves both boundary months and recent traffic', async ({ page }, testInfo) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.setViewportSize({ width: 1920, height: 1000 });
  await page.route('**/dashboard/fragments/stats?**', route => route.fulfill({ contentType: 'text/html', body: fs.readFileSync(path.join(fixtures, 'yearly-fragment.html'), 'utf8') }));
  await page.goto(origin + '/dashboard/');
  await expect(page.locator('#views-chart canvas').first()).toBeAttached();
  await page.getByRole('button', { name: 'Last Year', exact: true }).click();
  await expect.poll(() => page.evaluate(() => Alpine.store('dash').vp)).toBe('year');
  await expect(page.locator('#views-chart canvas').first()).toBeAttached();
  await page.screenshot({ path: testInfo.outputPath('yearly.png') });
  const points = await page.locator('#views-chart').evaluate(el => JSON.parse(el.dataset.chart));
  expect(points).toHaveLength(13);
  expect(new Set(points.map(point => point.x)).size).toBe(13);
  expect(points[0].x).toBe('Sep 2025');
  expect(points[12]).toEqual({ x: 'Sep 2026', y: 950 });
  const painted = await page.locator('#views-chart canvas').first().evaluate(el => {
    const pixels = el.getContext('2d').getImageData(0, 0, el.width, el.height).data;
    return pixels.some((value, index) => index % 4 === 3 && value > 0);
  });
  expect(painted).toBe(true);
  await page.getByLabel('Compare previous period', { exact: true }).check();
  await expect(page.locator('.chart-legend button').filter({ hasText: 'Page Views · previous' })).toBeVisible();
  for (const width of [1920, 375]) {
    await page.setViewportSize({ width, height: 1000 });
    await expect.poll(() => page.locator('#views-chart').evaluate(el => Math.abs(el.querySelector('canvas').getBoundingClientRect().width - el.clientWidth))).toBeLessThan(4);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
    await expect(page.locator('#views-chart canvas').first()).toBeAttached();
  }
});

test('P0 visitor metrics fit narrow screens and retain expanded panels', async ({ page }, testInfo) => {
  await page.route('**/dashboard/fragments/stats?**', route => route.fulfill({ contentType: 'text/html', body: fs.readFileSync(path.join(fixtures, 'visitors-fragment.html'), 'utf8') }));
  await page.goto(origin + '/dashboard/');
  await expect(page.getByRole('heading', { name: 'Views per visitor', exact: true })).toBeVisible();
  await expect(page.locator('.stat-card').filter({ hasText: 'Views per visitor' })).toContainText('2.00');
  for (const title of ['Period comparison', 'Traffic timing', 'Measurement coverage']) {
    const panel = page.locator('details').filter({ has: page.locator('summary', { hasText: title }) });
    if (!(await panel.evaluate(el => el.open))) await panel.locator('summary').click();
  }
  await expect(page.getByText('14:00–15:00', { exact: true }).first()).toBeVisible();
  await expect(page.getByText('Engagement update received:', { exact: false })).toContainText('25.0% (20 / 80');
  await expect(page.locator('.dashboard-comparison-panel')).toContainText('+100 · no non-zero baseline');
  await expect(page.locator('.dashboard-comparison-panel')).toContainText('+10 pp · +20.0%');
  await page.getByLabel('Compare previous period', { exact: true }).check();
  await expect(page.locator('.chart-legend button').filter({ hasText: 'Page Views · previous' })).toBeVisible();
  await expect(page.locator('.timing-grid tbody td')).toHaveCount(168);
  for (const width of [375, 768, 1280]) {
    await page.setViewportSize({ width, height: 900 });
    const overflow = await page.evaluate(() => ({ width: innerWidth, actual: document.documentElement.scrollWidth,
      elements: [...document.querySelectorAll('body *')].filter(el => el.getBoundingClientRect().right > innerWidth).slice(0, 25).map(el => ({ tag: el.tagName, class: el.className, text: el.textContent.slice(0, 45), width: el.getBoundingClientRect().width })) }));
    expect(overflow.actual, JSON.stringify(overflow)).toBeLessThanOrEqual(width);
  }
  await page.evaluate(() => window.Alpine.store('dash').loadContent());
  await expect(page.locator('details').filter({ has: page.locator('summary', { hasText: 'Traffic timing' }) })).toHaveJSProperty('open', true);
  await expect(page.getByLabel('Compare previous period', { exact: true })).toBeChecked();
  await expect(page.locator('#activity-heatmap canvas').first()).toBeVisible();
  await page.locator('#chart-metric-select').selectOption('duration');
  await expect(page.locator('.chart-legend button').filter({ hasText: 'Measured engagement · previous' })).toBeVisible();
  const series = await page.locator('#views-chart').evaluate(el => ({ current: JSON.parse(el.dataset.chartDuration), previous: JSON.parse(el.dataset.previousChartDuration) }));
  expect(series.current.map(point => point.y)).toEqual([null, 20]);
  expect(series.previous.map(point => point.y)).toEqual([10, null]);
  await page.evaluate(() => { const dash = Alpine.store('dash'); dash.toggleMetric('views'); dash.toggleMetric('scroll'); });
  await expect(page.locator('.chart-legend button').filter({ hasText: 'Avg Scroll Depth' }).first()).toBeVisible();
  await expect(page.locator('.chart-legend button').filter({ hasText: 'Measured engagement' }).first()).toBeVisible();
  await page.setViewportSize({ width: 375, height: 900 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(375);
  await page.locator('#chart-metric-select').selectOption('views');
  await page.setViewportSize({ width: 1280, height: 900 });
  await page.locator('#views-chart').scrollIntoViewIfNeeded();
  await expect.poll(() => page.locator('#views-chart').evaluate(el => el.querySelector('canvas').getBoundingClientRect().width / el.clientWidth)).toBeGreaterThan(0.9);
  await expect(page.getByText('Unknown (not recorded)', { exact: true })).toBeVisible();
  await page.addStyleTag({ content: '.section-card { content-visibility: visible !important; }' });
  await page.waitForTimeout(500); // Finish the chart animation before capturing it.
  await page.evaluate(() => scrollTo(0, 0));
  await page.screenshot({ path: testInfo.outputPath('visitors.png'), fullPage: true });
});

test('dashboard shell uses a rail on wide screens and a focused drawer on phones', async ({ page }) => {
  await page.route('**/dashboard/fragments/stats?**', route => route.fulfill({ contentType: 'text/html', body: fs.readFileSync(path.join(fixtures, 'visitors-fragment.html'), 'utf8') }));
  await page.goto(origin + '/dashboard/');
  await page.setViewportSize({ width: 1920, height: 900 });
  await expect(page.locator('.dashboard-rail')).toBeVisible();
  await expect(page.locator('.dashboard-menu-toggle')).toBeHidden();
  const wide = await page.evaluate(() => {
    const shell = document.querySelector('.dashboard-shell').getBoundingClientRect();
    const rail = document.querySelector('.dashboard-rail').getBoundingClientRect();
    const main = document.querySelector('.dashboard-main').getBoundingClientRect();
    return { shell: shell.width, rail: rail.width, main: main.width, columns: getComputedStyle(document.querySelector('.dashboard-analytics-history')).gridTemplateColumns };
  });
  expect(wide.shell).toBe(1920);
  expect(wide.rail).toBeGreaterThanOrEqual(220);
  expect(wide.main).toBeGreaterThan(1500);
  expect(wide.columns.split(' ').length).toBe(3);

  await page.setViewportSize({ width: 390, height: 900 });
  await expect(page.locator('.dashboard-menu-toggle')).toBeVisible();
  await expect(page.locator('.dashboard-rail')).not.toHaveClass(/is-open/);
  await page.getByRole('button', { name: 'Open navigation' }).click();
  await expect(page.locator('.dashboard-rail')).toHaveClass(/is-open/);
  await expect(page.getByRole('button', { name: 'Reports', exact: true })).toBeVisible();
  await expect(page.locator('.dashboard-main')).toHaveJSProperty('inert', true);
  await expect(page.getByRole('button', { name: 'Close navigation' })).toBeFocused();
  await page.locator('.dashboard-rail .user-menu-btn').focus();
  await page.keyboard.press('Tab');
  await expect(page.locator('.dashboard-brand-link')).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(page.locator('.dashboard-rail')).not.toHaveClass(/is-open/);
  await expect(page.getByRole('button', { name: 'Open navigation' })).toBeFocused();
  await expect(page.locator('.dashboard-rail')).toHaveJSProperty('inert', true);
  await expect(page.locator('.dashboard-main')).toHaveJSProperty('inert', false);
  await expect(page.locator('.dashboard-sources [role="tabpanel"]')).toHaveCount(5);
  await expect(page.locator('#source-all')).toBeVisible();
  await expect(page.locator('#source-medium')).toBeHidden();
  await page.getByRole('tab', { name: 'All', exact: true }).focus();
  await page.keyboard.press('ArrowRight');
  await expect(page.getByRole('tab', { name: 'Medium', exact: true })).toBeFocused();
  await expect(page.locator('#source-medium')).toBeVisible();
  await expect(page.locator('#source-all')).toBeHidden();
  await expect(page.locator('.stat-delta.up').first()).toBeVisible();
  await expect(page.locator('.stat-delta.down')).toHaveCount(0);
  await page.evaluate(() => Alpine.store('dash').sites.push({ id: 'second-site', name: 'Second site', type: 'web' }));
  await page.getByRole('button', { name: 'Open navigation' }).click();
  await page.locator('.dashboard-brand-link').click();
  await expect(page.locator('.dashboard-rail')).not.toHaveClass(/is-open/);
  await expect(page.locator('.dashboard-main')).toHaveJSProperty('inert', false);
  expect(await page.evaluate(() => Alpine.store('dash').overview)).toBe(true);
});

test('dashboard themes reflow from phones to 4K without losing controls', async ({ page }, testInfo) => {
  await page.route('**/dashboard/api/theme', route => route.fulfill({ status: 204 }));
  await page.route('**/dashboard/fragments/stats?**', route => route.fulfill({ contentType: 'text/html', body: fs.readFileSync(path.join(fixtures, 'visitors-fragment.html'), 'utf8') }));
  await page.goto(origin + '/dashboard/');
  await expect(page.locator('.dashboard-comparison-panel')).toBeVisible();
  await page.addStyleTag({ content: '.section-card { content-visibility: visible !important; }' });
  for (const theme of ['nanolytica', 'nord', 'solarized-light', 'adwaita']) {
    await page.evaluate(theme => Alpine.store('dash').setTheme(theme), theme);
    for (const width of [320, 375, 640, 768, 1024, 1279, 1280, 1281, 1439, 1440, 1600, 1919, 1920, 2560, 3440, 3840]) {
      await page.setViewportSize({ width, height: 900 });
      await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth), { message: `${theme} at ${width}px` }).toBeLessThanOrEqual(width);
      await expect(page.locator('.site-headline-actions')).toBeVisible();
      await expect(page.locator('.visitor-grid-panel')).toHaveJSProperty('open', true);
    }
    await page.setViewportSize({ width: 1920, height: 1080 });
    await expect.poll(() => page.locator('#views-chart').evaluate(el => Math.abs(el.querySelector('canvas').getBoundingClientRect().width - el.clientWidth))).toBeLessThan(4);
    expect(await page.locator('.dashboard-audience-grid').evaluate(el => getComputedStyle(el).gridTemplateColumns.split(' ').length)).toBe(3);
    const placement = await page.evaluate(() => {
      const box = selector => document.querySelector(selector).getBoundingClientRect();
      return { width: box('.dashboard-analytics-history').width, chart: box('.dashboard-trend-panel').width, bottom: box('.dashboard-trend-panel').bottom, metrics: box('.dashboard-metrics-context').top, sources: box('.dashboard-sources').width };
    });
    expect(Math.abs(placement.chart - placement.width)).toBeLessThan(1);
    expect(placement.bottom).toBeLessThanOrEqual(placement.metrics);
    expect(placement.sources).toBeLessThanOrEqual(placement.width * 2 / 3);
    const contrast = await page.locator('.stat-delta.up').first().evaluate(el => {
      const rgb = color => color.match(/[\d.]+/g).map(Number);
      const luminance = color => color.slice(0, 3).map(v => { v /= 255; return v <= .04045 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4; }).reduce((s, v, i) => s + v * [.2126, .7152, .0722][i], 0);
      const layers = [];
      for (let node = el.closest('.stat-card'); node; node = node.parentElement) {
        const style = getComputedStyle(node);
        layers.unshift(rgb(style.backgroundColor));
        const stops = style.backgroundImage.match(/rgba?\([^)]+\)/g);
        if (stops) layers.unshift(rgb(stops[0]));
      }
      let composite = [255, 255, 255];
      for (const layer of layers) { const alpha = layer[3] ?? 1; composite = composite.map((v, i) => layer[i] * alpha + v * (1 - alpha)); }
      const background = luminance(composite);
      const ratio = () => { const foreground = luminance(rgb(getComputedStyle(el).color)); return (Math.max(foreground, background) + .05) / (Math.min(foreground, background) + .05); };
      const up = ratio();
      el.classList.replace('up', 'down');
      const down = ratio();
      el.classList.replace('down', 'up');
      return Math.min(up, down);
    });
    expect(contrast, `${theme} delta contrast`).toBeGreaterThanOrEqual(4.5);
    await page.screenshot({ path: testInfo.outputPath(`${theme}.png`), fullPage: true });
  }
  await page.locator('.visitor-grid-panel > summary').click();
  await page.locator('.dashboard-comparison-panel summary').click();
  await page.locator('.source-tab-btn').filter({ hasText: 'Campaign' }).click();
  await page.evaluate(() => Alpine.store('dash').loadContent());
  await expect(page.locator('.visitor-grid-panel')).toHaveJSProperty('open', false);
  await expect(page.locator('.dashboard-comparison-panel')).toHaveJSProperty('open', false);
  await expect(page.locator('.source-tab-btn').filter({ hasText: 'Campaign' })).toHaveClass(/active/);
  await page.setViewportSize({ width: 640, height: 360 });
  await page.getByRole('button', { name: 'Open navigation' }).click();
  await page.getByRole('button', { name: 'Reports', exact: true }).click();
  await expect(page.locator('.dashboard-rail')).not.toHaveClass(/is-open/);
  await expect(page.locator('#reports-root')).toBeVisible();
});

test('alternate dashboard views retain their scope and fit compact layouts', async ({ page }) => {
  await page.goto(origin + '/dashboard/');
  for (const name of ['native', 'realtime', 'empty', 'bots', 'combined', 'setup', 'journey', 'funnels', 'goals', 'retention', 'sessions', 'performance', 'docs']) {
    const html = fs.readFileSync(path.join(fixtures, `${name}-fragment.html`), 'utf8');
    await page.evaluate(html => { document.querySelector('#content').innerHTML = html; Alpine.initTree(document.querySelector('#content')); }, html);
    for (const width of [320, 768, 1440, 2560]) {
      await page.setViewportSize({ width, height: 900 });
      await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth), { message: `${name} at ${width}px` }).toBeLessThanOrEqual(width);
    }
    if (name === 'native') {
      await expect(page.getByRole('heading', { name: 'Events per visitor', exact: true })).toBeVisible();
      await expect(page.locator('.dashboard-timing-panel, .dashboard-sources, .visitor-grid-panel')).toHaveCount(0);
    }
    if (name === 'realtime') await expect(page.locator('.dashboard-comparison-panel, .visitor-grid-panel')).toHaveCount(0);
    if (name === 'empty') await expect(page.locator('.dashboard-comparison-panel')).toContainText('Comparison unavailable');
  }
});

test('public analytics keeps responsive panels without management controls', async ({ page }) => {
  await page.route('**/public/test', route => route.fulfill({ contentType: 'text/html', body: fs.readFileSync(path.join(fixtures, 'public-dashboard.html'), 'utf8') }));
  await page.route('**/public/*/fragments/stats?**', route => route.fulfill({ contentType: 'text/html', body: fs.readFileSync(path.join(fixtures, 'visitors-fragment.html'), 'utf8') }));
  await page.goto(origin + '/public/test');
  await expect(page.locator('.dashboard-comparison-panel')).toBeVisible();
  for (const width of [320, 768, 1440, 3840]) {
    await page.setViewportSize({ width, height: 900 });
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
  }
  await expect(page.locator('.site-headline-actions, .user-menu, .dashboard-rail')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Setup', exact: true })).toHaveCount(0);
});

test('custom report dates wait for Apply and stay in the local calendar', async ({ page }) => {
  let reportLoads = 0;
  page.on('request', request => {
    if (new URL(request.url()).pathname.endsWith('/dashboard/fragments/reports')) reportLoads++;
  });
  await page.goto(origin + '/dashboard/');
  await page.getByRole('button', { name: 'Reports' }).click();
  await expect(page.locator('#reports-root')).toBeVisible();
  await expect.poll(() => page.evaluate(() => Boolean(document.querySelector('script[data-reports-bundle]')))).toBe(true);
  await page.getByRole('button', { name: 'Custom' }).click();
  await page.locator('#custom-from').fill('2026-09-01');
  await page.locator('#custom-to').fill('2026-09-05');
  expect(reportLoads).toBe(1);
  await page.getByRole('button', { name: 'Apply' }).click();
  expect(reportLoads).toBe(1);
  await expect.poll(() => page.evaluate(() => {
    const dash = Alpine.store('dash');
    return `${dash.customFrom}/${dash.customTo}`;
  })).toBe('2026-09-01/2026-09-05');
});

async function mockReportDevice(page, { gpu = true, quota = 20e9, memory = 8, f16 = true } = {}) {
  await page.addInitScript(({ gpu, quota, memory, f16 }) => {
    Object.defineProperty(navigator, 'gpu', { configurable: true, value: gpu ? {
      requestAdapter: async () => ({ features: new Set(f16 ? ['shader-f16'] : []) }),
    } : undefined });
    Object.defineProperty(navigator, 'deviceMemory', { configurable: true, value: memory });
    navigator.storage.estimate = async () => ({ quota, usage: 0 });
    window.reportWorkerMessages = [];
    window.reportWorkerTerminations = 0;
    window.Worker = class extends EventTarget {
      onmessage = null;
      chunk = 0;
      postMessage(message) {
        window.reportWorkerMessages.push(message);
        if (message.kind === window.holdReportWork) return;
        if (message.kind === 'chatCompletionStreamInit' && window.failReportGeneration) {
          queueMicrotask(() => this.dispatchEvent(new Event('error')));
          return;
        }
        if (message.kind === 'reload' && window.failReportLoad) {
          queueMicrotask(() => this.onmessage?.(new MessageEvent('message', {
            data: { kind: 'throw', uuid: message.uuid, content: 'GPU memory unavailable' },
          })));
          return;
        }
        let content;
        if (message.kind === 'chatCompletionStreamInit') { this.chunk = 0; this.chat = message.content.request.max_tokens === 1200; }
        if (message.kind === 'completionStreamNextChunk' && this.chunk++ === 0) {
          content = { choices: [{ delta: { content: this.chat ? 'The busiest hour was **14:00–15:00**, with 30 views. <img src="x" onerror="window.chatUnsafe = true">' : '# Analytics Report\n## Executive Summary\n100 views from 50 unique visitors.\n## Key Metrics\n| Metric | Current |\n| --- | ---: |\n| Pageviews | 100 |' } }] };
        } else if (message.kind === 'completionStreamNextChunk' && window.truncateReport) {
          content = { choices: [{ delta: {}, finish_reason: 'length' }] };
        }
        queueMicrotask(() => this.onmessage?.(new MessageEvent('message', {
          data: { kind: 'return', uuid: message.uuid, content },
        })));
      }
      terminate() { window.reportWorkerTerminations++; }
    };
  }, { gpu, quota, memory, f16 });
}

test('report model choices recommend, persist, switch and generate with bounded chat prompts', async ({ page }) => {
  await mockReportDevice(page);
  let dataRequests = 0;
  let requestedURL;
  await page.route('**/api/report-data?**', async route => {
    dataRequests++;
    requestedURL = new URL(route.request().url());
    await new Promise(resolve => setTimeout(resolve, 150));
    await route.fulfill({ json: {
      site: { name: 'Test', type: 'web', currency: 'USD' }, period_label: 'week',
      from: '2026-09-01T00:00:00Z', to: '2026-09-08T00:00:00Z',
      stats: { total_views: 100, unique_visitors: 50 }, goals: [],
      timing: { timezone: 'Europe/Istanbul', hours: [{ date: '14:00–15:00', views: 30 }],
        weekdays: [{ date: 'Tuesday', views: 40 }], dates: [{ date: '2026-09-01', views: 20 }] },
    } });
  });
  await page.goto(origin + '/dashboard/');
  await page.getByRole('button', { name: 'Reports', exact: true }).click();
  const selector = page.getByLabel('Report model', { exact: true });
  await expect(selector.locator('option')).toHaveCount(3);
  await expect(selector).toHaveValue('4B');
  expect(await page.evaluate(() => window.reportWorkerMessages)).toEqual([]);
  await selector.selectOption('1.7B');
  await page.reload();
  await expect(selector).toHaveValue('1.7B');
  await page.getByRole('button', { name: 'Load model', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Generate report', exact: true })).toBeVisible();
  await page.evaluate(() => { const dash = window.Alpine.store('dash'); dash.pathFilter = '/pricing'; dash.dimFilters.country = 'Germany'; });
  await page.getByRole('button', { name: 'Generate report', exact: true }).click();
  await expect(selector).toBeDisabled();
  await expect(page.locator('.report-output')).toContainText('100 views from 50 unique visitors');
  expect(dataRequests).toBe(1);
  expect(requestedURL.searchParams.get('path')).toBe('/pricing');
  expect(requestedURL.searchParams.get('country')).toBe('Germany');
  const messages = await page.evaluate(() => window.reportWorkerMessages);
  expect(messages.find(m => m.kind === 'reload').content.modelId).toEqual(['Qwen3-1.7B-q4f16_1-MLC']);
  expect(messages.find(m => m.kind === 'reload').content.chatOpts[0].context_window_size).toBe(16384);
  const request = messages.find(m => m.kind === 'chatCompletionStreamInit').content.request;
  expect(request.extra_body.enable_thinking).toBe(false);
  expect(request.messages.map(m => m.role)).toEqual(['system', 'user']);
  const evidence = JSON.parse(request.messages[1].content.split('\n').slice(1).join('\n'));
  expect(evidence.timing.hours[0]).toEqual({ at: '14:00–15:00', views: 30, share: 30 });
  expect(evidence.timing.timezone).toBe('Europe/Istanbul');
  expect(request.max_tokens).toBe(3000);
  expect(request.messages[0].content).toContain('Never suggest fingerprinting or cross-site tracking');
  await expect(page.locator('.report-output table th')).toHaveText(['Metric', 'Current']);
  const downloaded = page.waitForEvent('download');
  await page.getByRole('button', { name: 'Download PDF', exact: true }).click();
  const pdf = await PDFDocument.load(fs.readFileSync(await (await downloaded).path()));
  const streams = pdf.context.enumerateIndirectObjects()
    .filter(([, object]) => object instanceof PDFRawStream)
    .map(([, object]) => Buffer.from(decodePDFRawStream(object).decode()).toString()).join('\n');
  expect(streams).toContain(Buffer.from('Pageviews').toString('hex').toUpperCase());
  expect(streams).toContain(Buffer.from('Current').toString('hex').toUpperCase());
  await page.evaluate(() => { window.truncateReport = true; });
  await page.getByRole('button', { name: 'Generate report', exact: true }).click();
  await expect(page.locator('.report-controls .auth-error')).toContainText('incomplete');
  await expect(page.getByRole('button', { name: 'Download PDF', exact: true })).toBeHidden();
  await page.evaluate(() => { window.truncateReport = false; });
  await selector.selectOption('0.6B');
  await page.getByRole('button', { name: 'Load model', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Generate report', exact: true })).toBeVisible();
  expect(await page.evaluate(() => window.reportWorkerTerminations)).toBe(1);
});

test('report chat uses the current selection, retains follow-ups and discards stale replies', async ({ page }, testInfo) => {
  await mockReportDevice(page);
  const requests = [];
  let hold = false, release, failed = false;
  await page.route('**/api/report-data?**', async route => {
    requests.push(new URL(route.request().url()));
    if (hold) await new Promise(resolve => { release = resolve; });
    if (failed) { await route.fulfill({ status: 500 }); return; }
    await route.fulfill({ json: {
      site: { name: 'Test', type: 'web', currency: 'USD' }, period_label: 'custom',
      from: '2026-09-01T00:00:00Z', to: '2026-09-06T00:00:00Z',
      stats: { total_views: 100, unique_visitors: 50 }, goals: [],
      timing: { timezone: 'Europe/Istanbul', hours: [{ date: '14:00–15:00', views: 30 }] },
    } });
  });
  await page.goto(origin + '/dashboard/');
  await page.getByRole('button', { name: 'Reports', exact: true }).click();
  await expect(page.getByLabel('Your question', { exact: true })).toBeDisabled();
  await page.getByRole('button', { name: 'Load model', exact: true }).click();
  await expect(page.getByLabel('Your question', { exact: true })).toBeEnabled();
  await page.getByRole('button', { name: 'Custom', exact: true }).click();
  await page.locator('#custom-from').fill('2026-09-01');
  await page.locator('#custom-to').fill('2026-09-05');
  await page.getByLabel('Your question', { exact: true }).fill('Which hour was busiest?');
  await page.getByRole('button', { name: 'Ask', exact: true }).click();
  await expect(page.locator('.report-chat [role="alert"]')).toContainText('Press Apply');
  expect(requests).toHaveLength(0);
  await page.getByRole('button', { name: 'Apply', exact: true }).click();
  await page.evaluate(() => { const dash = Alpine.store('dash'); dash.pathFilter = '/pricing'; dash.dimFilters.country = 'Germany'; dash.filterMatch = 'any'; });
  await page.getByLabel('Your question', { exact: true }).fill('Which hour was busiest?');
  await page.getByRole('button', { name: 'Ask', exact: true }).click();
  await expect(page.locator('.report-chat-turn')).toHaveCount(1);
  await expect(page.locator('.report-chat-answer').first()).toContainText('30 views');
  expect(requests[0].searchParams.get('from')).toBe('2026-09-01');
  expect(requests[0].searchParams.get('to')).toBe('2026-09-05');
  expect(requests[0].searchParams.get('country')).toBe('Germany');
  expect(requests[0].searchParams.get('path')).toBe('/pricing');
  expect(requests[0].searchParams.get('match')).toBe('any');
  expect(await page.evaluate(() => Boolean(window.chatUnsafe))).toBe(false);
  await expect(page.locator('.report-chat [onerror]')).toHaveCount(0);
  await expect(page.locator('.report-chat img')).toHaveCount(0);
  await page.getByLabel('Your question', { exact: true }).fill('What share is that?');
  await page.getByLabel('Your question', { exact: true }).press('Enter');
  await expect(page.locator('.report-chat-turn')).toHaveCount(2);
  const messages = await page.evaluate(() => window.reportWorkerMessages.filter(m => m.kind === 'chatCompletionStreamInit').map(m => m.content.request.messages));
  expect(messages[1].map(m => m.role)).toEqual(['system', 'user', 'user', 'assistant', 'user']);
  expect(messages[1][2].content).toBe('Which hour was busiest?');
  expect(JSON.parse(messages[1][1].content.split('\n').slice(1).join('\n')).totals.views).toBe(100);
  expect(await page.evaluate(() => window.reportWorkerMessages.filter(m => m.kind === 'reload').length)).toBe(1);
  await page.screenshot({ path: testInfo.outputPath('report-chat.png'), fullPage: true });
  hold = true;
  await page.getByLabel('Your question', { exact: true }).fill('Tell me more');
  await page.getByRole('button', { name: 'Ask', exact: true }).click();
  await expect.poll(() => Boolean(release)).toBe(true);
  await page.getByRole('button', { name: 'Last 30 Days', exact: true }).click();
  await expect(page.locator('.report-chat-turn')).toHaveCount(0);
  release();
  await expect(page.getByLabel('Your question', { exact: true })).toBeEnabled();
  expect(await page.evaluate(() => window.reportWorkerMessages.filter(m => m.kind === 'chatCompletionStreamInit').length)).toBe(2);
  hold = false; failed = true;
  await page.getByRole('button', { name: 'Ask', exact: true }).click();
  await expect(page.locator('.report-chat [role="alert"]')).toContainText('HTTP 500');
  await expect(page.locator('.report-chat-turn')).toHaveCount(0);
  await page.getByRole('button', { name: 'Clear chat', exact: true }).click();
  await expect(page.locator('.report-chat [role="alert"]')).toBeHidden();
  await page.setViewportSize({ width: 390, height: 900 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
});

test('report download checks quota before starting a worker', async ({ page }) => {
  await mockReportDevice(page, { quota: 600e6 });
  await page.goto(origin + '/dashboard/');
  await page.getByRole('button', { name: 'Reports', exact: true }).click();
  await expect(page.getByLabel('Report model', { exact: true })).toHaveValue('0.6B');
  await page.getByLabel('Report model', { exact: true }).selectOption('4B');
  await page.getByRole('button', { name: 'Load model', exact: true }).click();
  await expect(page.locator('.report-controls .auth-error')).toContainText('Not enough browser storage');
  expect(await page.evaluate(() => window.reportWorkerMessages)).toEqual([]);
  await expect(page.getByLabel('Report model', { exact: true })).toBeEnabled();
});

test('browsers without WebGPU suggest the lightweight CPU model', async ({ page }) => {
  await mockReportDevice(page, { gpu: false });
  await page.setViewportSize({ width: 390, height: 900 });
  await page.goto(origin + '/dashboard/');
  if (await page.locator('.dashboard-menu-toggle').isVisible()) await page.getByRole('button', { name: 'Open navigation' }).click();
  await page.getByRole('button', { name: 'Reports', exact: true }).click();
  await expect(page.getByLabel('Report model', { exact: true })).toHaveValue('0.6B');
  await expect(page.locator('#report-model-help')).toContainText('640 MB');
  await expect(page.locator('#report-recommendation')).toContainText('WebGPU is unavailable');
  expect(await page.locator('#reports-root').evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
});

test('GPU loading failures release the worker and allow a smaller-model retry', async ({ page }) => {
  await mockReportDevice(page, { f16: false });
  await page.goto(origin + '/dashboard/');
  await page.evaluate(() => { window.failReportLoad = true; });
  if (await page.locator('.dashboard-menu-toggle').isVisible()) await page.getByRole('button', { name: 'Open navigation' }).click();
  await page.getByRole('button', { name: 'Reports', exact: true }).click();
  await page.getByRole('button', { name: 'Load model', exact: true }).click();
  await expect(page.locator('.report-controls .auth-error')).toContainText('GPU memory unavailable');
  await expect(page.getByRole('button', { name: /Use Qwen3 0.6B on CPU/ })).toBeVisible();
  expect(await page.evaluate(() => window.reportWorkerTerminations)).toBe(1);
  await page.getByLabel('Report model', { exact: true }).selectOption('0.6B');
  await page.evaluate(() => { window.failReportLoad = false; });
  await page.getByRole('button', { name: 'Load model', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Generate report', exact: true })).toBeVisible();
  const reloads = await page.evaluate(() => window.reportWorkerMessages.filter(m => m.kind === 'reload'));
  expect(reloads[1].content.modelId).toEqual(['Qwen3-0.6B-q4f32_1-MLC']);
});

test('iPhone reports suggest the smallest model and allow loading and generation', async ({ page }) => {
  await mockReportDevice(page);
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'userAgent', { value: 'Mozilla/5.0 (iPhone; CPU iPhone OS 26_0 like Mac OS X) AppleWebKit/605.1.15 Version/26.0 Mobile/15E148 Safari/604.1' });
  });
  await page.route('**/api/report-data?**', route => route.fulfill({ json: {
    site: { name: 'Test', type: 'web', currency: 'USD' }, from: '2026-09-01', to: '2026-09-08',
    stats: { total_views: 100, unique_visitors: 50 }, goals: [],
  } }));
  await page.goto(origin + '/dashboard/');
  await page.getByRole('button', { name: 'Reports', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Load model', exact: true })).toBeEnabled();
  await expect(page.getByLabel('Report model', { exact: true })).toHaveValue('0.6B');
  await expect(page.locator('#report-recommendation')).toContainText('suggested on iPhone and iPad');
  for (const model of ['4B', '1.7B', '0.6B']) {
    await page.getByLabel('Report model', { exact: true }).selectOption(model);
    await page.getByRole('button', { name: 'Load model', exact: true }).click();
    await page.getByRole('button', { name: 'Generate report', exact: true }).click();
    await expect(page.locator('.report-output')).toContainText('100 views from 50 unique visitors');
    await expect(page.getByLabel('Your question', { exact: true })).toBeEnabled();
  }
  const models = await page.evaluate(() => window.reportWorkerMessages.filter(m => m.kind === 'reload').map(m => m.content.modelId));
  expect(models).toEqual([['Qwen3-4B-q4f16_1-MLC'], ['Qwen3-1.7B-q4f16_1-MLC'], ['Qwen3-0.6B-q4f16_1-MLC']]);
  expect(await page.evaluate(() => sessionStorage.getItem('nanolytica_report_load'))).toBeNull();
});

test('iPhone without WebGPU keeps the CPU loader available', async ({ page }) => {
  await mockReportDevice(page, { gpu: false });
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'userAgent', { value: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X)' });
  });
  await page.goto(origin + '/dashboard/');
  await page.getByRole('button', { name: 'Reports', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Load model', exact: true })).toBeEnabled();
  await expect(page.getByLabel('Report model', { exact: true })).toHaveValue('0.6B');
  await expect(page.locator('#report-recommendation')).toContainText('in CPU mode because WebGPU is unavailable');
});

for (const task of ['reload', 'chatCompletionStreamInit']) {
  test(`interrupted AI ${task} restores Reports without restarting`, async ({ page }) => {
    await mockReportDevice(page);
    await page.route('**/api/report-data?**', route => route.fulfill({ json: {
      site: { name: 'Test', type: 'web', currency: 'USD' }, from: '2026-09-01', to: '2026-09-08',
      stats: { total_views: 100, unique_visitors: 50 }, goals: [],
    } }));
    await page.goto(origin + '/dashboard/');
    await page.getByRole('button', { name: 'Reports', exact: true }).click();
    await page.evaluate(kind => { window.holdReportWork = kind; }, task);
    await page.getByRole('button', { name: 'Load model', exact: true }).click();
    if (task !== 'reload') {
      await page.getByRole('button', { name: 'Generate report', exact: true }).click();
    }
    await expect.poll(() => page.evaluate(kind => window.reportWorkerMessages.some(message => message.kind === kind), task)).toBe(true);
    await expect.poll(() => page.evaluate(() => sessionStorage.getItem('nanolytica_report_load'))).toBe('/dashboard/');
    await page.evaluate(() => localStorage.removeItem('nanolytica_dash'));
    await page.reload();
    await expect(page.locator('.report-controls .auth-error')).toContainText('previous AI task was interrupted');
    await expect(page.getByRole('button', { name: 'Load model', exact: true })).toBeEnabled();
    expect(await page.evaluate(() => window.reportWorkerMessages)).toEqual([]);
    expect(await page.evaluate(() => sessionStorage.getItem('nanolytica_report_load'))).toBeNull();
    await page.locator('.report-diagnostic summary').click();
    const diagnostic = JSON.parse(await page.getByLabel('Diagnostic details', { exact: true }).inputValue());
    expect(diagnostic.stage).toBe(task === 'reload' ? 'loading' : 'report');
    expect(diagnostic.status).toBe('interrupted');
    expect(diagnostic.category).toBe('cause-unknown-reload-or-termination');
    await page.reload();
    await expect(page.locator('#reports-root')).toHaveCount(0);
  });
}

for (const storageAvailable of [true, false]) {
  test(`report worker failure provides private diagnostics with storage=${storageAvailable}`, async ({ page }) => {
    await mockReportDevice(page);
    await page.addInitScript(available => {
      if (!available) {
        const setItem = Storage.prototype.setItem;
        Storage.prototype.setItem = function(key, value) {
          if (key.startsWith('nanolytica_report_load')) throw new Error('Storage unavailable');
          return setItem.call(this, key, value);
        };
      }
      Object.defineProperty(navigator, 'clipboard', { value: {
        writeText: async text => { window.copiedDiagnostic = text; },
      } });
      window.failReportGeneration = true;
    }, storageAvailable);
    await page.route('**/api/report-data?**', route => route.fulfill({ json: {
      site: { name: 'PRIVATE-SITE', type: 'web', currency: 'USD' }, from: '2026-09-01', to: '2026-09-08',
      stats: { total_views: 123456 }, goals: [],
    } }));
    await page.goto(origin + '/dashboard/');
    await page.getByRole('button', { name: 'Reports', exact: true }).click();
    await page.getByRole('button', { name: 'Load model', exact: true }).click();
    await page.getByRole('button', { name: 'Generate report', exact: true }).click();
    await expect(page.locator('.report-controls .auth-error')).toContainText('worker stopped');
    await page.locator('.report-diagnostic summary').click();
    await page.getByRole('button', { name: 'Copy diagnostic', exact: true }).click();
    await expect(page.locator('.report-diagnostic [role="status"]')).toHaveText('Diagnostic copied.');
    const text = await page.evaluate(() => window.copiedDiagnostic);
    const diagnostic = JSON.parse(text);
    expect(diagnostic).toMatchObject({ model: '4B', stage: 'report', runtime: 'webgpu', status: 'error', category: 'worker-error', contextTokens: 16384 });
    expect(text).not.toMatch(/PRIVATE-SITE|123456|\/dashboard|stats|question|answer|prompt/i);
    await page.evaluate(() => { navigator.clipboard.writeText = async () => { throw new Error('Denied'); }; });
    await page.getByRole('button', { name: 'Copy diagnostic', exact: true }).click();
    await expect(page.locator('.report-diagnostic [role="status"]')).toContainText('Select and copy');
    await expect(page.getByLabel('Diagnostic details', { exact: true })).toHaveValue(text);
    expect(await page.evaluate(() => window.reportWorkerTerminations)).toBe(1);
    expect(await page.evaluate(() => sessionStorage.getItem('nanolytica_report_load'))).toBeNull();
  });
}


test('live refresh preserves details, Alpine tabs, focused input and chart canvas', async ({ page }) => {
  let socket, receiver;
  await page.routeWebSocket('**/dashboard/ws', ws => {
    socket = ws;
    ws.onMessage(message => { receiver = JSON.parse(message).receiver; });
  });
  const fragment = fs.readFileSync(path.join(fixtures, 'visitors-fragment.html'), 'utf8');
  const extra = '<section id="state-test" x-data="{open:false, query:\'\'}"><button id="state-toggle" @click="open=!open">Open panel</button><div id="state-panel" x-show="open"><input aria-label="Draft" x-model="query"></div><details id="native-details"><summary>More information</summary>Details</details><p id="sample">First sample</p></section>';
  await page.route('**/dashboard/fragments/stats?**', route => route.fulfill({ contentType: 'text/html', body: fragment + extra }));
  await page.route('**/dashboard/fragments/page-breakdown?**', route => route.fulfill({ contentType: 'text/html', body: '<p>Page breakdown details</p>' }));
  await page.goto(origin + '/dashboard/');
  await expect.poll(() => receiver).toMatch(/^content-live-/);
  await page.locator('.page-row').first().click();
  await expect(page.getByText('Page breakdown details')).toBeVisible();
  await page.locator('#state-toggle').click();
  await page.locator('#native-details summary').click();
  await page.getByLabel('Draft').fill('Keep my draft');
  await page.evaluate(() => { window.retainedCanvas = document.querySelector('#views-chart canvas'); });
  const updated = await page.evaluate(html => {
    const template = document.createElement('template'); template.innerHTML = html;
    const chart = template.content.querySelector('#views-chart');
    const points = JSON.parse(chart.dataset.chart); points[0].y = 55;
    chart.dataset.chart = JSON.stringify(points);
    return template.innerHTML;
  }, (fragment + extra).replace('First sample', 'Second sample'));
  socket.send(JSON.stringify({ receiver, op: 'inner', content: updated }));
  await expect(page.locator('#sample')).toHaveText('Second sample');
  await expect.poll(() => page.locator('#views-chart').evaluate(el => JSON.parse(el.dataset.chart)[0].y)).toBe(55);
  await expect(page.locator('#state-panel')).toBeVisible();
  await expect(page.getByLabel('Draft')).toBeFocused();
  await expect(page.getByLabel('Draft')).toHaveValue('Keep my draft');
  await expect(page.locator('#native-details')).toHaveJSProperty('open', true);
  await expect(page.getByText('Page breakdown details')).toBeVisible();
  expect(await page.evaluate(() => window.retainedCanvas === document.querySelector('#views-chart canvas'))).toBe(true);
  const stale = receiver;
  await page.evaluate(() => Alpine.store('dash').setPeriod('month'));
  await expect.poll(() => receiver).not.toBe(stale);
  socket.send(JSON.stringify({ receiver: stale, op: 'inner', content: '<p id="stale-frame">Wrong interval</p>' }));
  await expect(page.locator('#stale-frame')).toHaveCount(0);
  await expect(page.getByLabel('Draft')).toHaveValue('');
  await expect(page.locator('#state-panel')).toBeHidden();
});

test('HTTP refresh preserves canvas and legend selection', async ({ page }) => {
  let sample = 0;
  const fragment = fs.readFileSync(path.join(fixtures, 'visitors-fragment.html'), 'utf8');
  await page.route('**/dashboard/fragments/stats?**', route => route.fulfill({ contentType: 'text/html', body: fragment + '<p id="refresh-sample">' + (++sample) + '</p>' }));
  await page.goto(origin + '/dashboard/');
  await expect(page.locator('#refresh-sample')).toHaveText('1');
  await page.locator('.chart-legend button').first().click();
  await page.evaluate(() => { window.oldCanvas = document.querySelector('#views-chart canvas'); Alpine.store('dash').loadContent(); });
  await expect(page.locator('#refresh-sample')).toHaveText('2');
  await expect(page.locator('.chart-legend button').first()).toHaveAttribute('aria-pressed', 'false');
  expect(await page.evaluate(() => window.oldCanvas === document.querySelector('#views-chart canvas'))).toBe(true);
});

test('socket can recover a failed navigation and polling survives a disconnect', async ({ page }) => {
  let socket, receiver;
  await page.clock.install();
  await page.routeWebSocket('**/dashboard/ws', ws => {
    socket = ws;
    ws.onMessage(message => {
      const subscription = JSON.parse(message);
      receiver = subscription.receiver;
      ws.send(JSON.stringify({ receiver, op: 'inner', content: '<p id="socket-recovery">' + subscription.period + '</p>' }));
    });
  });
  await page.route('**/dashboard/fragments/stats?**', route => route.abort('failed'));
  await page.goto(origin + '/dashboard/');
  await expect(page.locator('#socket-recovery')).toHaveText('week');
  await page.evaluate(() => Alpine.store('dash').setPeriod('month'));
  await expect(page.locator('#socket-recovery')).toHaveText('month');
  await expect(page.locator('#content')).toHaveAttribute('aria-busy', 'false');
  await page.route('**/dashboard/fragments/stats?**', route => route.fulfill({ contentType: 'text/html', body: '<p id="poll-recovery">Polling data</p>' }));
  socket.close();
  await expect.poll(() => page.evaluate(() => Alpine.store('dash')._wsConnected)).toBe(false);
  // Keep reconnects closed so the fallback timer is exercised.
  await page.routeWebSocket('**/dashboard/ws', ws => ws.close());
  await page.clock.fastForward(61000);
  await expect(page.locator('#poll-recovery')).toBeVisible();
});


test('weekly heatmap preserves coverage, keyboard selection and its canvas on refresh', async ({ page }, testInfo) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  const html = fs.readFileSync(path.join(fixtures, 'visitors-fragment.html'), 'utf8');
  let sample = 0;
  await page.route('**/dashboard/fragments/stats?**', route => route.fulfill({ contentType: 'text/html', body: html + '<p id="activity-sample">' + (++sample) + '</p>' }));
  await page.goto(origin + '/dashboard/');
  const plot = page.locator('.activity-plot');
  await expect(plot.locator('canvas').first()).toBeVisible();
  await plot.focus();
  await page.keyboard.press('Home');
  await expect(page.locator('.activity-cell-detail')).toContainText('0 views / covered hour');
  await page.keyboard.press('ArrowRight');
  await expect(page.locator('.activity-cell-detail')).toContainText('Monday 01:00');
  await page.keyboard.press('ArrowDown');
  await expect(page.locator('.activity-cell-detail')).toContainText('Tuesday 01:00');
  await page.keyboard.press('End');
  await expect(page.locator('.activity-cell-detail')).toContainText('No covered time');
  await page.locator('#activity-values summary').click();
  await expect(page.locator('.timing-grid')).toBeVisible();
  await page.evaluate(() => { window.heatmapCanvas = document.querySelector('.activity-plot canvas'); Alpine.store('dash').loadContent(); });
  await expect(page.locator('#activity-sample')).toHaveText('2');
  await expect(page.locator('#activity-values')).toHaveJSProperty('open', true);
  await expect(page.locator('.activity-cell-detail')).toContainText('No covered time');
  expect(await page.evaluate(() => window.heatmapCanvas === document.querySelector('.activity-plot canvas'))).toBe(true);
  await page.locator('#activity-values summary').click();
  for (const theme of ['nord', 'adwaita']) {
    await page.evaluate(theme => Alpine.store('dash').setTheme(theme), theme);
    for (const width of [375, 1280]) {
      await page.setViewportSize({ width, height: 900 });
      await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
      await expect(plot.locator('canvas').first()).toBeVisible();
      await page.locator('.visitor-grid-panel').screenshot({ path: testInfo.outputPath('heatmap-' + theme + '-' + width + '.png') });
    }
  }
});

test('top page bars share a track and scale independently of path length', async ({ page }, testInfo) => {
  await page.route('**/dashboard/fragments/stats?**', route => route.fulfill({ contentType: 'text/html', body: fs.readFileSync(path.join(fixtures, 'visitors-fragment.html'), 'utf8') }));
  await page.goto(origin + '/dashboard/');
  await page.evaluate(() => Alpine.store('dash').setTheme('nord'));
  for (const width of [375, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    const bars = await page.locator('.page-bar-track').evaluateAll(els => els.map(el => ({ track: el.getBoundingClientRect().width, fill: el.firstElementChild.getBoundingClientRect().width })));
    expect(bars).toHaveLength(3);
    expect(Math.abs(bars[0].track - bars[1].track)).toBeLessThan(1);
    expect(bars[0].fill / bars[0].track).toBeCloseTo(1, 2);
    expect(bars[1].fill / bars[1].track).toBeCloseTo(.5, 2);
    expect(bars[2].fill).toBe(0);
    await page.locator('#top-pages-section').screenshot({ path: testInfo.outputPath('top-pages-' + width + '.png') });
  }
});

test('site cards open Visitors after browsing Docs', async ({ page }) => {
  for (const [route, file] of [['**/fragments/documents*', 'docs-fragment'], ['**/dashboard/fragments/overview?**', 'overview-fragment'], ['**/dashboard/fragments/stats?**', 'visitors-fragment']]) {
    await page.route(route, route => route.fulfill({ contentType: 'text/html', body: fs.readFileSync(path.join(fixtures, file + '.html'), 'utf8') }));
  }
  await page.goto(origin + '/dashboard/');
  await page.evaluate(() => Alpine.store('dash').switchTab('docs'));
  await expect(page.getByRole('heading', { name: 'Nanolytica Docs' })).toBeVisible();
  await page.evaluate(() => Alpine.store('dash').showOverview());
  await page.locator('.overview-card').first().click();
  await expect(page.locator('#views-chart canvas')).toBeVisible();
  expect(await page.evaluate(() => Alpine.store('dash').tab)).toBe('visitors');
});

test('scrolling over charts moves the page and keeps slider zoom available', async ({ page }, testInfo) => {
  await page.route('**/dashboard/fragments/stats?**', route => route.fulfill({ contentType: 'text/html', body: fs.readFileSync(path.join(fixtures, 'visitors-fragment.html'), 'utf8') }));
  await page.goto(origin + '/dashboard/');
  await page.setViewportSize({ width: 1280, height: 720 });
  for (const selector of ['#views-chart .chart-plot', '.activity-plot']) {
    const plot = page.locator(selector);
    await expect(plot.locator('canvas').first()).toBeVisible();
    await plot.evaluate(el => el.scrollIntoView({ block: 'center' }));
    await plot.hover();
    const before = await page.evaluate(() => scrollY);
    await page.mouse.wheel(0, 220);
    await expect.poll(() => page.evaluate(() => scrollY)).toBeGreaterThan(before + 100);
  }
  const plot = page.locator('#views-chart .chart-plot');
  await plot.evaluate(el => el.scrollIntoView({ block: 'center' }));
  const pixels = () => plot.evaluate(async el => {
    await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
    return [...el.querySelectorAll('canvas')].map(canvas => {
      const data = canvas.toDataURL();
      let hash = 0;
      for (let i = 0; i < data.length; i++) hash = (hash * 31 + data.charCodeAt(i)) | 0;
      return hash;
    }).join();
  });
  await page.mouse.move(0, 0);
  const fullRange = await pixels();
  await plot.screenshot({ path: testInfo.outputPath('zoom-before.png') });
  const bounds = await plot.boundingBox();
  await page.mouse.move(bounds.x + bounds.width - 38, bounds.y + bounds.height - 10);
  await page.mouse.down();
  await page.mouse.move(bounds.x + bounds.width / 4, bounds.y + bounds.height - 10, { steps: 10 });
  await page.mouse.up();
  await page.mouse.move(0, 0);
  await plot.screenshot({ path: testInfo.outputPath('zoom-after.png') });
  await expect.poll(pixels).not.toBe(fullRange);
  await expect(page.getByRole('button', { name: 'Reset zoom' })).toBeVisible();
  await page.getByRole('button', { name: 'Reset zoom' }).click();
  await page.mouse.move(0, 0);
  await expect.poll(pixels).toBe(fullRange);
});

test('audience cards fill responsive rows with consistent edges and spacing', async ({ page }, testInfo) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.route('**/dashboard/fragments/stats?**', route => route.fulfill({ contentType: 'text/html', body: fs.readFileSync(path.join(fixtures, 'visitors-fragment.html'), 'utf8') }));
  await page.goto(origin + '/dashboard/');
  await page.evaluate(() => Alpine.store('dash').setTheme('nord'));
  const grid = page.locator('.dashboard-audience-grid');
  for (const [width, columns] of [[320, 1], [639, 1], [768, 2], [1279, 3], [1280, 2], [1440, 2], [1600, 3], [1920, 3], [2560, 3], [3440, 6], [3840, 6]]) {
    await page.setViewportSize({ width, height: 1080 });
    await grid.scrollIntoViewIfNeeded();
    await expect.poll(() => grid.evaluate(el => getComputedStyle(el).gridTemplateColumns.split(' ').length), { message: `columns at ${width}px` }).toBe(columns);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
    const cards = await grid.locator(':scope > .section-card').evaluateAll(els => els.map(el => {
      const b = el.getBoundingClientRect(); return { top: b.top, bottom: b.bottom, left: b.left, right: b.right };
    }));
    expect(cards).toHaveLength(6);
    for (let i = 0; i < cards.length; i++) {
      const first = cards[Math.floor(i / columns) * columns];
      expect(Math.abs(cards[i].top - first.top)).toBeLessThan(1);
      expect(Math.abs(cards[i].bottom - first.bottom)).toBeLessThan(1);
      if (i % columns) expect(cards[i].left - cards[i - 1].right).toBeCloseTo(20, 0);
      if (i >= columns) expect(cards[i].top - cards[i - columns].bottom).toBeCloseTo(width < 640 ? 16 : 20, 0);
    }
    if ([320, 768, 1920, 3440].includes(width)) await grid.screenshot({ path: testInfo.outputPath('audience-' + width + '.png'), animations: 'disabled' });
  }
});

test('dashboard copy inherits theme colors and loading is prominent', async ({ page }, testInfo) => {
  let release;
  await page.route('**/dashboard/fragments/stats?**', async route => {
    await new Promise(resolve => { release = resolve; });
    await route.fulfill({ contentType: 'text/html', body: '<p>Loaded</p>' });
  });
  await page.goto(origin + '/dashboard/');
  await expect(page.locator('#content')).toHaveClass(/talkdom-loading/);
  await page.emulateMedia({ reducedMotion: 'reduce' });
  const loading = await page.locator('#content').evaluate(el => {
    const style = getComputedStyle(el, '::before'); return { height: style.height, animation: style.animationName };
  });
  expect(loading).toEqual({ height: '4px', animation: 'none' });
  release();
  await expect(page.locator('#content')).not.toHaveClass(/talkdom-loading/);
  for (const name of ['sessions', 'tracking-controls']) {
    const html = fs.readFileSync(path.join(fixtures, name + '-fragment.html'), 'utf8');
    await page.evaluate(html => talkDOM.deliver(document.getElementById('content'), 'apply:', [html, 'inner']), html);
    await page.evaluate(() => Alpine.store('dash').setTheme('nord'));
    const selector = name === 'sessions' ? '.section-description' : '.tracking-option';
    await expect(page.locator(selector).first()).toBeVisible();
    const colors = await page.locator(selector).evaluateAll(els => els.map(el => getComputedStyle(el).color));
    expect(colors.every(color => color !== 'rgb(0, 0, 0)')).toBe(true);
    await page.setViewportSize({ width: 375, height: 900 });
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(375);
    await page.locator('#content').screenshot({ path: testInfo.outputPath(name + '-nord.png') });
  }
});

function chartDetailResponse(url, keys = ['views', 'visitors', 'duration', 'scroll']) {
  const from = Number(url.searchParams.get('start')), to = Number(url.searchParams.get('end'));
  const step = Math.max(1, Math.ceil((to - from) / 1000 / 100));
  if (url.searchParams.get('compare') === '1') keys = [...keys, ...keys.map(key => key + ':previous')];
  return { from, to, timezone: 'Europe/Istanbul', step_seconds: step,
    series: keys.map(key => ({ key, data: Array.from({ length: Math.ceil((to - from) / 1000 / step) }, (_, i) => ({ x: new Date(from + i * step * 1000).toISOString(), y: i % 7 })) })) };
}

test('dense charts fetch finer zoom buckets and retain selection through live refresh', async ({ page }, testInfo) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  const html = fs.readFileSync(path.join(fixtures, 'dense-visitors-fragment.html'), 'utf8');
  let revision = 0;
  await page.route('**/dashboard/fragments/stats?**', route => route.fulfill({ contentType: 'text/html', body: html + '<p id="dense-revision">' + (++revision) + '</p>' }));
  const requests = [];
  await page.route('**/dashboard/api/chart?**', route => {
    const url = new URL(route.request().url()); requests.push(url);
    return route.fulfill({ json: chartDetailResponse(url) });
  });
  await page.goto(origin + '/dashboard/');
  const chart = page.locator('#views-chart');
  await expect(chart).toHaveAttribute('data-chart-points', '100');
  expect(await chart.evaluate(el => JSON.parse(el.dataset.chart).length)).toBe(100);
  await page.getByLabel('Compare previous period', { exact: true }).check();
  await page.evaluate(() => { const dash = Alpine.store('dash'); dash.pathFilter = '/docs'; dash.dimFilters = { browser: 'Firefox' }; dash.filterMatch = 'any'; dash.loadContent(); });
  await page.getByRole('button', { name: 'Zoom in', exact: true }).click();
  await expect(chart.locator('.chart-detail-status')).toContainText('Zoomed');
  expect(requests).toHaveLength(1);
  expect(requests[0].searchParams.get('compare')).toBe('1');
  expect(requests[0].searchParams.get('browser')).toBe('Firefox');
  expect(requests[0].searchParams.get('path')).toBe('/docs');
  expect(requests[0].searchParams.get('match')).toBe('any');
  const span = url => Number(url.searchParams.get('end')) - Number(url.searchParams.get('start'));
  expect(span(requests[0])).toBe(12 * 60 * 60 * 1000);
  await page.getByRole('button', { name: 'Zoom in', exact: true }).click();
  await expect.poll(() => requests.length).toBe(2);
  await expect(chart).toHaveAttribute('aria-busy', 'false');
  expect(span(requests[1])).toBe(6 * 60 * 60 * 1000);
  await page.evaluate(() => { window.denseCanvas = document.querySelector('#views-chart canvas'); Alpine.store('dash').loadContent(); });
  await expect(page.locator('#dense-revision')).toHaveText('3');
  await expect(chart.locator('.chart-detail-status')).toContainText('Zoomed');
  expect(await page.evaluate(() => window.denseCanvas === document.querySelector('#views-chart canvas'))).toBe(true);
  for (const width of [375, 1280]) {
    await page.setViewportSize({ width, height: 900 });
    await chart.scrollIntoViewIfNeeded();
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
    await chart.screenshot({ path: testInfo.outputPath('dense-zoom-' + width + '.png'), animations: 'disabled' });
  }
  await page.getByRole('button', { name: 'Reset zoom' }).click();
  await expect(chart.locator('.chart-detail-status')).not.toContainText('Zoomed');
  await expect(chart).toHaveAttribute('data-chart-points', '100');
});

test('zoom cancels stale responses and offers retry without replacing the chart', async ({ page }) => {
  const html = fs.readFileSync(path.join(fixtures, 'dense-visitors-fragment.html'), 'utf8');
  await page.route('**/dashboard/fragments/stats?**', route => route.fulfill({ contentType: 'text/html', body: html }));
  let pending, requests = 0, fail = false;
  await page.route('**/dashboard/api/chart?**', async route => {
    requests++;
    if (fail) return route.fulfill({ status: 503 });
    const body = chartDetailResponse(new URL(route.request().url()));
    await new Promise(resolve => { pending = resolve; });
    await route.fulfill({ json: body }).catch(() => {});
  });
  await page.goto(origin + '/dashboard/');
  const chart = page.locator('#views-chart');
  const zoom = page.getByRole('button', { name: 'Zoom in', exact: true });
  await zoom.click(); await zoom.click(); await zoom.click();
  await expect.poll(() => requests).toBe(1);
  await page.getByRole('button', { name: 'Reset zoom' }).click();
  pending();
  await expect(chart.locator('.chart-detail-status')).not.toContainText('Zoomed');
  await expect(chart).toHaveAttribute('aria-busy', 'false');
  fail = true;
  await zoom.click();
  await expect(chart.locator('.chart-detail-status')).toContainText('Could not load');
  await expect(chart.locator('canvas').first()).toBeVisible();
  fail = false;
  await page.getByRole('button', { name: 'Retry chart detail' }).click();
  await expect.poll(() => requests).toBe(3);
  pending();
  await expect(chart.locator('.chart-detail-status')).toContainText('Zoomed');
  await expect(page.getByRole('button', { name: 'Retry chart detail' })).toBeHidden();
});

test('bot and combined chart zoom use the correct scope', async ({ page }) => {
  for (const [route, file] of [['**/dashboard/fragments/stats?**', 'dense-visitors'], ['**/dashboard/fragments/bot-stats?**', 'dense-bots'], ['**/dashboard/fragments/consolidated?**', 'dense-combined']]) {
    await page.route(route, route => route.fulfill({ contentType: 'text/html', body: fs.readFileSync(path.join(fixtures, file + '-fragment.html'), 'utf8') }));
  }
  const kinds = [];
  await page.route('**/dashboard/api/chart?**', route => {
    const url = new URL(route.request().url()), kind = url.searchParams.get('kind'); kinds.push(kind);
    const keys = kind === 'bots' ? ['bots'] : [...url.searchParams.get('sites').split(','), 'total'];
    return route.fulfill({ json: chartDetailResponse(url, keys) });
  });
  await page.goto(origin + '/dashboard/');
  await page.evaluate(() => Alpine.store('dash').switchTab('bots'));
  await page.getByRole('button', { name: 'Zoom in', exact: true }).click();
  await expect(page.locator('#bot-views-chart .chart-detail-status')).toContainText('Zoomed');
  await page.evaluate(() => { const dash = Alpine.store('dash'); dash.combinedViews = [{ id: 'combined-test', name: 'All', siteIds: ['11111111-1111-4111-8111-111111111111', '22222222-2222-4222-8222-222222222222'] }]; dash.navigateToSite('combined-test'); });
  await page.getByRole('button', { name: 'Zoom in', exact: true }).click();
  await expect(page.locator('#combined-chart .chart-detail-status')).toContainText('Zoomed');
  expect(kinds).toEqual(['bots', 'combined']);
});

test('public chart slider fetches detail on release and still allows page scrolling', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 720 });
  await page.route('**/public/test', route => route.fulfill({ contentType: 'text/html', body: fs.readFileSync(path.join(fixtures, 'public-dashboard.html'), 'utf8') }));
  await page.route('**/public/*/fragments/stats?**', route => route.fulfill({ contentType: 'text/html', body: fs.readFileSync(path.join(fixtures, 'dense-visitors-fragment.html'), 'utf8') }));
  let requests = 0;
  await page.route('**/public/*/api/chart?**', route => { requests++; return route.fulfill({ json: chartDetailResponse(new URL(route.request().url())) }); });
  await page.goto(origin + '/public/test');
  const plot = page.locator('#views-chart .chart-plot');
  await plot.evaluate(el => el.scrollIntoView({ block: 'center' }));
  await plot.hover();
  const before = await page.evaluate(() => scrollY);
  await page.mouse.wheel(0, 200);
  await expect.poll(() => page.evaluate(() => scrollY)).toBeGreaterThan(before + 100);
  await plot.evaluate(el => el.scrollIntoView({ block: 'center' }));
  // Locate the painted right slider handle, independent of time-axis label width.
  const handle = await plot.locator('canvas').first().evaluate(canvas => {
    const scale = canvas.width / canvas.clientWidth, y = Math.round((canvas.clientHeight - 10) * scale);
    const pixels = canvas.getContext('2d').getImageData(0, y, canvas.width, 1).data;
    for (let x = canvas.width - 1; x > canvas.width / 2; x--) {
      const p = x * 4;
      if (pixels[p] > 200 && pixels[p + 1] > 200 && pixels[p + 2] > 200 && pixels[p + 3] > 150) return { x: x / scale - 1, y: y / scale };
    }
    return null;
  });
  expect(handle).not.toBeNull();
  const b = await plot.boundingBox();
  await page.mouse.move(b.x + handle.x, b.y + handle.y);
  await page.mouse.down();
  await page.mouse.move(b.x + b.width * .4, b.y + handle.y, { steps: 12 });
  expect(requests).toBe(0);
  await page.mouse.up();
  await expect(page.locator('#views-chart .chart-detail-status')).toContainText('Zoomed');
  expect(requests).toBe(1);
});
