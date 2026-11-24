const { test, expect } = require('@playwright/test');
const fs = require('node:fs');
const path = require('node:path');
const tracker = fs.readFileSync(path.join(__dirname, '../../static/js/analytics.min.js'), 'utf8');

async function fixture(page, dnt = '0', attributes = '', url = 'https://fixture.test/?utm_source=newsletter&utm_campaign=launch', automated = false, head = '') {
  const requests = [];
  await page.addInitScript(({ dnt, automated }) => {
    Object.defineProperty(navigator, 'webdriver', { get: () => automated });
    Object.defineProperty(navigator, 'doNotTrack', { get: () => dnt });
  }, { dnt, automated });
  await page.route(new URL(url).origin + '/**', async route => {
    const request = route.request();
    if (request.url().includes('/api/collect')) {
      requests.push(request.postDataJSON());
      await route.fulfill({ status: 204 });
    } else if (request.url().endsWith('/nanolytica.js')) {
      await route.fulfill({ contentType: 'application/javascript', body: tracker });
    } else {
      await route.fulfill({ contentType: 'text/html', body: `<!doctype html><title>Fixture</title>${head}<script defer src="/nanolytica.js" data-site-id="11111111-1111-4111-8111-111111111111" ${attributes}></script><h1>Test page</h1>` });
    }
  });
  await page.goto(url);
  return requests;
}

test('campaigns follow pageviews, SPA engagement and custom events', async ({ page }) => {
  const requests = await fixture(page);
  await expect.poll(() => requests.filter(r => r.record_kind !== 'vitals').length).toBe(1);
  await page.evaluate(() => window.Nanolytica.track('purchase', { plan: 'pro' }, { value: 12 }));
  await expect.poll(() => requests.filter(r => r.record_kind !== 'vitals').length).toBe(2);
  await page.evaluate(() => history.pushState({}, '', '/checkout'));
  await expect.poll(() => requests.filter(r => r.record_kind !== 'vitals').length).toBe(4);
  await page.evaluate(() => {
    window.dispatchEvent(new Event('pagehide'));
    window.dispatchEvent(new Event('pagehide'));
  });
  await expect.poll(() => requests.filter(r => r.record_kind !== 'vitals').length).toBe(5);
  expect(requests.filter(r => !r.event_name && (!r.record_kind || r.record_kind === 'pageview')).map(r => r.path)).toEqual(['/', '/checkout']);
  expect(requests.filter(r => r.duration_sec > 0).map(r => r.path)).toEqual(['/', '/checkout']);
  for (const request of requests) {
    expect(request.utm_source).toBe('newsletter');
    expect(request.utm_campaign).toBe('launch');
  }
  await expect.poll(() => requests.some(r => r.record_kind === 'vitals' && r.cls_present && r.cls === 0)).toBe(true);
});

test('DNT suppresses tracking', async ({ page }) => {
  const requests = await fixture(page, '1');
  await page.evaluate(() => history.pushState({}, '', '/checkout'));
  expect(requests).toHaveLength(0);
  expect(await page.evaluate(() => typeof window.Nanolytica.track)).toBe('function');
});


test('automatic URLs exclude credentials, queries and fragments', async ({ page }) => {
  await page.addInitScript(() => Object.defineProperty(document, 'referrer', {get: () => 'https://referrer.test/private?email=secret#token'}));
  const requests = await fixture(page, '0', 'data-track-outbound data-track-downloads data-track-404');
  await page.evaluate(() => {
    for (const href of ['https://user:secret@other.test/account?email=secret#token', 'https://other.test/report.pdf?signature=secret#token']) {
      const link = document.createElement('a'); link.href = href; document.body.append(link);
      // Capture a link target without allowing a navigation in this privacy fixture.
      const event = new MouseEvent('click', { bubbles: true, cancelable: true });
      Object.defineProperty(event, 'target', { value: link });
      document.dispatchEvent(event);
    }
  });
  await expect.poll(() => requests.filter(r => r.event_name).length).toBe(2);
  expect(requests[0].referrer).toBe('https://referrer.test');
  expect(requests.filter(r => r.event_name).map(r => r.props.url)).toEqual(['https://other.test/account', 'https://other.test/report.pdf']);
});

const pageviews = requests => requests.filter(r => !r.event_name && (!r.record_kind || r.record_kind === 'pageview'));
const engagement = requests => requests.filter(r => r.record_kind === 'engagement');

async function controlledClock(page) {
  await page.addInitScript(() => {
    window.elapsed = 1000;
    window.visible = 'visible';
    Object.defineProperty(performance, 'now', { value: () => window.elapsed });
    Object.defineProperty(document, 'visibilityState', { get: () => window.visible });
    document.hasFocus = () => true;
  });
}

async function visibility(page, visible, elapsed) {
  await page.evaluate(({ visible, elapsed }) => {
    window.elapsed = elapsed;
    window.visible = visible;
    document.dispatchEvent(new Event('visibilitychange', { bubbles: true }));
  }, { visible, elapsed });
}

test('hidden flushes are cumulative, resumable and deduplicated', async ({ page }) => {
  await controlledClock(page);
  const requests = await fixture(page);
  await visibility(page, 'hidden', 11000);
  await expect.poll(() => engagement(requests).length).toBe(1);
  await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent('pagehide')));
  await visibility(page, 'visible', 21000);
  await visibility(page, 'hidden', 31000);
  await expect.poll(() => engagement(requests).length).toBe(2);
  const samples = engagement(requests);
  expect(samples.map(r => r.duration_sec)).toEqual([10, 20]);
  expect(samples.map(r => r.sample_seq)).toEqual([2, 3]);
  expect(samples[0].page_id).toBe(samples[1].page_id);
  expect(samples[0].sample_time).toBe(samples[1].sample_time);
  expect(samples[0].page_id).toBe(pageviews(requests)[0].page_id);
  expect(samples[0].sample_time).toBe(pageviews(requests)[0].sample_time);
  expect(pageviews(requests)).toHaveLength(1);
});

test('cancelled exit keeps collecting and cached restore starts a new visit', async ({ page }) => {
  await controlledClock(page);
  const requests = await fixture(page);
  await page.evaluate(() => {
    window.elapsed = 11000;
    window.addEventListener('beforeunload', event => event.preventDefault());
    window.dispatchEvent(new Event('beforeunload', { cancelable: true }));
  });
  expect(engagement(requests)).toHaveLength(0);
  await visibility(page, 'hidden', 21000);
  await expect.poll(() => engagement(requests).length).toBe(1);
  expect(engagement(requests)[0].duration_sec).toBe(20);
  await page.evaluate(() => {
    window.dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true }));
    window.elapsed = 30000;
    window.visible = 'visible';
    window.dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true }));
  });
  await visibility(page, 'hidden', 35000);
  await expect.poll(() => engagement(requests).length).toBe(2);
  expect(pageviews(requests)).toHaveLength(2);
  expect(engagement(requests)[1].duration_sec).toBe(5);
  expect(engagement(requests)[1].page_id).not.toBe(engagement(requests)[0].page_id);
});

test('SPA redirects and manual tracking commit one transition', async ({ page }) => {
  const requests = await fixture(page);
  await page.evaluate(() => {
    history.pushState({}, '', '/redirect');
    history.replaceState({}, '', '/final');
    window.Nanolytica.track();
    window.Nanolytica.track();
  });
  await expect.poll(() => pageviews(requests).length).toBe(2);
  expect(pageviews(requests).map(r => r.path)).toEqual(['/', '/final']);
  expect(engagement(requests).map(r => r.path)).toEqual(['/']);
  await page.evaluate(() => {
    history.pushState({}, '', '/temporary');
    history.replaceState({}, '', '/final');
    window.Nanolytica.track();
  });
  await page.waitForTimeout(100);
  expect(pageviews(requests)).toHaveLength(2);
  expect(engagement(requests)).toHaveLength(1);
  await page.evaluate(() => {
    history.pushState({}, '', '/last');
    window.dispatchEvent(new PageTransitionEvent('pagehide'));
  });
  await expect.poll(() => engagement(requests).length).toBe(3);
  expect(pageviews(requests).map(r => r.path)).toEqual(['/', '/final', '/last']);
  expect(engagement(requests).map(r => r.path)).toEqual(['/', '/final', '/last']);
});

// Controlled browser entries exercise the bundled library and wire payloads.
async function mockPerformance(page) {
  await controlledClock(page);
  await page.addInitScript(() => {
    const observers = [];
    window.interactions = 0;
    Object.defineProperty(performance, 'interactionCount', { get: () => window.interactions });
    performance.getEntriesByType = type => type === 'navigation' ? [{
      entryType: 'navigation', name: location.href, startTime: 0, responseStart: 500,
      requestStart: 300, activationStart: 0, type: 'navigate', domContentLoadedEventStart: 600
    }] : [];
    window.PerformanceObserver = class {
      static supportedEntryTypes = ['paint', 'layout-shift', 'event', 'first-input', 'largest-contentful-paint'];
      constructor(callback) { this.callback = callback; this.types = []; this.pending = []; observers.push(this); }
      observe(options) { this.types.push(options.type); }
      disconnect() { this.types = []; }
      takeRecords() { return this.pending.splice(0); }
    };
    window.entries = (type, entries, buffered = false) => {
      for (const observer of observers) {
        if (!observer.types.includes(type)) continue;
        const records = entries.map(entry => ({ entryType: type, duration: 0, ...entry }));
        if (buffered) observer.pending.push(...records);
        else observer.callback({ getEntries: () => records });
      }
    };
  });
}

test('standard vitals stay with their document across SPA routes', async ({ page }) => {
  await mockPerformance(page);
  const requests = await fixture(page);
  await page.evaluate(() => {
    window.entries('paint', [{ name: 'first-paint', startTime: 100 }, { name: 'first-contentful-paint', startTime: 250 }]);
  });
  await expect.poll(() => requests.some(r => r.fcp === 250 && r.ttfb === 500)).toBe(true);
  await page.evaluate(() => window.entries('layout-shift', [
    { startTime: 1000, value: 0.2, hadRecentInput: false },
    { startTime: 4000, value: 0.2, hadRecentInput: false },
    { startTime: 4500, value: 0.9, hadRecentInput: true }
  ]));
  await expect.poll(() => requests.some(r => r.cls === 200)).toBe(true);
  await page.evaluate(() => history.pushState({}, '', '/next'));
  await expect.poll(() => pageviews(requests).length).toBe(2);
  await page.evaluate(() => {
    window.elapsed = 10000;
    window.entries('largest-contentful-paint', [{ startTime: 600 }]);
    window.interactions = 50;
    window.entries('event', [
      { name: 'pointerover', startTime: 5000, duration: 2000, interactionId: 0 },
      { name: 'click', startTime: 5500, duration: 900, interactionId: 7 },
      { name: 'pointerup', startTime: 5500, duration: 800, interactionId: 7 },
      { name: 'click', startTime: 6500, duration: 100, interactionId: 14 }
    ], true);
    window.entries('layout-shift', [{ startTime: 4600, value: 0.1, hadRecentInput: false }], true);
  });
  await visibility(page, 'hidden', 11000);
  await expect.poll(() => requests.some(r => r.inp === 100 && r.cls === 300 && r.lcp === 600)).toBe(true);
  const vitals = requests.filter(r => r.record_kind === 'vitals');
  expect(new Set(vitals.map(r => r.page_id)).size).toBe(1);
  expect(vitals.every(r => r.path === '/' && r.duration_sec === 0 && r.scroll_depth === 0)).toBe(true);
  expect(vitals.at(-1)).toMatchObject({ fcp: 250, ttfb: 500, inp: 100, cls: 300, cls_present: true, lcp: 600 });
  expect(engagement(requests).every(r => r.cls_present === undefined && r.fcp === undefined)).toBe(true);
});

test('CLS windows stop after five seconds and absent metrics stay absent', async ({ page }) => {
  await mockPerformance(page);
  const requests = await fixture(page);
  await page.evaluate(() => window.entries('paint', [{ name: 'first-contentful-paint', startTime: 250 }]));
  await expect.poll(() => requests.some(r => r.cls_present)).toBe(true);
  await page.evaluate(() => window.entries('layout-shift', Array.from({ length: 8 }, (_, i) => ({
    startTime: 1000 + i * 900, value: 0.1, hadRecentInput: false
  }))));
  await visibility(page, 'hidden', 11000);
  await expect.poll(() => requests.some(r => r.cls === 600)).toBe(true);
  expect(requests.filter(r => r.record_kind === 'vitals').at(-1).inp).toBeUndefined();
});


test('dismissing a real beforeunload dialog preserves later engagement', async ({ page }) => {
  await controlledClock(page);
  const requests = await fixture(page);
  await page.click('h1');
  await page.evaluate(() => {
    window.elapsed = 11000;
    window.addEventListener('beforeunload', event => { event.preventDefault(); event.returnValue = ''; });
  });
  let dismissed = false;
  page.once('dialog', async dialog => {
    expect(dialog.type()).toBe('beforeunload');
    await dialog.dismiss();
    dismissed = true;
  });
  await page.goto('https://fixture.test/away').catch(error => expect(error.message).toContain('ERR_ABORTED'));
  await expect.poll(() => dismissed).toBe(true);
  expect(new URL(page.url()).pathname).toBe('/');
  expect(engagement(requests)).toHaveLength(0);
  await visibility(page, 'hidden', 21000);
  await expect.poll(() => engagement(requests).length).toBe(1);
  expect(engagement(requests)[0].duration_sec).toBe(20);
});

test('cached restores reset document metrics without replaying the old CLS', async ({ page }) => {
  await mockPerformance(page);
  const requests = await fixture(page);
  await page.evaluate(() => window.entries('paint', [{ name: 'first-contentful-paint', startTime: 250 }]));
  await expect.poll(() => requests.some(r => r.cls_present)).toBe(true);
  await page.evaluate(() => window.entries('layout-shift', [{ startTime: 1000, value: 0.4, hadRecentInput: false }]));
  await visibility(page, 'hidden', 11000);
  await expect.poll(() => requests.some(r => r.cls === 400)).toBe(true);
  const originalID = requests.find(r => r.cls === 400).page_id;
  await page.evaluate(() => {
    history.pushState({}, '', '/restored');
    window.dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true }));
    window.visible = 'visible';
    window.dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true }));
  });
  await expect.poll(() => requests.some(r => r.record_kind === 'vitals' && r.page_id !== originalID && r.cls_present)).toBe(true);
  const restored = requests.filter(r => r.record_kind === 'vitals' && r.page_id !== originalID);
  expect(restored.at(-1)).toMatchObject({ path: '/restored', cls: 0, cls_present: true });
  expect(restored.every(r => r.cls !== 400)).toBe(true);
});

for (const mode of ['dnt', 'localhost', 'automation']) {
  test(`disabled ${mode} integrations remain callable without observers`, async ({ page }) => {
    await page.addInitScript(() => {
      window.observerCount = 0;
      window.originalPushState = history.pushState;
      window.PerformanceObserver = class {
        static supportedEntryTypes = ['paint', 'layout-shift', 'event'];
        constructor() { window.observerCount++; }
        observe() {}
      };
    });
    const requests = await fixture(page, mode === 'dnt' ? '1' : '0', '',
      mode === 'localhost' ? 'http://localhost/' : 'https://fixture.test/', mode === 'automation');
    const result = await page.evaluate(() => {
      window.Nanolytica.track();
      window.Nanolytica.track('purchase', { plan: 'pro' }, { value: 12 });
      return { observers: window.observerCount, historyUnchanged: history.pushState === window.originalPushState };
    });
    expect(result).toEqual({ observers: 0, historyUnchanged: true });
    expect(requests).toHaveLength(0);
  });
}


test('campaign byte limits and decoding stay valid throughout the document', async ({ page }) => {
  const query = new URLSearchParams({ utm_source: 'é'.repeat(128), utm_medium: 'é'.repeat(129), utm_campaign: 'C++', utm_content: 'x'.repeat(257), utm_term: '😀'.repeat(64) });
  const requests = await fixture(page, '0', '', 'https://fixture.test/?' + query);
  await page.evaluate(() => {
    window.Nanolytica.track('purchase');
    history.pushState({}, '', '/next');
    window.dispatchEvent(new PageTransitionEvent('pagehide'));
  });
  await expect.poll(() => requests.filter(r => r.record_kind !== 'vitals').length).toBe(5);
  for (const request of requests) {
    expect(request.utm_source).toBe('é'.repeat(128));
    expect(request.utm_term).toBe('😀'.repeat(64));
    expect(request.utm_campaign).toBe('C++');
    expect(request.utm_medium).toBeUndefined();
    expect(request.utm_content).toBeUndefined();
  }
});

test('raw and escaped campaign spaces decode once', async ({ page }) => {
  const requests = await fixture(page, '0', '', 'https://fixture.test/?utm_source=hello+world&utm_medium=hello%20world&utm_campaign=C%2B%2B');
  await expect.poll(() => pageviews(requests).length).toBe(1);
  expect(requests[0]).toMatchObject({ utm_source: 'hello world', utm_medium: 'hello world', utm_campaign: 'C++' });
});

test('oversized paths and automatic properties cannot reject tracking', async ({ page }) => {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'userAgent', { get: () => '😀'.repeat(150) });
  });
  const requests = await fixture(page, '0', 'data-track-404', 'https://fixture.test/' + 'x'.repeat(2050), false, '<meta name="nanolytica-404" content="1">');
  await expect.poll(() => requests.some(r => r.event_name === 'nanolytica_404')).toBe(true);
  for (const request of requests) {
    expect(request.path).toBe('/[oversized-path]');
    expect(Buffer.byteLength(request.user_agent)).toBe(512);
    for (const value of Object.values(request.props || {})) expect(Buffer.byteLength(value)).toBeLessThanOrEqual(256);
  }
});

test('malformed event arguments do not interrupt host code', async ({ page }) => {
  const requests = await fixture(page);
  await page.evaluate(() => {
    const cycle = {}; cycle.self = cycle;
    for (const props of [cycle, { plan: 'é'.repeat(129) }, [], 'invalid', null]) {
      window.Nanolytica.track('invalid', props);
    }
    window.Nanolytica.track('invalid', {}, { value: NaN });
    window.Nanolytica.track('valid', { plan: 'é'.repeat(128) });
  });
  await expect.poll(() => requests.filter(r => r.event_name).length).toBe(1);
  expect(requests.find(r => r.event_name).event_name).toBe('valid');
});


async function article(page, height) {
  await page.evaluate(height => {
    document.documentElement.style.scrollBehavior = 'auto';
    document.body.style.margin = '0';
    document.body.innerHTML = `<main style="height:${height}px"></main>`;
  }, height);
}

test('scroll depth adjusts after shells and content grow', async ({ page }) => {
  await page.setViewportSize({ width: 800, height: 600 });
  const requests = await fixture(page);
  await article(page, 6000);
  await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent('pagehide')));
  await expect.poll(() => engagement(requests).length).toBe(1);
  expect(engagement(requests)[0].scroll_depth).toBe(10);
  await page.evaluate(() => { window.scrollTo(0, 1800); document.dispatchEvent(new Event('scroll')); window.scrollTo(0, 0); });
  await article(page, 9000);
  await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent('pagehide')));
  await expect.poll(() => engagement(requests).length).toBe(2);
  expect(engagement(requests)[1].scroll_depth).toBe(27);
});

test('scroll then immediate exit captures the bottom', async ({ page }) => {
  await page.setViewportSize({ width: 800, height: 600 });
  const requests = await fixture(page);
  await article(page, 6000);
  await page.evaluate(() => {
    window.scrollTo(0, 6000);
    window.dispatchEvent(new PageTransitionEvent('pagehide'));
  });
  await expect.poll(() => engagement(requests).length).toBe(1);
  expect(engagement(requests)[0].scroll_depth).toBe(100);
});

test('SPA content replacement does not inherit the previous depth', async ({ page }) => {
  await page.setViewportSize({ width: 800, height: 600 });
  const requests = await fixture(page);
  await article(page, 6000);
  await page.evaluate(() => { window.scrollTo(0, 6000); document.dispatchEvent(new Event('scroll')); history.pushState({}, '', '/article'); });
  await expect.poll(() => pageviews(requests).length).toBe(2);
  await article(page, 12000);
  await page.evaluate(() => { window.scrollTo(0, 0); window.dispatchEvent(new PageTransitionEvent('pagehide')); });
  await expect.poll(() => engagement(requests).length).toBe(2);
  expect(engagement(requests).map(r => [r.path, r.scroll_depth])).toEqual([['/', 100], ['/article', 5]]);
});


test('cancelled automatic clicks are suppressed after all listeners run', async ({ page }) => {
  const requests = await fixture(page, '0', 'data-track-outbound data-track-downloads');
  await page.evaluate(() => {
    for (const stage of ['target', 'document', 'window']) {
      for (const type of ['click', 'auxclick']) {
        const link = document.createElement('a'); link.href = 'https://other.test/file.pdf'; document.body.append(link);
        const target = stage === 'target' ? link : stage === 'document' ? document : window;
        target.addEventListener(type, event => event.preventDefault(), { once: true });
        link.dispatchEvent(new MouseEvent(type, { bubbles: true, cancelable: true, button: type === 'click' ? 0 : 1 }));
      }
    }
  });
  await page.waitForTimeout(100);
  expect(requests.filter(r => r.event_name)).toHaveLength(0);
});

test('accepted clicks and middle clicks survive an immediate departure', async ({ page }) => {
  const requests = await fixture(page, '0', 'data-track-outbound data-track-downloads');
  await page.evaluate(() => {
    for (const [type, href] of [['click', 'https://other.test/out'], ['auxclick', 'https://other.test/' + 'x'.repeat(280) + '.pdf']]) {
      const link = document.createElement('a'); link.href = href;
      const event = new MouseEvent(type, { bubbles: true, cancelable: true, button: type === 'click' ? 0 : 1 });
      Object.defineProperty(event, 'target', { value: link });
      document.dispatchEvent(event);
    }
    window.dispatchEvent(new PageTransitionEvent('pagehide'));
  });
  await expect.poll(() => requests.filter(r => r.event_name).length).toBe(2);
  expect(requests.filter(r => r.event_name).map(r => r.event_name)).toEqual(['nanolytica_outbound', 'nanolytica_file_download']);
  expect(requests.find(r => r.event_name === 'nanolytica_file_download').props).toEqual({ ext: 'pdf' });
  await page.waitForTimeout(100);
  expect(requests.filter(r => r.event_name)).toHaveLength(2);
});


test('full document navigation starts fresh campaign attribution', async ({ page }) => {
  const requests = await fixture(page);
  await expect.poll(() => pageviews(requests).length).toBe(1);
  await page.goto('https://fixture.test/fresh');
  await page.evaluate(() => window.Nanolytica.track('purchase'));
  await expect.poll(() => requests.some(r => r.event_name === 'purchase')).toBe(true);
  const fresh = requests.filter(r => r.path === '/fresh');
  expect(fresh.some(r => r.record_kind === 'pageview')).toBe(true);
  expect(fresh.every(r => r.utm_source === undefined && r.utm_campaign === undefined)).toBe(true);
});
