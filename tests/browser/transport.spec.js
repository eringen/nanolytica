const { test, expect } = require('@playwright/test');
const http = require('node:http');
const fs = require('node:fs');
const path = require('node:path');
const tracker = fs.readFileSync(path.join(__dirname, '../../static/js/analytics.min.js'));

test.use({ launchOptions: { args: ['--host-resolver-rules=MAP page.test 127.0.0.1,MAP collector.test 127.0.0.1', '--no-proxy-server'] } });

for (const transport of ['beacon', 'false', 'missing', 'throw']) {
  test(`cross-origin ${transport} delivers bounded JSON without preflights`, async ({ page }) => {
    const requests = [], preflights = [], contentTypes = [], errors = [];
    page.on('console', message => { if (message.type() === 'error') errors.push(message.text()); });
    page.on('pageerror', error => errors.push(error.message));
    let port;
    const server = http.createServer((req, res) => {
      if (req.url === '/nanolytica.js') { res.setHeader('Content-Type', 'application/javascript'); res.end(tracker); return; }
      if (req.url === '/api/collect') {
        // Match the collector's credentialed Origin-echo CORS contract.
        res.setHeader('Access-Control-Allow-Origin', req.headers.origin || '');
        res.setHeader('Access-Control-Allow-Credentials', 'true');
        res.setHeader('Access-Control-Allow-Headers', 'Content-Type');
        res.setHeader('Access-Control-Allow-Methods', 'POST, OPTIONS');
        // Refuse preflights to reproduce the failure seen in PageSpeed.
        if (req.method === 'OPTIONS') { preflights.push(req.headers.origin); res.writeHead(403).end(); return; }
        contentTypes.push(req.headers['content-type']);
        let body = '';
        req.on('data', chunk => body += chunk);
        req.on('end', () => { requests.push(JSON.parse(body)); res.writeHead(204).end(); });
        return;
      }
      res.setHeader('Content-Type', 'text/html');
      if (req.url === '/destination') { res.end('<!doctype html><title>Destination</title>'); return; }
      res.end(`<!doctype html><title>Cross origin</title><script defer src="http://collector.test:${port}/nanolytica.js" data-site-id="11111111-1111-4111-8111-111111111111" data-track-outbound></script><a href="http://collector.test:${port}/destination">Leave</a>`);
    });
    await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
    port = server.address().port;
    try {
      await page.addInitScript(mode => {
        Object.defineProperty(navigator, 'webdriver', { get: () => false });
        if (mode === 'false') navigator.sendBeacon = () => false;
        if (mode === 'missing') Object.defineProperty(navigator, 'sendBeacon', { value: undefined });
        if (mode === 'throw') navigator.sendBeacon = () => { throw new Error('unavailable'); };
      }, transport);
      await page.goto(`http://page.test:${port}/?utm_campaign=${'x'.repeat(257)}`);
      await expect.poll(() => requests.filter(r => r.record_kind === 'pageview').length).toBe(1);
      await page.evaluate(() => window.Nanolytica.track('purchase', { plan: 'é'.repeat(128) }));
      await expect.poll(() => requests.some(r => r.event_name === 'purchase')).toBe(true);
      await page.click('a');
      await expect.poll(() => requests.some(r => r.event_name === 'nanolytica_outbound')).toBe(true);
      expect(preflights).toEqual([]);
      expect(contentTypes.every(value => value === 'text/plain;charset=UTF-8' || value === 'text/plain;charset=utf-8')).toBe(true);
      expect(errors).toEqual([]);
      for (const request of requests) {
        expect(request.utm_campaign).toBeUndefined();
        for (const value of Object.values(request.props || {})) expect(Buffer.byteLength(value)).toBeLessThanOrEqual(256);
      }
    } finally {
      server.closeAllConnections();
      await new Promise(resolve => server.close(resolve));
    }
  });
}
