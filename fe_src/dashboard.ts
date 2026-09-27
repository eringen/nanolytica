import type { ChartSource } from './chart-detail';
import { renderChart, renderActivityHeatmap, pruneCharts, type Series, type Point } from './charts';
import { installUpdates, prepareContent, contentReady, contentChanged, liveReceiver } from './dashboard-updates';
/**
 * Nanolytica Cloud Dashboard
 * Uses Alpine.js for reactive UI, talkDOM for HTML fragment loading, Apache ECharts for charts
 */

(function() {
  'use strict';

  type DashboardTab = 'visitors' | 'bots' | 'insights' | 'reports' | 'setup' | 'docs';
  type TimePeriod = 'realtime' | 'today' | 'week' | 'month' | 'year' | 'custom';
  type ChartMetric = 'views' | 'visitors' | 'duration' | 'scroll';
  type InsightSubTab = 'journey' | 'funnels' | 'goals' | 'retention' | 'sessions' | 'performance';
  type DimensionKey = 'browser' | 'os' | 'device' | 'referrer' | 'screen_size' | 'country' | 'utm_source' | 'utm_medium' | 'utm_campaign' | 'utm_content' | 'utm_term';

  interface TalkDOMWS {
    connect: (url: string) => void;
    disconnect: (url: string) => void;
    send: (url: string, msg: unknown) => boolean;
  }

  interface TalkDOM {
    send: (msg: string) => Promise<unknown>;
    methods: Record<string, unknown>;
    deliver: (el: HTMLElement, selector: string, args: unknown[]) => Promise<unknown>;
    ws?: TalkDOMWS;
  }

  interface CombinedView {
    id: string;
    name: string;
    siteIds: string[];
  }

  interface SavedPrefs {
    site?: string;
    tab?: DashboardTab;
    vp?: TimePeriod;
    bp?: TimePeriod;
    is?: InsightSubTab;
    cf?: string;
    ct?: string;
  }

  const AUTO_REFRESH_INTERVAL = 60000;
  const REALTIME_REFRESH_INTERVAL = 10000;
  const TEAM_ID = document.querySelector('meta[name="team-id"]')?.getAttribute('content') || '';
  const STORAGE_KEY = 'nanolytica_dash' + (TEAM_ID ? ':' + TEAM_ID : '');
  const VALID_TABS: readonly DashboardTab[] = ['visitors', 'bots', 'insights', 'reports', 'setup', 'docs'];
  const VALID_INSIGHT_SUBS: readonly InsightSubTab[] = ['journey', 'funnels', 'goals', 'retention', 'sessions', 'performance'];
  const VALID_PERIODS: readonly TimePeriod[] = ['realtime', 'today', 'week', 'month', 'year', 'custom'];

  const PUBLIC_MODE = document.querySelector('meta[name="public-mode"]')?.getAttribute('content') === 'true';
  const BASE_URL = document.querySelector('meta[name="dashboard-base"]')?.getAttribute('content')
    || (PUBLIC_MODE ? window.location.pathname : '/dashboard');

  const ENDPOINTS = {
    stats: BASE_URL + '/fragments/stats',
    botStats: BASE_URL + '/fragments/bot-stats',
    setup: '/dashboard/fragments/setup',
    reports: BASE_URL + '/fragments/reports',
    overview: '/dashboard/fragments/overview',
    sites: '/dashboard/api/sites',
    verifySite: '/dashboard/api/sites/verify',
    pageBreakdown: BASE_URL + '/fragments/page-breakdown',
    topPages: BASE_URL + '/fragments/top-pages',
    insightsJourney: BASE_URL + '/fragments/insights/journey',
    insightsFunnels: BASE_URL + '/fragments/insights/funnels',
    insightsRetention: BASE_URL + '/fragments/insights/retention',
    insightsSessions: BASE_URL + '/fragments/insights/sessions',
    insightsSessionDetail: BASE_URL + '/fragments/insights/session-detail',
    insightsPerformance: BASE_URL + '/fragments/web-vitals',
    insightsGoals: BASE_URL + '/fragments/insights/goals',
    funnelsApi: '/dashboard/api/funnels',
    goalsApi: '/dashboard/api/goals',
    docs: '/fragments/documents'
  };

  const METRIC_CONFIGS: Record<ChartMetric, { label: string; dataAttr: string; colorVar: string; unit: 'count'|'seconds'|'percent' }> = {
    views:    { label: 'Page Views',       dataAttr: 'chart',         colorVar: '--chart-primary',    unit: 'count' },
    visitors: { label: 'Unique Visitors',  dataAttr: 'chartVisitors', colorVar: '--chart-secondary',  unit: 'count' },
    duration: { label: 'Measured engagement', dataAttr: 'chartDuration', colorVar: '--chart-tertiary', unit: 'seconds' },
    scroll:   { label: 'Avg Scroll Depth', dataAttr: 'chartScroll',   colorVar: '--chart-quaternary', unit: 'percent' },
  };

  // ── Chart instances ──

  function destroyAllCharts(): void { pruneCharts(true); }
  function getCSSVar(name: string): string {
    return getComputedStyle(document.documentElement).getPropertyValue(name).trim();
  }
  function chartSource(el: HTMLElement, kind: 'visitors' | 'bots' | 'combined'): ChartSource | undefined {
    if (!el.dataset.chartRange) return;
    try {
      const range = JSON.parse(el.dataset.chartRange) as ChartSource['range'];
      if (!Number.isFinite(range.from) || !Number.isFinite(range.to) || range.to <= range.from) return;
      const dash = Alpine.store('dash') as { getContentUrl: () => string; buildPeriodParams: () => string; site: string; vp: string; getCombinedView: (id: string) => CombinedView | undefined; compareChart: boolean };
      const url = new URL(BASE_URL + '/api/chart', location.origin);
      url.search = kind === 'combined' ? dash.buildPeriodParams() : new URL(dash.getContentUrl(), location.origin).search;
      url.searchParams.set('kind', kind);
      if (kind === 'combined') {
        url.searchParams.set('sites', (dash.getCombinedView(dash.site)?.siteIds || []).join(','));
        url.searchParams.set('period', dash.vp);
      }
      if (kind === 'visitors' && dash.compareChart) url.searchParams.set('compare', '1');
      return { url: teamURL(url.pathname + url.search), range };
    } catch { return; }
  }
  function renderMultiMetricChart(el: HTMLElement, metrics: ChartMetric[]): void {
    const series: Series[] = [];
    const compare = (Alpine.store('dash') as { compareChart: boolean }).compareChart;
    for (const metric of metrics) {
      const cfg = METRIC_CONFIGS[metric];
      const name = metric === 'views' ? (el.dataset.viewsLabel || cfg.label) : cfg.label;
      const color = getCSSVar(cfg.colorVar);
      try {
        series.push({ key: metric, name, data: JSON.parse(el.dataset[cfg.dataAttr] || '[]'), color, unit: cfg.unit });
        const previous = el.dataset['previous' + cfg.dataAttr[0]!.toUpperCase() + cfg.dataAttr.slice(1)];
        if (compare && previous) series.push({ key: metric + ':previous', name: name + ' · previous', data: JSON.parse(previous), color, unit: cfg.unit, previous: true });
      } catch { /* Invalid chart data must not interrupt the dashboard. */ }
    }
    renderChart(el, series, false, chartSource(el, 'visitors'));
  }
  function initCharts(metrics: ChartMetric[]): void {
    pruneCharts();
    const activity = document.getElementById('activity-heatmap');
    if (activity) renderActivityHeatmap(activity);
    const views = document.getElementById('views-chart');
    if (views) renderMultiMetricChart(views, metrics);
    const bots = document.getElementById('bot-views-chart');
    if (bots) renderChart(bots, [{ key: 'bots', name: 'Bot Visits', data: JSON.parse(bots.dataset.chart || '[]'), color: getCSSVar('--chart-secondary'), unit: 'count' }], false, chartSource(bots, 'bots'));
    const combined = document.getElementById('combined-chart');
    if (combined) {
      const colors = ['--chart-primary', '--chart-secondary', '--chart-tertiary', '--chart-quaternary'];
      const sites = JSON.parse(combined.dataset.combinedSites || '[]') as Array<{ id: string; name: string; data: string }>;
      const series: Series[] = sites.map((s, i) => ({ key: s.id, name: s.name, data: JSON.parse(s.data), color: getCSSVar(colors[i % colors.length]!), unit: 'count' }));
      if (series.length > 1) {
        const totals = new Map<string, number | null>();
        for (const s of series) for (const p of s.data) totals.set(p.x, p.y == null ? (totals.get(p.x) ?? null) : (totals.get(p.x) || 0) + p.y);
        series.push({ key: 'total', name: 'Total', data: [...totals].map(([x, y]) => ({ x, y })), color: getCSSVar('--text-secondary'), unit: 'count', previous: true });
      }
      renderChart(combined, series, false, chartSource(combined, 'combined'));
    }
  }
  function initSparklines(): void {
    document.querySelectorAll<HTMLElement>('.overview-sparkline[data-sparkline]').forEach(el => {
      const data = JSON.parse(el.dataset.sparkline || '[]') as Point[];
      renderChart(el, [{ name: 'Views', data, color: getCSSVar('--chart-primary'), unit: 'count' }], true);
    });
  }

  // ── Helpers ──

  function getCSRFToken(): string {
    const meta = document.querySelector('meta[name="csrf-token"]');
    return meta ? meta.getAttribute('content') || '' : '';
  }

  function getUserTz(): string {
    const meta = document.querySelector('meta[name="user-timezone"]');
    const tz = meta?.getAttribute('content') || '';
    if (tz) return tz;
    try { return Intl.DateTimeFormat().resolvedOptions().timeZone; }
    catch { return 'UTC'; }
  }

  function formatLocalDate(date: Date): string {
    const year = date.getFullYear();
    const month = String(date.getMonth() + 1).padStart(2, '0');
    const day = String(date.getDate()).padStart(2, '0');
    return `${year}-${month}-${day}`;
  }

  function isJsonObject(v: unknown): v is Record<string, unknown> {
    return typeof v === 'object' && v !== null && !Array.isArray(v);
  }

  function teamURL(value: string): string {
    if (!TEAM_ID) return value;
    const url = new URL(value, location.origin);
    if (url.origin === location.origin && url.pathname.startsWith('/dashboard/')) url.searchParams.set('team', TEAM_ID);
    return url.pathname + url.search + url.hash;
  }

  function teamFetch(value: string, init?: RequestInit): Promise<Response> {
    return fetch(teamURL(value), init);
  }

  function sendTeamMessage(t: TalkDOM, message: string): Promise<unknown> {
    const contentRequest = message.match(/^content get: (\S+) apply: inner$/);
    if (!contentRequest) return t.send(message.replace(/( get: )([^ ]+)/, (_match, prefix: string, value: string) => prefix + teamURL(value))).catch(handleLoadError);
    const el = document.getElementById('content');
    if (!el) return Promise.resolve();
    const url = teamURL(contentRequest[1]!);
    const request = prepareContent(url);
    el.setAttribute('aria-busy', 'true');
    setUpdateStatus('Updating…');
    return t.deliver(el, 'get:', [url]).then(html => {
      if (!request.finish()) return;
      return t.deliver(el, 'apply:', [html, 'inner']);
    }).catch(handleLoadError).finally(() => {
      if (request.finish()) {
        el.setAttribute('aria-busy', 'false');
        // Let a healthy socket recover a failed HTTP navigation as well.
        (Alpine.store('dash') as { sendSubscription: () => void }).sendSubscription();
      }
    });
  }

  function setUpdateStatus(text: string): void {
    const status = document.getElementById('dashboard-update-status');
    if (status) status.textContent = text;
  }
  function handleLoadError(error: unknown): void {
    if (error instanceof DOMException && error.name === 'AbortError') return;
    setUpdateStatus('Update failed · retrying automatically');
  }

  function td(): TalkDOM | undefined {
    return (window as Window & { talkDOM?: TalkDOM }).talkDOM;
  }

  // ── Alpine Store ──

  const Alpine = window.Alpine!;
  if (!Alpine) throw new Error('Alpine.js not loaded');
  installUpdates(Alpine);

  const navigationViewport = window.matchMedia('(max-width: 1279px)');
  function syncNavigation(open: boolean): void {
    const rail = document.querySelector<HTMLElement>('.dashboard-rail');
    if (!rail) return;
    const modal = navigationViewport.matches && open;
    rail.inert = navigationViewport.matches && !open;
    if (modal) {
      rail.setAttribute('role', 'dialog');
      rail.setAttribute('aria-modal', 'true');
    } else {
      rail.removeAttribute('role');
      rail.removeAttribute('aria-modal');
    }
    document.querySelectorAll<HTMLElement>('.dashboard-main, .dashboard-footer').forEach(el => { el.inert = modal; });
  }
  navigationViewport.addEventListener('change', () => {
    const store = Alpine.store('dash') as { mobileNavOpen: boolean };
    store.mobileNavOpen = false;
    syncNavigation(false);
  });
  document.addEventListener('keydown', event => {
    if (event.key !== 'Tab' || !navigationViewport.matches) return;
    const store = Alpine.store('dash') as { mobileNavOpen: boolean };
    if (!store.mobileNavOpen) return;
    const nodes = Array.from(document.querySelectorAll<HTMLElement>('.dashboard-rail a, .dashboard-rail button, .dashboard-rail [tabindex="0"]')).filter(el => el.getClientRects().length && !el.hasAttribute('disabled'));
    const first = nodes[0], last = nodes[nodes.length - 1];
    if (event.shiftKey && document.activeElement === first) { event.preventDefault(); last?.focus(); }
    else if (!event.shiftKey && document.activeElement === last) { event.preventDefault(); first?.focus(); }
  });
  syncNavigation(false);

  Alpine.store('dash', {
    // State
    tab: 'visitors' as DashboardTab,
    vp: 'week' as TimePeriod,
    bp: 'week' as TimePeriod,
    site: '' as string,
    customFrom: '' as string,
    customTo: '' as string,
    appliedCustomFrom: '',
    appliedCustomTo: '',
    timezone: getUserTz(),
    customDateError: '' as string,
    overview: false as boolean,
    pathFilter: '' as string,
    dimFilters: { browser: '', os: '', device: '', referrer: '', screen_size: '', country: '', utm_source: '', utm_medium: '', utm_campaign: '', utm_content: '', utm_term: '' } as Record<DimensionKey, string>,
    filterMatch: 'all' as string,
    visitorTimingOpen: true,
    visitorGridOpen: true,
    visitorCoverageOpen: true,
    visitorComparisonOpen: true,
    sourceSection: 'all',
    focusSource(section: string): void {
      (this as unknown as { sourceSection: string }).sourceSection = section;
    },
    mobileNavOpen: false,
    openNavigation(): void {
      (this as unknown as { mobileNavOpen: boolean }).mobileNavOpen = true;
      syncNavigation(true);
      requestAnimationFrame(() => document.querySelector<HTMLButtonElement>('.dashboard-rail-close')?.focus());
    },
    closeNavigation(): void {
      const self = this as unknown as { mobileNavOpen: boolean };
      if (!self.mobileNavOpen) return;
      self.mobileNavOpen = false;
      syncNavigation(false);
      document.querySelector<HTMLButtonElement>('.dashboard-menu-toggle')?.focus();
    },
    compareChart: false,
    setChartComparison(enabled: boolean): void {
      const self = this as unknown as { compareChart: boolean; metrics: ChartMetric[] };
      self.compareChart = enabled;
      initCharts(self.metrics);
    },
    metrics: ['views'] as ChartMetric[],
    insightSub: 'journey' as InsightSubTab,
    retentionGranularity: 'week' as string,
    combinedViews: [] as CombinedView[],
    sites: [] as Array<{ id: string; name: string; type: string; platform: string }>,

    // Site type for current selection
    siteType: 'web' as string,
    sitePlatform: '' as string,

    // Page breakdown
    _activeBreakdown: '' as string,

    // Verify modal state
    _verifyInterval: null as ReturnType<typeof setInterval> | null,
    _verifySiteId: '' as string,
    _verifySiteType: 'web' as string,
    _verifyDone: false as boolean,

    // Auto-refresh
    _refreshTimer: null as ReturnType<typeof setInterval> | null,

    // WebSocket
    _wsUrl: '' as string,
    _wsConnected: false as boolean,

    // Computed helpers
    get period(): TimePeriod {
      return (this as unknown as { tab: DashboardTab; bp: TimePeriod; vp: TimePeriod }).tab === 'bots'
        ? (this as unknown as { bp: TimePeriod }).bp
        : (this as unknown as { vp: TimePeriod }).vp;
    },

    get isCombined(): boolean {
      return (this as unknown as { site: string }).site.startsWith('combined-');
    },

    // Preferences
    savePrefs(): void {
      if (PUBLIC_MODE) return;
      try {
        const self = this as unknown as { site: string; tab: DashboardTab; vp: TimePeriod; bp: TimePeriod; customFrom: string; customTo: string; insightSub: InsightSubTab };
        const prefs: SavedPrefs = { site: self.site, tab: self.tab, vp: self.vp, bp: self.bp, cf: self.customFrom, ct: self.customTo, is: self.insightSub };
        localStorage.setItem(STORAGE_KEY, JSON.stringify(prefs));
      } catch { /* storage full */ }
    },

    loadPrefs(): SavedPrefs {
      try {
        const raw = localStorage.getItem(STORAGE_KEY);
        if (!raw) return {};
        return JSON.parse(raw) as SavedPrefs;
      } catch { return {}; }
    },

    // Load site data from DOM data attributes
    loadSiteData(): void {
      const el = document.getElementById('site-selector');
      if (!el) return;
      const self = this as unknown as { sites: Array<{ id: string; name: string; type: string; platform: string }>; combinedViews: CombinedView[] };
      const sitesRaw = el.dataset.sites;
      if (sitesRaw) {
        try { self.sites = JSON.parse(sitesRaw); } catch { /* ignore */ }
      }
      const cvRaw = el.dataset.combinedViews;
      if (cvRaw) {
        try { self.combinedViews = JSON.parse(cvRaw); } catch { /* ignore */ }
      }
    },

    getCombinedView(id: string): CombinedView | undefined {
      return (this as unknown as { combinedViews: CombinedView[] }).combinedViews.find(v => v.id === id);
    },

    // URL building
    getContentUrl(): string {
      const self = this as unknown as { site: string; tab: DashboardTab; vp: TimePeriod; bp: TimePeriod; customFrom: string; customTo: string; pathFilter: string; dimFilters: Record<DimensionKey, string>; filterMatch: string; insightSub: InsightSubTab; retentionGranularity: string };
      const site = encodeURIComponent(self.site);
      const tz = '&tz=' + encodeURIComponent(getUserTz());
      if (self.tab === 'setup') return ENDPOINTS.setup + '?site=' + site;
      if (self.tab === 'reports') return ENDPOINTS.reports + '?site=' + site;
      if (self.tab === 'docs') return ENDPOINTS.docs;
      if (self.tab === 'insights') {
        const subMap: Record<InsightSubTab, string> = {
          journey: ENDPOINTS.insightsJourney,
          funnels: ENDPOINTS.insightsFunnels,
          goals: ENDPOINTS.insightsGoals,
          retention: ENDPOINTS.insightsRetention,
          sessions: ENDPOINTS.insightsSessions,
          performance: ENDPOINTS.insightsPerformance
        };
        const period = self.vp;
        let url = subMap[self.insightSub] + '?period=' + period + '&site=' + site + tz;
        if (period === 'custom' && self.customFrom && self.customTo) {
          url += '&from=' + encodeURIComponent(self.customFrom) + '&to=' + encodeURIComponent(self.customTo);
        }
        if (self.insightSub === 'retention') {
          url += '&granularity=' + self.retentionGranularity;
        }
        return url;
      }
      const endpoint = self.tab === 'bots' ? ENDPOINTS.botStats : ENDPOINTS.stats;
      const period = self.tab === 'bots' ? self.bp : self.vp;
      let url = endpoint + '?period=' + period + '&site=' + site + tz;
      if (period === 'custom' && self.customFrom && self.customTo) {
        url += '&from=' + encodeURIComponent(self.customFrom) + '&to=' + encodeURIComponent(self.customTo);
      }
      if (self.pathFilter && self.tab === 'visitors') {
        url += '&path=' + encodeURIComponent(self.pathFilter);
      }
      if (self.tab === 'visitors') {
        for (const dim of Object.keys(self.dimFilters) as DimensionKey[]) {
          if (self.dimFilters[dim]) url += '&' + dim + '=' + encodeURIComponent(self.dimFilters[dim]);
        }
        if (self.filterMatch === 'any') url += '&match=any';
      }
      return url;
    },

    buildPeriodParams(): string {
      const self = this as unknown as { site: string; tab: DashboardTab; vp: TimePeriod; bp: TimePeriod; customFrom: string; customTo: string };
      const period = self.tab === 'bots' ? self.bp : self.vp;
      let params = 'period=' + period + '&site=' + encodeURIComponent(self.site) + '&tz=' + encodeURIComponent(getUserTz());
      if (period === 'custom' && self.customFrom && self.customTo) {
        params += '&from=' + encodeURIComponent(self.customFrom) + '&to=' + encodeURIComponent(self.customTo);
      }
      return params;
    },

    // Actions
    switchTab(t: string): void {
      (this as unknown as { closeNavigation: () => void }).closeNavigation();
      const self = this as unknown as { tab: DashboardTab; savePrefs: () => void; loadContent: () => void };
      self.tab = t as DashboardTab;
      self.savePrefs();
      self.loadContent();
    },

    switchInsightSub(sub: string): void {
      const self = this as unknown as { insightSub: InsightSubTab; savePrefs: () => void; loadContent: () => void };
      if (!VALID_INSIGHT_SUBS.includes(sub as InsightSubTab)) return;
      self.insightSub = sub as InsightSubTab;
      self.savePrefs();
      self.loadContent();
    },

    setRetentionGranularity(g: string): void {
      const self = this as unknown as { retentionGranularity: string; loadContent: () => void };
      self.retentionGranularity = g;
      self.loadContent();
    },

    expandSession(sessionId: string): void {
      const self = this as unknown as { site: string };
      const el = document.getElementById('session-detail-' + sessionId);
      if (!el) return;
      if (el.children.length > 0) { el.innerHTML = ''; return; }
      const t = td();
      if (t) sendTeamMessage(t, 'session-detail-' + sessionId + ' get: ' + ENDPOINTS.insightsSessionDetail + '?session=' + encodeURIComponent(sessionId) + '&site=' + encodeURIComponent(self.site) + ' apply: inner');
    },

    loadSessionPage(page: number): void {
      const self = this as unknown as { getContentUrl: () => string };
      const t = td();
      if (t) sendTeamMessage(t, 'content get: ' + self.getContentUrl() + '&page=' + page + ' apply: inner');
    },

    selectFunnel(id: string): void {
      const self = this as unknown as { getContentUrl: () => string };
      const t = td();
      if (t) sendTeamMessage(t, 'content get: ' + self.getContentUrl() + '&funnel=' + encodeURIComponent(id) + ' apply: inner');
    },

    createFunnel(siteId: string, csrf: string): void {
      const form = document.getElementById('funnel-form') as HTMLFormElement;
      if (!form) return;
      const name = (form.querySelector('[name="funnel_name"]') as HTMLInputElement)?.value;
      const stepInputs = form.querySelectorAll('[name="step_path"]') as NodeListOf<HTMLInputElement>;
      const steps: Array<{path: string}> = [];
      stepInputs.forEach(inp => { if (inp.value.trim()) steps.push({ path: inp.value.trim() }); });
      if (!name || steps.length < 2) return;
      teamFetch(ENDPOINTS.funnelsApi, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
        credentials: 'same-origin',
        body: JSON.stringify({ site_id: siteId, name, steps })
      }).then(r => { if (r.ok) { document.getElementById('funnel-modal')?.classList.remove('show'); (this as unknown as { loadContent: () => void }).loadContent(); } });
    },

    deleteFunnel(id: string, csrf: string): void {
      teamFetch(ENDPOINTS.funnelsApi + '?id=' + encodeURIComponent(id), {
        method: 'DELETE',
        headers: { 'X-CSRF-Token': csrf },
        credentials: 'same-origin'
      }).then(r => { if (r.ok) (this as unknown as { loadContent: () => void }).loadContent(); });
    },

    createGoal(siteId: string, csrf: string): void {
      const form = document.getElementById('goal-form') as HTMLFormElement;
      if (!form) return;
      const name = (form.querySelector('[name="goal_name"]') as HTMLInputElement)?.value?.trim();
      const kindEl = form.querySelector('[name="goal_kind"]:checked') as HTMLInputElement | null;
      const kind = kindEl?.value || 'pageview';
      if (!name) return;
      const body: Record<string, unknown> = { site_id: siteId, name, kind };
      if (kind === 'pageview') {
        const path = (form.querySelector('[name="goal_path"]') as HTMLInputElement)?.value?.trim();
        const op = (form.querySelector('[name="goal_match_op"]') as HTMLSelectElement)?.value || 'eq';
        if (!path) return;
        body.path = path;
        body.match_op = op;
      } else {
        const ev = (form.querySelector('[name="goal_event_name"]') as HTMLInputElement)?.value?.trim();
        if (!ev) return;
        body.event_name = ev;
      }
      teamFetch(ENDPOINTS.goalsApi, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
        credentials: 'same-origin',
        body: JSON.stringify(body)
      }).then(r => { if (r.ok) { document.getElementById('goal-modal')?.classList.remove('show'); (this as unknown as { loadContent: () => void }).loadContent(); } });
    },

    deleteGoal(id: string, csrf: string): void {
      if (!confirm('Delete this goal?')) return;
      teamFetch(ENDPOINTS.goalsApi + '?id=' + encodeURIComponent(id), {
        method: 'DELETE',
        headers: { 'X-CSRF-Token': csrf },
        credentials: 'same-origin'
      }).then(r => { if (r.ok) (this as unknown as { loadContent: () => void }).loadContent(); });
    },

    setPeriod(p: string): void {
      const self = this as unknown as { tab: DashboardTab; vp: TimePeriod; bp: TimePeriod; customFrom: string; customTo: string; customDateError: string; savePrefs: () => void; loadContent: () => void; startAutoRefresh: () => void };
      if (self.tab === 'bots') { self.bp = p as TimePeriod; } else { self.vp = p as TimePeriod; }
      self.savePrefs();
      self.startAutoRefresh();
      if (p === 'custom') {
        self.customDateError = '';
        if (!self.customFrom || !self.customTo) {
          // Pre-fill with yesterday → today so the picker isn't blank
          const today = new Date();
          const yesterday = new Date(today);
          yesterday.setDate(today.getDate() - 1);
          self.customFrom = formatLocalDate(yesterday);
          self.customTo = formatLocalDate(today);
        }
        return;
      }
      self.loadContent();
    },

    applyCustomDate(): void {
      const self = this as unknown as { customFrom: string; customTo: string; appliedCustomFrom: string; appliedCustomTo: string; customDateError: string; savePrefs: () => void; loadContent: () => void };
      if (!self.customFrom || !self.customTo) {
        self.customDateError = 'Choose both start and end dates.';
        return;
      }
      if (self.customFrom > self.customTo) {
        self.customDateError = 'End date must be on or after the start date.';
        return;
      }
      self.customDateError = '';
      self.appliedCustomFrom = self.customFrom;
      self.appliedCustomTo = self.customTo;
      self.savePrefs();
      self.loadContent();
    },

    loadContent(): void {
      const self = this as unknown as { tab: DashboardTab; vp: TimePeriod; bp: TimePeriod; customFrom: string; customTo: string; isCombined: boolean; loadCombinedContent: () => void; getContentUrl: () => string; _wsConnected: boolean; sendSubscription: () => void };
      const period = self.tab === 'bots' ? self.bp : self.vp;
      if (period === 'custom' && (!self.customFrom || !self.customTo)) return;
      if (self.tab === 'reports' && document.getElementById('reports-root')) {
        if (self._wsConnected) self.sendSubscription();
        return;
      }
      if (self.isCombined) { self.loadCombinedContent(); return; }
      const t = td();
      const send = () => { if (t) sendTeamMessage(t, 'content get: ' + self.getContentUrl() + ' apply: inner'); };
      if (self.tab === 'reports') {
        loadReportsBundle().then(send).catch((err: unknown) => console.error(err));
      } else {
        send();
      }
      if (self._wsConnected) self.sendSubscription();
    },

    loadCombinedContent(): void {
      const self = this as unknown as { site: string; vp: TimePeriod; customFrom: string; customTo: string; getCombinedView: (id: string) => CombinedView | undefined; _wsConnected: boolean; sendSubscription: () => void };
      const view = self.getCombinedView(self.site);
      if (!view) return;
      let url = BASE_URL + '/fragments/consolidated?sites=' + view.siteIds.map(encodeURIComponent).join(',') + '&period=' + self.vp + '&tz=' + encodeURIComponent(getUserTz());
      if (self.vp === 'custom' && self.customFrom && self.customTo) {
        url += '&from=' + encodeURIComponent(self.customFrom) + '&to=' + encodeURIComponent(self.customTo);
      }
      const t = td();
      if (t) sendTeamMessage(t, 'content get: ' + url + ' apply: inner');
      if (self._wsConnected) self.sendSubscription();
    },

    showOverview(): void {
      const self = this as unknown as { overview: boolean };
      self.overview = true;
      const t = td();
      if (t) sendTeamMessage(t, 'content get: ' + ENDPOINTS.overview + '?tz=' + encodeURIComponent(getUserTz()) + ' apply: inner');
    },

    selectSite(siteId: string): void {
      const self = this as unknown as { site: string; siteType: string; sitePlatform: string; overview: boolean; sites: Array<{ id: string; name: string; type: string; platform: string }>; savePrefs: () => void; loadContent: () => void };
      self.overview = false;
      self.site = siteId;
      const found = self.sites.find(s => s.id === siteId);
      if (found) {
        self.siteType = found.type || 'web';
        self.sitePlatform = found.platform || '';
      }
      const url = new URL(window.location.href);
      url.searchParams.set('site', siteId);
      history.replaceState(null, '', url.toString());
      self.savePrefs();
      self.loadContent();
    },

    navigateToSite(siteId: string): void {
      const self = this as unknown as { tab: DashboardTab; selectSite: (id: string) => void };
      self.tab = 'visitors';
      self.selectSite(siteId);
    },

    getSiteName(siteId: string): string {
      const self = this as unknown as { sites: Array<{ id: string; name: string }>; combinedViews: CombinedView[] };
      const found = self.sites.find(s => s.id === siteId);
      if (found) return found.name;
      const cv = self.combinedViews.find(v => v.id === siteId);
      if (cv) return cv.name;
      // Settings page fallback: look up name from site row data attributes
      const row = document.querySelector(`[data-settings-site-id="${siteId}"]`);
      if (row) {
        const nameEl = row.querySelector('.font-medium');
        if (nameEl && nameEl.textContent) return nameEl.textContent.trim();
      }
      return siteId;
    },

    getSiteSubtitle(siteId: string): string {
      const self = this as unknown as { combinedViews: CombinedView[] };
      if (siteId.startsWith('combined-')) {
        const cv = self.combinedViews.find(v => v.id === siteId);
        return cv ? cv.siteIds.length + ' sites combined' : siteId;
      }
      return siteId;
    },

    hasMultipleSites(): boolean {
      return (this as unknown as { sites: Array<{ id: string }> }).sites.length > 1;
    },

    // Page breakdown
    togglePageBreakdown(path: string): void {
      const self = this as unknown as { _activeBreakdown: string; loadPageBreakdown: (p: string) => void };
      if (self._activeBreakdown === path) {
        self._activeBreakdown = '';
      } else {
        self._activeBreakdown = path;
        self.loadPageBreakdown(path);
      }
    },

    loadPageBreakdown(path: string, refresh = false): void {
      const self = this as unknown as { buildPeriodParams: () => string; site: string };
      const url = ENDPOINTS.pageBreakdown + '?site=' + encodeURIComponent(self.site) + '&path=' + encodeURIComponent(path) + '&' + self.buildPeriodParams();
      const row = document.querySelector('.page-row[data-page-path="' + CSS.escape(path) + '"]') as HTMLElement | null;
      if (!row) return;
      const container = row.closest('.page-accordion-item')?.querySelector('.page-breakdown-container') as HTMLElement | null;
      if (!container) return;
      if (container.childNodes.length && !refresh) return;
      if (!container.childNodes.length) container.innerHTML = '<div class="loading-state" style="padding:1rem">Loading...</div>';
      const recId = 'bd-' + path.replace(/[^a-zA-Z0-9]/g, '_');
      container.setAttribute('receiver', recId);
      const t = td();
      if (t) t.deliver(container, 'get:apply:', [teamURL(url), 'inner']).catch((error: unknown) => {
        if (error instanceof DOMException && error.name === 'AbortError') return;
        if (!refresh) container.replaceChildren();
      });
    },

    // Pagination
    loadTopPages(page: number): void {
      const self = this as unknown as { buildPeriodParams: () => string; dimFilters: Record<DimensionKey, string>; filterMatch: string; pathFilter: string };
      let url = ENDPOINTS.topPages + '?' + self.buildPeriodParams() + '&page=' + page;
      if (self.pathFilter) url += '&path=' + encodeURIComponent(self.pathFilter);
      for (const dim of Object.keys(self.dimFilters) as DimensionKey[]) {
        if (self.dimFilters[dim]) url += '&' + dim + '=' + encodeURIComponent(self.dimFilters[dim]);
      }
      if (self.filterMatch === 'any') url += '&match=any';
      const section = document.getElementById('top-pages-section');
      if (!section) return;
      section.setAttribute('receiver', 'top-pages-section');
      const t = td();
      if (t) sendTeamMessage(t, 'top-pages-section get: ' + url + ' apply: outer');
    },

    // Filters
    searchPaths(query: string): void {
      const self = this as unknown as { buildPeriodParams: () => string; pathFilter: string };
      const url = BASE_URL + '/fragments/page-paths?' + self.buildPeriodParams() + '&q=' + encodeURIComponent(query) + '&current=' + encodeURIComponent(self.pathFilter);
      const t = td();
      if (t) sendTeamMessage(t, 'path-dropdown get: ' + url + ' apply: inner');
    },

    selectPathFilter(path: string): void {
      const self = this as unknown as { pathFilter: string; loadContent: () => void };
      self.pathFilter = path;
      self.loadContent();
    },

    clearPathFilter(): void {
      const self = this as unknown as { selectPathFilter: (p: string) => void };
      self.selectPathFilter('');
    },

    searchDim(dim: string, query: string): void {
      const self = this as unknown as { buildPeriodParams: () => string; dimFilters: Record<DimensionKey, string> };
      const url = BASE_URL + '/fragments/dimension-values?' + self.buildPeriodParams() + '&dimension=' + dim + '&q=' + encodeURIComponent(query) + '&current=' + encodeURIComponent(self.dimFilters[dim as DimensionKey] || '');
      const t = td();
      if (t) sendTeamMessage(t, 'dim-list-' + dim + ' get: ' + url + ' apply: inner');
    },

    selectDimFilter(dim: string, value: string): void {
      const self = this as unknown as { dimFilters: Record<DimensionKey, string>; loadContent: () => void };
      self.dimFilters[dim as DimensionKey] = value;
      self.loadContent();
    },

    clearDimFilter(dim: string): void {
      const self = this as unknown as { selectDimFilter: (d: string, v: string) => void };
      self.selectDimFilter(dim, '');
    },

    get activeFilterEntries(): Array<{ key: string; label: string; value: string }> {
      const LABELS: Record<string, string> = { browser: 'Browser', os: 'OS', device: 'Device', referrer: 'Source', screen_size: 'Screen Size', country: 'Location', utm_source: 'UTM Source', utm_medium: 'Medium', utm_campaign: 'Campaign', utm_content: 'Content', utm_term: 'Term' };
      const OP_LABELS: Record<string, string> = { '!~': 'not contains', '!': 'is not', '~': 'contains', '^': 'starts with' };
      const self = this as unknown as { pathFilter: string; dimFilters: Record<DimensionKey, string> };
      const entries: Array<{ key: string; label: string; value: string }> = [];
      if (self.pathFilter) entries.push({ key: 'path', label: 'Path', value: self.pathFilter });
      for (const [dim, raw] of Object.entries(self.dimFilters)) {
        if (!raw) continue;
        let opLabel = '';
        let displayVal = raw;
        if (raw.startsWith('!~')) { opLabel = OP_LABELS['!~']!; displayVal = raw.slice(2); }
        else if (raw.startsWith('!')) { opLabel = OP_LABELS['!']!; displayVal = raw.slice(1); }
        else if (raw.startsWith('~')) { opLabel = OP_LABELS['~']!; displayVal = raw.slice(1); }
        else if (raw.startsWith('^')) { opLabel = OP_LABELS['^']!; displayVal = raw.slice(1); }
        else if (raw.startsWith('/') && raw.endsWith('/') && raw.length > 2) { opLabel = 'matches'; displayVal = raw.slice(1, -1); }
        const label = LABELS[dim] || dim;
        const value = opLabel ? opLabel + ' ' + displayVal : displayVal;
        entries.push({ key: dim, label, value });
      }
      return entries;
    },

    removeFilter(key: string): void {
      const self = this as unknown as { clearPathFilter: () => void; clearDimFilter: (d: string) => void };
      if (key === 'path') { self.clearPathFilter(); } else { self.clearDimFilter(key); }
    },

    // Chart metrics
    toggleMetric(metric: string): void {
      const self = this as unknown as { metrics: ChartMetric[]; reRenderChart: () => void };
      const m = metric as ChartMetric;
      const idx = self.metrics.indexOf(m);
      if (idx >= 0 && self.metrics.length > 1) {
        self.metrics.splice(idx, 1);
      } else if (idx < 0) {
        self.metrics.push(m);
      }
      self.reRenderChart();
    },

    setMetric(metric: string): void {
      const self = this as unknown as { metrics: ChartMetric[]; reRenderChart: () => void };
      self.metrics = [metric as ChartMetric];
      self.reRenderChart();
    },

    reRenderChart(): void {
      const self = this as unknown as { metrics: ChartMetric[]; saveChartMetrics: () => void };
      const el = document.getElementById('views-chart');
      if (el) renderMultiMetricChart(el, self.metrics);
      self.saveChartMetrics();
    },

    saveChartMetrics(): void {
      if (PUBLIC_MODE) return;
      const self = this as unknown as { metrics: ChartMetric[] };
      teamFetch('/dashboard/api/chart-metrics', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'X-CSRF-Token': getCSRFToken() },
        body: 'metrics=' + encodeURIComponent(self.metrics.join(',')),
      }).catch(() => {});
    },

    loadSavedChartMetrics(): void {
      const self = this as unknown as { metrics: ChartMetric[] };
      const meta = document.querySelector('meta[name="chart-metrics"]');
      if (!meta) return;
      const val = meta.getAttribute('content');
      if (!val) return;
      const all: ChartMetric[] = ['views', 'visitors', 'duration', 'scroll'];
      const parsed = val.split(',').filter(m => all.includes(m as ChartMetric)) as ChartMetric[];
      if (parsed.length > 0) self.metrics = parsed;
    },

    // Timezone
    setTimezone(tz: string): void {
      (this as unknown as { timezone: string }).timezone = tz;
      const meta = document.querySelector('meta[name="user-timezone"]');
      if (meta) meta.setAttribute('content', tz);
      if (!PUBLIC_MODE) {
        teamFetch('/dashboard/api/timezone', {
          method: 'PUT',
          headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'X-CSRF-Token': getCSRFToken() },
          body: 'timezone=' + encodeURIComponent(tz),
        }).catch(() => {});
      }
      const self = this as unknown as { loadContent: () => void };
      self.loadContent();
    },

    // Theme
    setTheme(theme: string): void {
      document.documentElement.setAttribute('data-theme', theme);
      localStorage.setItem('nanolytica-theme', theme);
      const self = this as unknown as { metrics: ChartMetric[] };
      initCharts(self.metrics);
      if (!PUBLIC_MODE) {
        teamFetch('/dashboard/api/theme', {
          method: 'PUT',
          headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'X-CSRF-Token': getCSRFToken() },
          body: 'theme=' + encodeURIComponent(theme),
        }).catch(() => {});
      }
    },

    // Sort overview
    sortCards(mode: string): void {
      const grid = document.getElementById('overview-sites-grid');
      if (!grid) return;
      const cards = Array.from(grid.querySelectorAll('.overview-card')) as HTMLElement[];
      cards.sort((a, b) => {
        if (mode === 'most') return (parseInt(b.dataset.visitors || '0', 10)) - (parseInt(a.dataset.visitors || '0', 10));
        if (mode === 'least') return (parseInt(a.dataset.visitors || '0', 10)) - (parseInt(b.dataset.visitors || '0', 10));
        return (a.dataset.siteName || '').localeCompare(b.dataset.siteName || '');
      });
      cards.forEach(card => grid.appendChild(card));
    },

    // Site management
    submitAddSite(name: string, siteType: string, platform: string, errorRef: { value: string }): void {
      const self = this as unknown as { site: string; siteType: string; sitePlatform: string; sites: Array<{ id: string; name: string; type: string; platform: string }>; savePrefs: () => void; loadContent: () => void; startVerify: (siteId: string, siteType: string) => void };
      if (!name.trim()) { errorRef.value = 'Site name is required.'; return; }
      if (siteType === 'native' && !platform) { errorRef.value = 'Please select a platform.'; return; }
      const body = new URLSearchParams();
      body.set('site_name', name.trim());
      body.set('site_type', siteType || 'web');
      if (platform) body.set('platform', platform);
      teamFetch(ENDPOINTS.sites, {
        method: 'POST',
        headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'X-CSRF-Token': getCSRFToken() },
        body: body.toString()
      })
        .then(res => res.json())
        .then((raw: unknown) => {
          if (!isJsonObject(raw)) { errorRef.value = 'Unexpected server response.'; return; }
          const data = raw as { error?: string; site_id?: string; site_name?: string; site_type?: string; platform?: string };
          if (data.error) { errorRef.value = data.error; return; }
          if (isSettingsPage()) { window.location.reload(); return; }
          if (data.site_id) {
            self.sites.push({ id: data.site_id, name: data.site_name || data.site_id, type: data.site_type || 'web', platform: data.platform || '' });
            self.site = data.site_id;
            self.siteType = data.site_type || 'web';
            self.sitePlatform = data.platform || '';
            const url = new URL(window.location.href);
            url.searchParams.set('site', data.site_id);
            history.replaceState(null, '', url.toString());
            (Alpine.store('modals') as Record<string, boolean>).addSite = false;
            self.startVerify(data.site_id, data.site_type || 'web');
          }
        })
        .catch(() => { errorRef.value = 'Failed to add site. Please try again.'; });
    },

    submitDeleteSite(confirmName: string, expectedName: string, errorRef: { value: string }): void {
      const self = this as unknown as { site: string; sites: Array<{ id: string; name: string; type: string; platform: string }>; combinedViews: CombinedView[]; overview: boolean; hasMultipleSites: () => boolean; showOverview: () => void; loadContent: () => void; savePrefs: () => void };
      if (confirmName.trim() !== expectedName) { errorRef.value = 'Name does not match.'; return; }
      const siteId = self.site;
      if (!siteId) return;

      const afterDelete = () => {
        if (self.sites.length === 0 && self.combinedViews.length === 0) {
          (Alpine.store('modals') as Record<string, boolean>).deleteSite = false;
          window.location.href = teamURL('/dashboard/');
          return;
        }
        (Alpine.store('modals') as Record<string, boolean>).deleteSite = false;
        if (self.overview) { self.showOverview(); return; }
        self.site = self.sites[0]?.id || self.combinedViews[0]?.id || '';
        if (self.hasMultipleSites()) {
          const url = new URL(window.location.href);
          url.searchParams.delete('site');
          history.replaceState(null, '', url.toString());
          try { const prefs = JSON.parse(localStorage.getItem(STORAGE_KEY) || '{}'); delete prefs.site; localStorage.setItem(STORAGE_KEY, JSON.stringify(prefs)); } catch { /* ignore */ }
          self.showOverview();
          return;
        }
        const url = new URL(window.location.href);
        url.searchParams.set('site', self.site);
        history.replaceState(null, '', url.toString());
        self.savePrefs();
        self.loadContent();
      };

      if (siteId.startsWith('combined-')) {
        teamFetch('/dashboard/api/combined-views?id=' + encodeURIComponent(siteId), {
          method: 'DELETE', headers: { 'X-CSRF-Token': getCSRFToken() }
        })
          .then(res => res.json())
          .then((raw: unknown) => {
            if (!isJsonObject(raw)) { errorRef.value = 'Unexpected server response.'; return; }
            const data = raw as { error?: string };
            if (data.error) { errorRef.value = data.error; return; }
            self.combinedViews = self.combinedViews.filter(v => v.id !== siteId);
            afterDelete();
          })
          .catch(() => { errorRef.value = 'Network error.'; });
        return;
      }

      teamFetch(ENDPOINTS.sites + '?id=' + encodeURIComponent(siteId), {
        method: 'DELETE', headers: { 'X-CSRF-Token': getCSRFToken() }
      })
        .then(res => res.json())
        .then((raw: unknown) => {
          if (!isJsonObject(raw)) { errorRef.value = 'Unexpected server response.'; return; }
          const data = raw as { error?: string };
          if (data.error) { errorRef.value = data.error; return; }
          if (isSettingsPage()) { window.location.reload(); return; }
          self.sites = self.sites.filter(s => s.id !== siteId);
          afterDelete();
        })
        .catch(() => { errorRef.value = 'Failed to delete site.'; });
    },

    submitCreateCombinedView(name: string, selectedIds: string[], errorRef: { value: string }): void {
      const self = this as unknown as { site: string; combinedViews: CombinedView[]; savePrefs: () => void; loadContent: () => void };
      if (!name.trim()) { errorRef.value = 'Please enter a name.'; return; }
      if (selectedIds.length < 2) { errorRef.value = 'Select at least 2 sites.'; return; }
      teamFetch('/dashboard/api/combined-views', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': getCSRFToken() },
        body: JSON.stringify({ name: name.trim(), siteIds: selectedIds })
      })
        .then(res => res.json())
        .then((raw: unknown) => {
          if (!isJsonObject(raw)) { errorRef.value = 'Unexpected server response.'; return; }
          const data = raw as { id?: string; name?: string; siteIds?: string[]; error?: string };
          if (data.error) { errorRef.value = data.error; return; }
          const view: CombinedView = { id: data.id!, name: data.name!, siteIds: data.siteIds! };
          self.combinedViews.push(view);
          self.site = view.id;
          const url = new URL(window.location.href);
          url.searchParams.set('site', view.id);
          history.replaceState(null, '', url.toString());
          (Alpine.store('modals') as Record<string, boolean>).combinedView = false;
          self.savePrefs();
          self.loadContent();
        })
        .catch(() => { errorRef.value = 'Network error.'; });
    },

    // Verify polling
    startVerify(siteId: string, siteType: string = 'web'): void {
      const self = this as unknown as { _verifyInterval: ReturnType<typeof setInterval> | null; _verifySiteId: string; _verifySiteType: string; _verifyDone: boolean; stopVerify: () => void };
      self.stopVerify();
      self._verifySiteId = siteId;
      self._verifySiteType = siteType;
      self._verifyDone = false;
      (Alpine.store('modals') as Record<string, boolean>).verify = true;
      self._verifyInterval = setInterval(() => {
        teamFetch(ENDPOINTS.verifySite + '?site=' + encodeURIComponent(siteId), { credentials: 'same-origin' })
          .then(r => r.json())
          .then((raw: unknown) => {
            const d = isJsonObject(raw) ? raw as { ok?: boolean } : { ok: false };
            if (d.ok) { self.stopVerify(); self._verifyDone = true; }
          })
          .catch(() => {});
      }, 3000);
    },

    stopVerify(): void {
      const self = this as unknown as { _verifyInterval: ReturnType<typeof setInterval> | null };
      if (self._verifyInterval !== null) { clearInterval(self._verifyInterval); self._verifyInterval = null; }
    },

    finishVerify(): void {
      const self = this as unknown as { stopVerify: () => void; site: string };
      self.stopVerify();
      (Alpine.store('modals') as Record<string, boolean>).verify = false;
      window.location.href = teamURL('/dashboard/?site=' + encodeURIComponent(self.site));
    },

    // WebSocket
    connectWebSocket(): boolean {
      if (PUBLIC_MODE) return false;
      const self = this as unknown as { _wsUrl: string };
      const t = td();
      if (!t?.ws) return false;
      const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
      self._wsUrl = proto + '//' + location.host + teamURL('/dashboard/ws');
      return true;
    },

    sendSubscription(): void {
      const self = this as unknown as { _wsConnected: boolean; _wsUrl: string; tab: DashboardTab; vp: TimePeriod; bp: TimePeriod; customFrom: string; customTo: string; site: string; siteType: string; isCombined: boolean; pathFilter: string; dimFilters: Record<DimensionKey, string>; filterMatch: string; getCombinedView: (id: string) => CombinedView | undefined };
      if (!self._wsConnected || !self._wsUrl || !contentReady()) return;
      const t = td();
      if (!t?.ws) return;
      const period = self.tab === 'bots' ? self.bp : self.vp;
      t.ws.send(self._wsUrl, {
        action: 'subscribe',
        receiver: liveReceiver(),
        site: self.isCombined ? '' : self.site,
        tab: (Alpine.store('dash') as { overview: boolean }).overview ? 'overview' : self.tab,
        period,
        tz: getUserTz(),
        site_type: self.isCombined ? 'web' : self.siteType,
        filters: {
          path: self.pathFilter || '',
          browser: self.dimFilters.browser || '',
          os: self.dimFilters.os || '',
          device: self.dimFilters.device || '',
          referrer: self.dimFilters.referrer || '',
          screen_size: self.dimFilters.screen_size || '',
          country: self.dimFilters.country || '',
          utm_source: self.dimFilters.utm_source || '',
          utm_medium: self.dimFilters.utm_medium || '',
          utm_campaign: self.dimFilters.utm_campaign || '',
          utm_content: self.dimFilters.utm_content || '',
          utm_term: self.dimFilters.utm_term || '',
          match: self.filterMatch || 'all',
        },
        custom_from: period === 'custom' ? self.customFrom : '',
        custom_to: period === 'custom' ? self.customTo : '',
        combined_sites: self.isCombined ? (self.getCombinedView(self.site)?.siteIds || []) : [],
      });
    },

    // Lifecycle
    startAutoRefresh(): void {
      const self = this as unknown as { _refreshTimer: ReturnType<typeof setInterval> | null; _wsConnected: boolean; overview: boolean; tab: DashboardTab; vp: TimePeriod; bp: TimePeriod; showOverview: () => void; loadContent: () => void; connectWebSocket: () => boolean; sendSubscription: () => void };
      if (self._refreshTimer !== null) clearInterval(self._refreshTimer);
      // Set up the URL for the subscribed content receiver
      self.connectWebSocket();
      // If WS already open, notify server of current subscription state
      if (self._wsConnected) self.sendSubscription();
      // Keep polling timer: handles overview refreshes + WS fallback
      const period = self.tab === 'bots' ? self.bp : self.vp;
      const interval = period === 'realtime' ? REALTIME_REFRESH_INTERVAL : AUTO_REFRESH_INTERVAL;
      self._refreshTimer = setInterval(() => {
        if (document.hidden || !contentReady()) return;
        if (self.overview) { self.showOverview(); }
        else if (self.tab !== 'setup' && self.tab !== 'reports' && self.tab !== 'docs' && (!self._wsConnected || self.tab === 'insights')) { self.loadContent(); }
      }, interval);
    },

    cleanup(): void {
      const self = this as unknown as { _refreshTimer: ReturnType<typeof setInterval> | null; _wsConnected: boolean; _wsUrl: string; stopVerify: () => void };
      if (self._refreshTimer !== null) { clearInterval(self._refreshTimer); self._refreshTimer = null; }
      self.stopVerify();
      destroyAllCharts();
      if (self._wsUrl) {
        td()?.ws?.disconnect(self._wsUrl);
        self._wsConnected = false;
      }
    }
  });

  // Modal store
  Alpine.store('modals', {
    addSite: false,
    deleteSite: false,
    combinedView: false,
    verify: false,
  });

  function isSettingsPage(): boolean {
    return document.getElementById('settings-site-list') !== null
      || document.querySelector('[data-settings-add-site]') !== null;
  }

  // ── Content update handler ──

  let reportsBundlePromise: Promise<void> | null = null;
  let reportsBundleLoaded = false;

  function loadReportsBundle(): Promise<void> {
    if (reportsBundleLoaded) return Promise.resolve();
    if (!reportsBundlePromise) {
      reportsBundlePromise = new Promise<void>((resolve, reject) => {
        const script = document.createElement('script');
        const dashboardScript = document.querySelector('script[src*="/static/js/dashboard.min.js"]');
        const version = dashboardScript ? new URL((dashboardScript as HTMLScriptElement).src, window.location.href).searchParams.get('v') : '';
        script.src = '/static/js/reports.bundle.js' + (version ? '?v=' + encodeURIComponent(version) : '');
        script.dataset.reportsBundle = 'true';
        script.onload = () => { reportsBundleLoaded = true; resolve(); };
        script.onerror = () => reject(new Error('Unable to load the report tools'));
        document.head.appendChild(script);
      });
    }
    return reportsBundlePromise;
  }

  function ensureReportsBundle(root: HTMLElement): void {
    loadReportsBundle().then(() => Alpine.initTree(root)).catch((err: unknown) => console.error(err));
  }

  function onContentUpdate(): void {
    pruneCharts();
    const reportsRoot = document.getElementById('reports-root');
    if (reportsRoot) {
      ensureReportsBundle(reportsRoot);
      return;
    }
    const store = Alpine.store('dash') as { metrics: ChartMetric[]; _activeBreakdown: string; loadPageBreakdown: (path: string, refresh: boolean) => void };
    if (store._activeBreakdown) store.loadPageBreakdown(store._activeBreakdown, true);
    initCharts(store.metrics);
    initSparklines();
    // Alpine's observer initializes inserted nodes; morph keeps existing components.

  }

  // ── Init ──

  function init(): void {
    if (typeof window === 'undefined') return;

    const store = Alpine.store('dash') as {
      tab: DashboardTab; vp: TimePeriod; bp: TimePeriod; site: string;
      customFrom: string; customTo: string; overview: boolean; metrics: ChartMetric[];
      insightSub: InsightSubTab;
      sites: Array<{ id: string; name: string; type: string; platform: string }>;
      loadPrefs: () => SavedPrefs; loadSiteData: () => void; loadSavedChartMetrics: () => void;
      hasMultipleSites: () => boolean; showOverview: () => void; loadContent: () => void;
      selectSite: (id: string) => void; savePrefs: () => void; startAutoRefresh: () => void; cleanup: () => void;
    };

    store.loadSavedChartMetrics();
    store.loadSiteData();

    // Auto-detect timezone on first visit (meta tag empty = not set yet)
    const tzMeta = document.querySelector('meta[name="user-timezone"]');
    if (tzMeta && !tzMeta.getAttribute('content')) {
      try {
        const detected = Intl.DateTimeFormat().resolvedOptions().timeZone;
        if (detected) {
          tzMeta.setAttribute('content', detected);
          if (!PUBLIC_MODE) {
            teamFetch('/dashboard/api/timezone', {
              method: 'PUT',
              headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'X-CSRF-Token': getCSRFToken() },
              body: 'timezone=' + encodeURIComponent(detected),
            }).catch(() => {});
          }
        }
      } catch { /* browser doesn't support Intl */ }
    }

    // Theme selector (settings page)
    const themeSelect = document.querySelector('[data-theme-selector]') as HTMLSelectElement | null;
    if (themeSelect) {
      const saved = localStorage.getItem('nanolytica-theme') || 'nanolytica';
      themeSelect.value = saved;
    }

    // Settings panel handled by Alpine x-init in settings.templ

    const contentEl = document.getElementById('content');
    if (!contentEl) return;

    contentEl.addEventListener('talkdom:done', event => {
      const detail = (event as CustomEvent).detail;
      if (detail.originalReceiver !== contentEl || detail.selector === 'get:') return;
      if (detail.selector !== 'apply:' || contentChanged()) onContentUpdate();
      setUpdateStatus((Alpine.store('dash') as { _wsConnected: boolean })._wsConnected ? 'Live updates connected' : 'Updated just now');
    });

    // WebSocket events (dispatched by talkdom-ws on receiver elements, bubble to document)
    document.addEventListener('talkdom:ws:open', () => {
      const s = Alpine.store('dash') as { _wsConnected: boolean; sendSubscription: () => void };
      s._wsConnected = true;
      s.sendSubscription();
    });
    document.addEventListener('talkdom:ws:close', () => {
      const s = Alpine.store('dash') as { _wsConnected: boolean };
      s._wsConnected = false;
      setUpdateStatus('Reconnecting · periodic updates active');
      // polling timer continues as fallback; talkdom-ws will auto-reconnect
    });

    // A query-specific alias rejects late frames from the previous selection.
    if (!PUBLIC_MODE) {
      const socketURL = (location.protocol === 'https:' ? 'wss:' : 'ws:') + '//' + location.host + teamURL('/dashboard/ws');
      contentEl.setAttribute('receiver', 'content ' + liveReceiver() + ' ws: ' + socketURL);
    }

    // Restore preferences
    const prefs = store.loadPrefs();
    const urlSite = new URLSearchParams(window.location.search).get('site');

    if (store.sites.length > 0) {
      const allIds = [...store.sites.map(s => s.id), ...(store as unknown as { combinedViews: CombinedView[] }).combinedViews.map(v => v.id)];
      const savedPrefValid = prefs.site && allIds.includes(prefs.site);
      const targetSite = urlSite || (savedPrefValid ? prefs.site as string : null) || store.sites[0]!.id;

      if (store.hasMultipleSites() && !urlSite && !savedPrefValid) {
        store.showOverview();
        store.startAutoRefresh();
        return;
      }

      // Set site state without triggering loadContent (init calls it below)
      store.site = targetSite;
      const found = store.sites.find(s => s.id === targetSite);
      if (found) {
        (store as unknown as { siteType: string; sitePlatform: string }).siteType = found.type || 'web';
        (store as unknown as { sitePlatform: string }).sitePlatform = found.platform || '';
      }
      const url = new URL(window.location.href);
      url.searchParams.set('site', store.site);
      history.replaceState(null, '', url.toString());
    }

    if (prefs.tab && VALID_TABS.includes(prefs.tab) && !(PUBLIC_MODE && prefs.tab === 'setup')) store.tab = prefs.tab;
    if (prefs.vp && VALID_PERIODS.includes(prefs.vp)) store.vp = prefs.vp;
    if (prefs.bp && VALID_PERIODS.includes(prefs.bp)) store.bp = prefs.bp;
    if (prefs.is && VALID_INSIGHT_SUBS.includes(prefs.is)) store.insightSub = prefs.is;
    if (prefs.cf) store.customFrom = prefs.cf;
    if (prefs.ct) store.customTo = prefs.ct;
    (store as unknown as { appliedCustomFrom: string }).appliedCustomFrom = store.customFrom;
    (store as unknown as { appliedCustomTo: string }).appliedCustomTo = store.customTo;

    if (PUBLIC_MODE && new URLSearchParams(window.location.search).get('tab') === 'reports') {
      store.tab = 'reports';
      store.vp = 'month';
    }

    try {
      if (sessionStorage.getItem('nanolytica_report_load') === location.pathname) store.tab = 'reports';
    } catch { /* Recovery is optional when storage is unavailable. */ }

    store.startAutoRefresh();
    store.loadContent();
  }

  // Start Alpine manually (auto-start stripped from CDN build)
  Alpine.start();

  init();

  window.addEventListener('pagehide', () => {
    const store = Alpine.store('dash') as { cleanup: () => void };
    store.cleanup();
  });
})();
