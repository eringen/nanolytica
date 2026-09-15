import type { Series, Point } from './charts';

export type ChartRange = { from: number; to: number; timezone: string };
export type ChartSource = { url: string; range: ChartRange };
type Detail = ChartRange & { step_seconds: number; series: { key: string; data: Point[] }[] };

// One bounded detail response per chart. Stale requests never replace a newer selection.
export class ChartDetail {
  base: Series[] = [];
  source: ChartSource;
  selection: { from: number; to: number } | undefined;
  private detail: Detail | undefined;
  private controller: AbortController | undefined;
  private timer: ReturnType<typeof setTimeout> | undefined;
  private revision = 0;
  private loadedAt = 0;
  private status: HTMLParagraphElement;
  private retry: HTMLButtonElement;

  constructor(private el: HTMLElement, source: ChartSource, private redraw: () => void) {
    this.source = source;
    this.status = document.createElement('p');
    this.status.className = 'chart-detail-status'; this.status.setAttribute('role', 'status');
    this.retry = document.createElement('button'); this.retry.type = 'button';
    this.retry.className = 'chart-reset'; this.retry.textContent = 'Retry chart detail'; this.retry.hidden = true;
    this.retry.onclick = () => this.schedule();
    el.append(this.status, this.retry);
  }

  update(base: Series[], source: ChartSource): void {
    const scope = (url: string): string => { const u = new URL(url, location.origin); u.searchParams.delete('compare'); return u.href; };
    if (scope(source.url) !== scope(this.source.url)) { this.cancel(); this.selection = undefined; this.detail = undefined; }
    else if (source.url !== this.source.url) { this.cancel(); this.detail = undefined; this.loadedAt = 0; }
    this.base = base; this.source = source;
    if (this.selection && (this.selection.to <= source.range.from || this.selection.from >= source.range.to)) {
      this.cancel(); this.selection = undefined; this.detail = undefined;
    }
    if (this.selection && !this.controller && !this.timer && Date.now() - this.loadedAt > 5000) this.schedule();
    if (!this.selection) this.describe();
  }

  zoom(start: number, end: number): void {
    this.cancel(); this.detail = undefined; this.loadedAt = 0;
    if (start <= 0 && end >= 100) { this.selection = undefined; this.retry.hidden = true; this.describe(); this.redraw(); return; }
    const { from, to } = this.source.range;
    const a = Math.max(from, Math.floor((from + (to - from) * start / 100) / 1000) * 1000);
    const b = Math.min(to, Math.ceil((from + (to - from) * end / 100) / 1000) * 1000);
    this.selection = { from: a, to: Math.max(a + 1000, b) };
    this.schedule();
    this.redraw();
  }

  series(): Series[] {
    if (!this.detail) return this.base;
    const detail = this.detail;
    const byKey = new Map(detail.series.map(s => [s.key, s.data]));
    return this.base.map(s => {
      const points = byKey.get(s.key || '');
      if (!points) return s;
      const outside = s.data.filter(p => { const at = Date.parse(p.x); return at < detail.from || at >= detail.to; });
      return { ...s, data: [...outside, ...points].sort((a, b) => Date.parse(a.x) - Date.parse(b.x)) };
    });
  }

  private describe(): void {
    const points = this.detail?.series[0]?.data.length || this.base[0]?.data.length || 0;
    const seconds = this.detail?.step_seconds || Math.ceil((this.source.range.to - this.source.range.from) / 1000 / Math.max(1, points));
    const hours = Math.floor(seconds / 3600), minutes = Math.floor(seconds % 3600 / 60), remainder = seconds % 60;
    const interval = [hours ? hours + 'h' : '', minutes ? minutes + 'm' : '', remainder ? remainder + 's' : ''].filter(Boolean).join(' ');
    this.status.textContent = `${points} intervals · ${interval} each · ${this.source.range.timezone}${this.selection ? ' · Zoomed' : ''}`;
    this.el.dataset.chartPoints = String(points);
  }

  private schedule(): void {
    this.cancel();
    if (!this.selection) return;
    this.status.textContent = 'Loading finer chart detail…'; this.retry.hidden = true;
    this.el.setAttribute('aria-busy', 'true');
    this.timer = setTimeout(() => { this.timer = undefined; void this.load(); }, 250);
  }

  private async load(): Promise<void> {
    if (!this.selection) return;
    const revision = this.revision;
    const url = new URL(this.source.url, location.origin);
    url.searchParams.set('start', String(this.selection.from)); url.searchParams.set('end', String(this.selection.to));
    const controller = new AbortController(); this.controller = controller;
    try {
      const response = await fetch(url, { signal: controller.signal, credentials: 'same-origin' });
      if (!response.ok) throw new Error('Chart request failed');
      const detail = await response.json() as Detail;
      if (!Number.isFinite(detail.from) || !Number.isFinite(detail.to) || detail.to <= detail.from ||
          !Number.isFinite(detail.step_seconds) || detail.step_seconds < 1 ||
          !Array.isArray(detail.series) || detail.series.length > 21 || detail.series.some(s =>
            typeof s.key !== 'string' || !Array.isArray(s.data) || s.data.length > 100 || s.data.some(p =>
              !Number.isFinite(Date.parse(p.x)) || Date.parse(p.x) < detail.from || Date.parse(p.x) >= detail.to ||
              (p.y !== null && (!Number.isFinite(p.y) || p.y < 0))))) throw new Error('Invalid chart detail');
      if (revision !== this.revision || !this.el.isConnected) return;
      // The server may clip a rolling period at its current boundary.
      this.detail = detail; this.loadedAt = Date.now(); this.describe(); this.redraw();
    } catch {
      if (revision !== this.revision || controller.signal.aborted || !this.el.isConnected) return;
      this.loadedAt = Date.now(); this.status.textContent = 'Could not load finer detail. Showing available data.'; this.retry.hidden = false;
    } finally {
      if (revision === this.revision) { this.controller = undefined; this.el.setAttribute('aria-busy', 'false'); }
    }
  }

  private cancel(): void {
    this.revision++; clearTimeout(this.timer); this.timer = undefined;
    this.controller?.abort(); this.controller = undefined; this.el.setAttribute('aria-busy', 'false');
  }
  dispose(): void { this.cancel(); }
}
