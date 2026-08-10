import limits from './tracking-contract.json';
import { onFCP, onINP, onLCP, onTTFB, type Metric } from 'web-vitals';

/**
 * Nanolytica Cloud Analytics Tracker
 * Privacy-first analytics — uses data-site-id (UUID) and /api/collect
 */

(function() {
  'use strict';

  interface AnalyticsPayload {
    readonly page_id?: string;
    readonly sample_seq?: number;
    readonly sample_time?: number;
    readonly record_kind?: string;
    readonly path: string;
    readonly referrer: string;
    readonly screen_size: string;
    readonly user_agent: string;
    readonly duration_sec: number;
    readonly scroll_depth: number;
    readonly site_id: string;
    readonly utm_source?: string;
    readonly utm_medium?: string;
    readonly utm_campaign?: string;
    readonly utm_content?: string;
    readonly utm_term?: string;
    readonly lcp?: number;
    readonly inp?: number;
    readonly cls?: number;
    readonly cls_present?: boolean;
    readonly fcp?: number;
    readonly ttfb?: number;
  }

  interface TrackerConfig {
    readonly endpoint: string;
    readonly doNotTrack: boolean;
    readonly siteId: string;
    readonly trackOutbound: boolean;
    readonly trackDownloads: boolean;
    readonly track404: boolean;
  }

  interface EventPayload {
    readonly site_id: string;
    readonly path: string;
    readonly referrer: string;
    readonly user_agent: string;
    readonly duration_sec: 0;
    readonly scroll_depth: 0;
    readonly event_name: string;
    readonly props?: Record<string, string>;
    readonly value?: number;
  }

  interface TrackOptions {
    readonly value?: number;
  }

  interface EngagementState {
    focusedAt: number;
    accumulated: number;
  }

  interface SampleState {
    id: string;
    startedAt: number;
    sequence: number;
    signature: string;
    base: AnalyticsPayload;
  }

  interface TrackerState {
    isInitialized: boolean;
    engagement: EngagementState;
    maxScrollDepth: number;
    maxScrollBottom: number;
    pageHeight: number;
    lastPath: string;
    page: SampleState | null;
  }

  const API_ENDPOINT: string = '/api/collect';
  // JSON in a safelisted content type avoids a cross-origin OPTIONS request.
  const CONTENT_TYPE: string = 'text/plain;charset=UTF-8';
  const DNT_DISABLED_VALUES: readonly string[] = ['1', 'yes'];

  function detectBaseUrl(): string {
    const currentScript = document.currentScript as HTMLScriptElement | null;
    if (!currentScript) return '';
    const src = currentScript.src;
    if (!src) return '';
    try {
      return new URL(src).origin;
    } catch {
      return '';
    }
  }

  function detectSiteId(): string {
    const currentScript = document.currentScript as HTMLScriptElement | null;
    if (!currentScript) return '';
    return currentScript.getAttribute('data-site-id') || 'legacy:' + (currentScript.getAttribute('data-site') || 'default');
  }

  function isDoNotTrackEnabled(): boolean {
    const navigatorDnt = navigator.doNotTrack;
    const windowDnt = (window as Window & { doNotTrack?: string }).doNotTrack;
    return DNT_DISABLED_VALUES.includes(navigatorDnt || '') ||
           DNT_DISABLED_VALUES.includes(windowDnt || '');
  }

  function isLocalhost(): boolean {
    const hostname = location.hostname;
    return /^localhost$|^127(\.[0-9]+){0,2}\.[0-9]+$|^\[::1?\]$/.test(hostname) ||
           location.protocol === 'file:';
  }

  function isAutomated(): boolean {
    const w = window as Window & {
      _phantom?: unknown;
      __nightmare?: unknown;
      Cypress?: unknown;
    };
    const nav = navigator as Navigator & { webdriver?: boolean };
    return !!(w._phantom || w.__nightmare || nav.webdriver || w.Cypress);
  }

  function hasDataFlag(attr: string): boolean {
    const currentScript = document.currentScript as HTMLScriptElement | null;
    if (!currentScript) return false;
    return currentScript.hasAttribute(attr);
  }

  function getConfig(): TrackerConfig {
    const baseUrl = detectBaseUrl();
    return {
      endpoint: baseUrl + API_ENDPOINT,
      doNotTrack: isDoNotTrackEnabled(),
      siteId: detectSiteId(),
      trackOutbound: hasDataFlag('data-track-outbound'),
      trackDownloads: hasDataFlag('data-track-downloads'),
      track404: hasDataFlag('data-track-404')
    };
  }

  // Engagement time tracking
  function startEngagement(eng: EngagementState): void {
    if (eng.focusedAt < 0) eng.focusedAt = performance.now();
  }

  function pauseEngagement(eng: EngagementState): void {
    if (eng.focusedAt >= 0) {
      eng.accumulated += performance.now() - eng.focusedAt;
      eng.focusedAt = -1;
    }
  }

  function getEngagedMs(eng: EngagementState): number {
    if (eng.focusedAt >= 0) return eng.accumulated + (performance.now() - eng.focusedAt);
    return eng.accumulated;
  }

  function resetEngagement(eng: EngagementState): void {
    eng.accumulated = 0;
    eng.focusedAt = -1;
  }

  // Scroll depth tracking
  function getPageHeight(): number {
    const body = document.body || {} as HTMLElement;
    const html = document.documentElement || {} as HTMLElement;
    return Math.max(
      body.scrollHeight || 0, body.offsetHeight || 0, body.clientHeight || 0,
      html.scrollHeight || 0, html.offsetHeight || 0, html.clientHeight || 0
    );
  }

  function getCurrentScrollBottom(): number {
    const html = document.documentElement || {} as HTMLElement;
    const body = document.body || {} as HTMLElement;
    const viewportHeight = window.innerHeight || html.clientHeight || 0;
    const scrollTop = window.scrollY || html.scrollTop || body.scrollTop || 0;
    return scrollTop + viewportHeight;
  }

  function computeScrollDepth(pageHeight: number, scrollBottom: number): number {
    if (pageHeight <= 0) return 100;
    const viewportHeight = window.innerHeight || document.documentElement.clientHeight || 0;
    if (pageHeight <= viewportHeight) return 100;
    return Math.min(100, Math.round((scrollBottom / pageHeight) * 100));
  }

  // Data collection
  const encoder = new TextEncoder();

  function withinLimit(value: string, bytes: number): boolean {
    return encoder.encode(value).length <= bytes;
  }

  function optionalDimension(value: string, bytes: number): string {
    return withinLimit(value, bytes) ? value : '';
  }

  function boundedUserAgent(): string {
    let value = '';
    let bytes = 0;
    for (const char of navigator.userAgent) {
      bytes += encoder.encode(char).length;
      if (bytes > limits.userAgent) break;
      value += char;
    }
    return value;
  }

  function automaticProps(props: Record<string, string>): Record<string, string> {
    return Object.fromEntries(Object.entries(props).filter(([, value]) => value && withinLimit(value, limits.propValue)));
  }

  function getScreenSize(): string {
    return `${window.innerWidth}x${window.innerHeight}`;
  }

  function getPath(): string {
    return window.location.pathname;
  }

  function boundedPath(path: string): string {
    return withinLimit(path, limits.path) ? path : '/[oversized-path]';
  }

  function automaticURL(value: string, originOnly = false): string {
    try {
      const url = new URL(value);
      if (url.protocol !== 'http:' && url.protocol !== 'https:') return '';
      return url.origin + (originOnly ? '' : url.pathname);
    } catch { return ''; }
  }

  function getReferrer(): string {
    const ref = document.referrer;
    if (!ref) return '';
    try {
      const refUrl = new URL(ref);
      if (refUrl.host === window.location.host) return '';
      return optionalDimension(automaticURL(ref, true), limits.referrer);
    } catch {
      return '';
    }
  }

  function getUserAgent(): string {
    return boundedUserAgent();
  }

  function getUTMParams(): Record<string, string> {
    const params: Record<string, string> = {};
    const search = new URLSearchParams(window.location.search);
    for (const key of ['utm_source', 'utm_medium', 'utm_campaign', 'utm_content', 'utm_term']) {
      const value = search.get(key) || (key === 'utm_source' ? search.get('ref') || search.get('source') : '') || '';
      // URLSearchParams already decodes raw + and %2B correctly. Drop oversized
      // optional dimensions rather than losing every record from the document.
      if (value && withinLimit(value, limits.campaign)) params[key] = value;
    }
    return params;
  }

  // Capture attribution once per document, including its SPA routes.
  let documentUTM: Record<string, string> | null = null;

  function buildPayload(engagedSec: number, scrollDepth: number, path?: string): AnalyticsPayload {
    const payload: AnalyticsPayload = {
      path: boundedPath(path || getPath()),
      referrer: getReferrer(),
      screen_size: getScreenSize(),
      user_agent: getUserAgent(),
      duration_sec: Math.max(0, Math.round(engagedSec)),
      scroll_depth: Math.min(100, Math.max(0, scrollDepth)),
      site_id: config.siteId,
      ...(documentUTM || {})
    };
    return payload;
  }

  // Data transmission
  function sendData(payload: AnalyticsPayload | EventPayload, endpoint: string): void {
    const jsonPayload = JSON.stringify(payload);
    if (typeof navigator.sendBeacon === 'function') {
      const blob = new Blob([jsonPayload], { type: CONTENT_TYPE });
      try { if (navigator.sendBeacon(endpoint, blob)) return; } catch { /* Try fetch below. */ }
    }
    fetch(endpoint, {
      method: 'POST',
      headers: { 'Content-Type': CONTENT_TYPE },
      credentials: 'omit',
      body: jsonPayload,
      keepalive: true
    }).catch(() => {});
  }

  function sendEvent(name: string, props: Record<string, string> | undefined, opts: TrackOptions | undefined, endpoint: string, path = getPath()): void {
    commitNavigation();
    const payload: EventPayload = {
      site_id: config.siteId,
      path: boundedPath(path),
      referrer: getReferrer(),
      user_agent: getUserAgent(),
      duration_sec: 0,
      scroll_depth: 0,
      event_name: name,
      ...(documentUTM || {}),
      ...(props && Object.keys(props).length > 0 ? { props } : {}),
      ...(opts && typeof opts.value === 'number' ? { value: opts.value } : {})
    };
    sendData(payload, endpoint);
  }

  // IDs are held only in memory and identify a page sample, never a person.
  function sampleID(): string {
    const bytes = crypto.getRandomValues(new Uint8Array(16));
    bytes[6] = (bytes[6]! & 15) | 64;
    bytes[8] = (bytes[8]! & 63) | 128;
    const hex = Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('');
    return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
  }

  function newSample(path: string): SampleState {
    return { id: sampleID(), startedAt: Math.floor(Date.now() / 1000), sequence: 0,
      signature: '', base: buildPayload(0, 0, path) };
  }

  function sendSample(sample: SampleState, kind: string, values: Partial<AnalyticsPayload>): void {
    const signature = JSON.stringify(values);
    if (signature === sample.signature) return;
    sample.signature = signature;
    sendData({ ...sample.base, ...values, page_id: sample.id,
      sample_time: sample.startedAt, sample_seq: ++sample.sequence, record_kind: kind }, config.endpoint);
  }

  const state: TrackerState = {
    isInitialized: false,
    engagement: { focusedAt: -1, accumulated: 0 },
    maxScrollDepth: 0, maxScrollBottom: 0, pageHeight: 0, lastPath: '', page: null
  };
  const config = getConfig();
  let documentSample: SampleState | null = null;
  let documentVitals: Partial<AnalyticsPayload> = {};
  let vitalsQueued = false;
  let navDebounceTimer: ReturnType<typeof setTimeout> | null = null;

  function startPage(): void {
    if (documentUTM === null) documentUTM = getUTMParams();
    state.isInitialized = true;
    state.pageHeight = getPageHeight();
    // Do not inherit the previous SPA route's scroll position while its DOM
    // is still on screen. Subsequent scroll/flush samples use the new geometry.
    state.maxScrollBottom = window.innerHeight || document.documentElement.clientHeight;
    state.maxScrollDepth = computeScrollDepth(state.pageHeight, state.maxScrollBottom);
    state.lastPath = getPath();
    state.page = newSample(state.lastPath);
    resetEngagement(state.engagement);
    handleVisibilityFocus();
    sendSample(state.page, 'pageview', { duration_sec: 0, scroll_depth: state.maxScrollDepth });
  }

  function flushEngagement(sampleScroll = true): void {
    if (!state.page) return;
    if (sampleScroll) handleScroll();
    sendSample(state.page, 'engagement', {
      duration_sec: Math.min(86400, Math.max(1, Math.round(getEngagedMs(state.engagement) / 1000))),
      scroll_depth: state.maxScrollDepth
    });
  }

  function flushVitals(): void {
    if (documentSample && Object.keys(documentVitals).length) {
      sendSample(documentSample, 'vitals', documentVitals);
    }
  }

  function handlePageHide(): void {
    flushAutomaticEvents();
    commitNavigation();
    pauseEngagement(state.engagement);
    flushEngagement();
    if (clsObserver) collectCLS(clsObserver.takeRecords());
    flushVitals();
  }

  function handleVisibilityFocus(): void {
    if (!state.isInitialized) return;
    if (document.visibilityState === 'visible' && document.hasFocus()) {
      startEngagement(state.engagement);
    } else {
      pauseEngagement(state.engagement);
    }
  }

  function updateScrollGeometry(): void {
    if (!state.isInitialized || getPath() !== state.lastPath) return;
    state.pageHeight = getPageHeight();
    state.maxScrollBottom = Math.min(state.maxScrollBottom, state.pageHeight);
    state.maxScrollDepth = computeScrollDepth(state.pageHeight, state.maxScrollBottom);
  }

  function handleScroll(): void {
    if (!state.isInitialized || getPath() !== state.lastPath) return;
    state.maxScrollBottom = Math.max(state.maxScrollBottom, getCurrentScrollBottom());
    updateScrollGeometry();
  }

  // Commit the flush, state transition and pageview together after redirects settle.
  function commitNavigation(): void {
    if (navDebounceTimer) clearTimeout(navDebounceTimer);
    navDebounceTimer = null;
    if (!state.isInitialized || getPath() === state.lastPath) return;
    pauseEngagement(state.engagement);
    flushEngagement(false);
    startPage();
  }

  function handleVirtualNavigation(): void {
    if (navDebounceTimer) clearTimeout(navDebounceTimer);
    navDebounceTimer = null;
    if (!state.isInitialized || getPath() === state.lastPath) return;
    navDebounceTimer = setTimeout(commitNavigation, 50);
  }

  interface LayoutShiftEntry extends PerformanceEntry {
    value: number;
    hadRecentInput: boolean;
  }
  let clsObserver: PerformanceObserver | null = null;
  let clsReady = false;
  let clsFirst = 0;
  let clsLast = 0;
  let clsWindow = 0;
  let clsMaximum = 0;

  function collectCLS(entries: PerformanceEntry[]): void {
    for (const entry of entries as LayoutShiftEntry[]) {
      if (entry.hadRecentInput) continue;
      if (clsWindow > 0 && entry.startTime - clsLast < 1000 && entry.startTime - clsFirst < 5000) {
        clsWindow += entry.value;
      } else {
        clsFirst = entry.startTime;
        clsWindow = entry.value;
      }
      clsLast = entry.startTime;
      // Check every entry: buffered batches can span several session windows.
      clsMaximum = Math.max(clsMaximum, clsWindow);
    }
    if (clsReady) publishVital('CLS', clsMaximum);
  }

  function startCLS(): void {
    if (typeof PerformanceObserver === 'undefined' || !PerformanceObserver.supportedEntryTypes?.includes('layout-shift')) return;
    clsReady = true;
    if (!clsObserver) {
      try {
        clsObserver = new PerformanceObserver(list => collectCLS(list.getEntries()));
        clsObserver.observe({ type: 'layout-shift', buffered: true });
      } catch { clsObserver = null; clsReady = false; return; }
    }
    collectCLS(clsObserver.takeRecords());
  }

  function resetDocument(): void {
    clsObserver?.takeRecords();
    clsReady = false;
    clsFirst = clsLast = clsWindow = clsMaximum = 0;
    if (documentUTM === null) documentUTM = getUTMParams();
    documentSample = newSample(getPath());
    documentVitals = {};
  }

  function reportVital(metric: Metric): void {
    publishVital(metric.name, metric.value);
    if (metric.name === 'FCP') startCLS();
  }

  function publishVital(name: string, measurement: number): void {
    if (!Number.isFinite(measurement) || measurement < 0) return;
    const value = Math.min(65535, Math.round(measurement * (name === 'CLS' ? 1000 : 1)));
    documentVitals = { ...documentVitals, [name.toLowerCase()]: value,
      ...(name === 'CLS' ? { cls_present: true } : {}) };
    if (document.visibilityState === 'hidden') { flushVitals(); return; }
    if (!vitalsQueued) {
      vitalsQueued = true;
      queueMicrotask(() => { vitalsQueued = false; flushVitals(); });
    }
  }

  // Auto-tracking: outbound links, file downloads, 404 pages.
  const DOWNLOAD_EXT_RE = /\.(pdf|zip|rar|7z|tar|gz|csv|xlsx?|docx?|pptx?|dmg|exe|mp[34]|mov|wav|avi|mkv)(\?.*)?$/i;

  function extractExt(pathname: string): string {
    const m = DOWNLOAD_EXT_RE.exec(pathname);
    return m ? m[1]!.toLowerCase() : '';
  }

  let automaticTimer: ReturnType<typeof setTimeout> | null = null;
  let pendingAutomatic: Array<() => void> = [];

  function flushAutomaticEvents(): void {
    if (automaticTimer) clearTimeout(automaticTimer);
    automaticTimer = null;
    const pending = pendingAutomatic;
    pendingAutomatic = [];
    for (const send of pending) send();
  }

  function queueAutomaticEvent(ev: MouseEvent, name: string, props: Record<string, string>): void {
    const path = getPath();
    pendingAutomatic.push(() => {
      if (!ev.defaultPrevented) sendEvent(name, props, undefined, config.endpoint, path);
    });
    // A task runs after the complete dispatch, including window handlers.
    // Microtasks can run between native listeners and observe cancellation too early.
    if (!automaticTimer) automaticTimer = setTimeout(flushAutomaticEvents, 0);
  }

  function handleAutoClick(ev: MouseEvent): void {
    if (ev.defaultPrevented) return;
    if (ev.button !== 0 && ev.button !== 1) return;
    const target = ev.target as Element | null;
    if (!target || !target.closest) return;
    const link = target.closest('a') as HTMLAnchorElement | null;
    if (!link || !link.href) return;
    let url: URL;
    try {
      url = new URL(link.href, location.href);
    } catch {
      return;
    }
    if (url.protocol !== 'http:' && url.protocol !== 'https:') return;
    const ext = extractExt(url.pathname);
    if (config.trackDownloads && ext) {
      queueAutomaticEvent(ev, 'nanolytica_file_download', automaticProps({ url: automaticURL(url.href), ext }));
      return;
    }
    if (config.trackOutbound && url.host !== location.host) {
      queueAutomaticEvent(ev, 'nanolytica_outbound', automaticProps({ url: automaticURL(url.href), host: url.host }));
    }
  }

  function maybe404(): void {
    const meta = document.querySelector('meta[name="nanolytica-404"]') as HTMLMetaElement | null;
    const flagged = !!meta && meta.content !== '0' && meta.content !== 'false';
    if (!flagged) return;
    sendEvent('nanolytica_404', automaticProps({ path: location.pathname, referrer: automaticURL(document.referrer, true) }), undefined, config.endpoint);
  }

  // Initialization
  type TrackFn = {
      (): void;
      (name: string, props?: Record<string, string>, opts?: TrackOptions): void;
    };

  function isBrowser(): boolean {
    return typeof window !== 'undefined' &&
           typeof document !== 'undefined' &&
           typeof navigator !== 'undefined';
  }

  function init(): void {
    if (!isBrowser()) return;
    if ((window as Window & { __nanolytica?: boolean }).__nanolytica) return;
    (window as Window & { __nanolytica?: boolean }).__nanolytica = true;
    // Documented integrations remain callable when collection is disabled.
    (window as Window & { Nanolytica?: { track: TrackFn } }).Nanolytica = { track: (() => {}) as TrackFn };
    if (config.doNotTrack) return;
    if (isLocalhost()) return;
    if (isAutomated()) return;
    if (!config.siteId) return;

    resetDocument();
    if (document.readyState === 'loading') {
      document.addEventListener('DOMContentLoaded', startPage, { once: true });
    } else {
      startPage();
    }

    // Register before web-vitals so restored document metrics use the new sample.
    window.addEventListener('pageshow', event => {
      if (!event.persisted) return;
      if (navDebounceTimer) clearTimeout(navDebounceTimer);
      navDebounceTimer = null;
      resetDocument();
      startPage();
    }, true);

    document.addEventListener('visibilitychange', () => {
      if (document.visibilityState === 'hidden') handlePageHide();
      else handleVisibilityFocus();
    });
    window.addEventListener('blur', handleVisibilityFocus);
    window.addEventListener('focus', handleVisibilityFocus);
    // Read scroll positions immediately: delayed callbacks can cross routes or
    // be lost on departure. Growth changes the denominator, not pixels reached.
    document.addEventListener('scroll', handleScroll, { passive: true });
    window.addEventListener('resize', updateScrollGeometry, { passive: true });
    if (typeof ResizeObserver !== 'undefined') {
      const geometryObserver = new ResizeObserver(updateScrollGeometry);
      geometryObserver.observe(document.documentElement);
      const observeBody = () => { if (document.body) geometryObserver.observe(document.body); };
      if (document.body) observeBody();
      else document.addEventListener('DOMContentLoaded', observeBody, { once: true });
    }
    window.addEventListener('pagehide', handlePageHide);

    if (config.trackOutbound || config.trackDownloads) {
      document.addEventListener('click', handleAutoClick, { capture: true });
      document.addEventListener('auxclick', handleAutoClick, { capture: true });
    }
    if (config.track404) {
      if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', maybe404);
      } else {
        maybe404();
      }
    }

    // SPA: intercept History API for automatic navigation detection
    const originalPushState = history.pushState.bind(history);
    const originalReplaceState = history.replaceState.bind(history);

    history.pushState = function(...args: Parameters<typeof history.pushState>) {
      originalPushState(...args);
      handleVirtualNavigation();
    };

    history.replaceState = function(...args: Parameters<typeof history.replaceState>) {
      originalReplaceState(...args);
      handleVirtualNavigation();
    };

    window.addEventListener('popstate', handleVirtualNavigation);

    // Standard document metrics, including BFCache restoration. SPA routes do
    // not create new paint/navigation entries or reset the document's metrics.
    const vitalOptions = { reportAllChanges: true, reportSoftNavs: false };
    onFCP(reportVital, vitalOptions);
    onINP(reportVital, vitalOptions);
    onLCP(reportVital, vitalOptions);
    onTTFB(reportVital, vitalOptions);

    const track = ((...args: unknown[]): void => {
      // No-arg call: existing SPA route-change flush + new pageview.
      if (args.length === 0 || typeof args[0] !== 'string') {
        handleVirtualNavigation();
        return;
      }
      // String-name call: custom event.
      const name = args[0];
      if (!name || name.length > limits.eventName || !/^[a-zA-Z0-9_-]+$/.test(name)) return;
      // Reserve nanolytica_* prefix for internal tracker events (outbound, downloads, 404).
      if (name.startsWith('nanolytica_')) return;
      try {
        const props = args[1] as Record<string, string> | undefined;
        const opts = args[2] as TrackOptions | undefined;
        if (props !== undefined) {
          if (!props || typeof props !== 'object' || Array.isArray(props)) return;
          const entries = Object.entries(props);
          if (entries.length > limits.propCount || entries.some(([key, value]) =>
            !key || key.length > limits.propKey || !/^[a-zA-Z0-9_-]+$/.test(key) ||
            typeof value !== 'string' || !withinLimit(value, limits.propValue))) return;
        }
        if (opts !== undefined && (!opts || typeof opts !== 'object' ||
          (opts.value !== undefined && (typeof opts.value !== 'number' || !Number.isFinite(opts.value) || opts.value < 0)))) return;
        sendEvent(name, props, opts, config.endpoint);
      } catch { /* Invalid integration arguments must not interrupt the host. */ }
    }) as TrackFn;

    (window as Window & { Nanolytica?: { track: TrackFn } }).Nanolytica = { track };
  }

  init();
})();
