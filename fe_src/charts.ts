import { ChartDetail, type ChartSource } from './chart-detail';
import { init, use, type EChartsType, type EChartsCoreOption } from 'echarts/core';
import { LineChart, HeatmapChart } from 'echarts/charts';
import { GridComponent, TooltipComponent, LegendComponent, DataZoomSliderComponent, AriaComponent, VisualMapComponent } from 'echarts/components';
import { CanvasRenderer } from 'echarts/renderers';

use([LineChart, HeatmapChart, VisualMapComponent, GridComponent, TooltipComponent, LegendComponent, DataZoomSliderComponent, AriaComponent, CanvasRenderer]);

type Unit = 'count' | 'seconds' | 'percent';
export type Point = { x: string; y: number | null };
export type Series = { key?: string; name: string; data: Point[]; color: string; unit: Unit; previous?: boolean };
const charts = new Map<HTMLElement, { chart: EChartsType; signature: string; resize: ResizeObserver; activeCell?: number; detail?: ChartDetail }>();
const css = (name: string): string => getComputedStyle(document.documentElement).getPropertyValue(name).trim();
function format(value: number, unit: Unit): string {
  if (unit === 'percent') return value.toLocaleString() + '%';
  if (unit === 'seconds') return Math.floor(value / 60) + 'm ' + Math.round(value % 60) + 's';
  return value.toLocaleString();
}
export function pruneCharts(all = false): void {
  for (const [el, state] of charts) {
    if (all || !el.isConnected) {
      state.detail?.dispose();
      state.resize.disconnect();
      state.chart.dispose();
      charts.delete(el);
    }
  }
}
export function renderChart(el: HTMLElement, series: Series[], sparkline = false, source?: ChartSource): void {
  let state = charts.get(el);
  if (!state) {
    // Keep the canvas separate from accessible HTML controls.
    el.replaceChildren();
    const plot = document.createElement('div');
    plot.className = sparkline ? 'chart-plot chart-sparkline' : 'chart-plot';
    el.append(plot);
    const chart = init(plot, undefined, { renderer: 'canvas' });
    const resize = new ResizeObserver(() => chart.resize());
    resize.observe(plot);
    state = { chart, signature: '', resize };
    charts.set(el, state);
  }
  if (source) {
    state.detail ||= new ChartDetail(el, source, () => {
      const detail = charts.get(el)?.detail;
      if (detail) renderChart(el, detail.base, false, detail.source);
    });
    state.detail.update(series, source);
    series = state.detail.series();
  }
  const signature = JSON.stringify([series, source, state.detail?.selection, document.documentElement.dataset.theme, sparkline]);
  if (state.signature === signature) return;
  const temporal = !!source || series.some(s => s.data.some(p => /^\d{4}-\d\d-\d\dT/.test(p.x)));
  const timezone = source?.range.timezone || 'UTC';
  const windowRange = state.detail?.selection || source?.range;
  const span = windowRange ? windowRange.to - windowRange.from : Infinity;
  const axisDate = new Intl.DateTimeFormat(undefined, { timeZone: timezone, month: 'short', day: 'numeric', ...(span <= 3 * 86400000 ? { hour: '2-digit', minute: '2-digit', ...(span < 3600000 ? { second: '2-digit' } : {}) } : {}) });
  const tooltipDate = new Intl.DateTimeFormat(undefined, { timeZone: timezone, year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', second: '2-digit', timeZoneName: 'shortOffset' });
  const dateLabel = (value: number): string => axisDate.format(value);
  const selection = state.detail?.selection;
  const zoomRange = source ? {
    start: selection ? Math.max(0, (selection.from - source.range.from) / (source.range.to - source.range.from) * 100) : 0,
    end: selection ? Math.min(100, (selection.to - source.range.from) / (source.range.to - source.range.from) * 100) : 100,
  } : {};
  const { chart } = state;
  const units = [...new Set(series.map(s => s.unit))];
  const labels = [...new Set(series.flatMap(s => s.data.map(p => p.x)))];
  const option: EChartsCoreOption = {
    animation: false,
    aria: { enabled: !sparkline },
    textStyle: { fontFamily: 'Inter, system-ui, sans-serif' },
    grid: sparkline ? { top: 3, right: 0, bottom: 0, left: 0 } : { top: 40, left: 12, right: units.length > 2 ? 75 : 16, bottom: 65, containLabel: true },
    legend: { show: false, data: series.map(s => s.name) },
    tooltip: { show: !sparkline, trigger: 'axis', confine: true, renderMode: 'richText',
      backgroundColor: css('--bg-tooltip'), borderColor: css('--border'), textStyle: { color: css('--tooltip-text') } },
    xAxis: { type: temporal ? 'time' : 'category', data: temporal ? undefined : labels, min: source?.range.from, max: source?.range.to, show: !sparkline, boundaryGap: false,
      axisLabel: { color: css('--chart-label'), hideOverlap: true, formatter: temporal ? dateLabel : undefined },
      axisPointer: { label: { formatter: temporal ? (params: { value: number }) => tooltipDate.format(params.value) : undefined } }, axisLine: { lineStyle: { color: css('--chart-grid') } }, axisTick: { show: false } },
    yAxis: units.map((unit, index) => ({ type: 'value', show: !sparkline, min: 0,
      max: unit === 'percent' ? 100 : undefined, minInterval: unit === 'count' ? 1 : 0,
      name: unit === 'seconds' ? 'Seconds' : unit === 'percent' ? 'Depth (%)' : 'Count',
      position: index === 0 ? 'left' : 'right', offset: index > 1 ? 55 : 0,
      nameTextStyle: { color: css('--chart-label'), align: index === 0 ? 'left' : 'right' },
      axisLabel: { color: css('--chart-label'), formatter: (value: number) => Intl.NumberFormat(undefined, { notation: 'compact' }).format(value) },
      splitLine: { show: index === 0, lineStyle: { color: css('--chart-grid'), type: 'dashed' } } })),
    // Slider-only zoom leaves wheel and trackpad scrolling to the page.
    dataZoom: sparkline ? [] : [{ id: 'range', type: 'slider', realtime: !source, ...zoomRange, height: 20, bottom: 5, borderColor: css('--border'), textStyle: { color: css('--chart-label') }, showDetail: false, minValueSpan: temporal ? 1000 : undefined }],
    series: series.map(s => {
      const values = new Map(s.data.map(p => [p.x, p.y]));
      return { id: s.name, name: s.name, type: 'line', data: temporal ? s.data.map(p => [Date.parse(p.x), p.y]) : labels.map(label => values.get(label) ?? null),
        yAxisIndex: units.indexOf(s.unit), connectNulls: false, showSymbol: !sparkline && s.data.length < 80, symbolSize: 5, sampling: 'lttb',
        lineStyle: { color: s.color, width: 2, type: s.previous ? 'dashed' : 'solid' }, itemStyle: { color: s.color },
        areaStyle: s.previous ? undefined : { color: s.color, opacity: sparkline ? 0.15 : 0.07 },
        tooltip: { valueFormatter: (value: number | null | [number, number | null]) => { const measured = Array.isArray(value) ? value[1] : value; return measured == null ? 'Unavailable' : format(measured, s.unit); } } };
    }),
  };
  // Merge retains the user's zoom range and hidden series between live samples.
  chart.setOption(option, { replaceMerge: ['series', 'yAxis'], lazyUpdate: true });
  state.signature = signature;
  chart.off('datazoom');
  if (state.detail) chart.on('datazoom', () => {
    const range = (chart.getOption()['dataZoom'] as Array<{ start: number; end: number }>)[0]!;
    state!.detail!.zoom(range.start, range.end);
  });
  if (sparkline) return;
  let controls = el.querySelector<HTMLElement>('.chart-controls');
  if (!controls) {
    controls = document.createElement('div');
    controls.className = 'chart-controls';
    el.prepend(controls);
  }
  const legendKey = JSON.stringify([series.map(s => [s.name, s.color, s.previous]), !!source]);
  if (controls.dataset.series === legendKey) return;
  controls.dataset.series = legendKey;
  controls.replaceChildren();
  const legend = document.createElement('div');
  legend.className = 'chart-legend';
  for (const s of series) {
    const button = document.createElement('button');
    button.type = 'button';
    button.textContent = s.name;
    button.style.setProperty('--series-color', s.color);
    if (s.previous) button.classList.add('is-previous');
    const selected = (chart.getOption()['legend'] as Array<{ selected?: Record<string, boolean> }> | undefined)?.[0]?.selected;
    button.setAttribute('aria-pressed', String(selected?.[s.name] !== false));
    button.onclick = () => {
      chart.dispatchAction({ type: 'legendToggleSelect', name: s.name });
      button.setAttribute('aria-pressed', String(button.getAttribute('aria-pressed') !== 'true'));
    };
    legend.append(button);
  }
  const reset = document.createElement('button');
  reset.type = 'button'; reset.className = 'chart-reset'; reset.textContent = 'Reset zoom';
  reset.onclick = () => chart.dispatchAction({ type: 'dataZoom', start: 0, end: 100 });
  const actions = document.createElement('div'); actions.className = 'chart-zoom-controls';
  if (source) for (const [label, factor] of [['Zoom in', .5], ['Zoom out', 2]] as const) {
    const button = document.createElement('button'); button.type = 'button'; button.className = 'chart-reset'; button.textContent = label;
    button.onclick = () => {
      const source = state!.detail!.source;
      const range = (chart.getOption()['dataZoom'] as Array<{ start: number; end: number }>)[0]!;
      const width = Math.min(100, Math.max(100000 / (source.range.to - source.range.from), (range.end - range.start) * factor));
      const start = Math.max(0, Math.min(100 - width, (range.start + range.end - width) / 2));
      chart.dispatchAction({ type: 'dataZoom', start, end: start + width });
    };
    actions.append(button);
  }
  actions.append(reset); controls.append(legend, actions);
}


type ActivityCell = { Hour: number; Views: number; CoveredHours: number; Average: number };
type ActivityDay = { Name: string; Cells: ActivityCell[] };
export function renderActivityHeatmap(el: HTMLElement): void {
  const rows = JSON.parse(el.dataset.activity || '[]') as ActivityDay[];
  if (!rows.length) return;
  const signature = JSON.stringify([rows, el.dataset.timezone, document.documentElement.dataset.theme]);
  let state = charts.get(el);
  if (state?.signature === signature) return;
  if (!state) {
    el.replaceChildren();
    const plot = document.createElement('div'); plot.className = 'activity-plot';
    plot.tabIndex = 0; plot.setAttribute('role', 'group');
    plot.setAttribute('aria-label', 'Weekly activity heatmap. Use arrow keys to explore hours, Home for the first hour and End for the last.');
    plot.setAttribute('aria-describedby', 'activity-cell-detail');
    const detail = document.createElement('p'); detail.className = 'activity-cell-detail'; detail.id = 'activity-cell-detail';
    detail.setAttribute('role', 'status'); detail.setAttribute('aria-live', 'polite');
    const key = document.createElement('div'); key.className = 'activity-key';
    for (const [label, className] of [['No covered time (—)', ''], ['Covered, no views (0)', 'activity-covered']]) {
      const item = document.createElement('span'); item.textContent = label!; item.className = className!; key.append(item);
    }
    el.append(plot, detail, key);
    const chart = init(plot, undefined, { renderer: 'canvas' });
    const resize = new ResizeObserver(() => { if (plot.clientWidth && plot.clientHeight) chart.resize(); });
    resize.observe(plot);
    state = { chart, resize, signature: '', activeCell: 0 }; charts.set(el, state);
  }
  const { chart } = state;
  const cells = rows.flatMap((day, dayIndex) => Array.from({ length: 24 }, (_, hour) => {
    const cell = day.Cells.find(c => c.Hour === hour) || { Hour: hour, Views: 0, CoveredHours: 0, Average: 0 };
    return { ...cell, day: day.Name, dayIndex };
  }));
  const max = Math.max(1, ...cells.filter(c => c.CoveredHours > 0).map(c => c.Average));
  const describe = (index: number): string => {
    const c = cells[index]!;
    const slot = c.day + ' ' + String(c.Hour).padStart(2, '0') + ':00–' + String((c.Hour + 1) % 24).padStart(2, '0') + ':00 · ' + el.dataset.timezone;
    return c.CoveredHours > 0
      ? slot + '\n' + c.Average.toLocaleString(undefined, { maximumFractionDigits: 2 }) + ' views / covered hour · ' + c.Views.toLocaleString() + ' views · ' + c.CoveredHours.toLocaleString(undefined, { maximumFractionDigits: 2 }) + ' covered hours'
      : slot + '\nNo covered time — average unavailable';
  };
  chart.setOption({
    animation: false,
    textStyle: { fontFamily: 'Inter, system-ui, sans-serif' },
    grid: { top: 12, bottom: 65, left: 44, right: 8 },
    tooltip: { trigger: 'item', confine: true, renderMode: 'richText', backgroundColor: css('--bg-tooltip'), borderColor: css('--border'), textStyle: { color: css('--tooltip-text') },
      formatter: (params: { dataIndex: number }) => describe(params.dataIndex) },
    xAxis: { type: 'category', data: Array.from({ length: 24 }, (_, i) => String(i).padStart(2, '0')), splitArea: { show: false },
      axisLine: { show: false }, axisTick: { show: false }, axisLabel: { color: css('--text-secondary'), hideOverlap: true } },
    yAxis: { type: 'category', data: rows.map(r => r.Name.slice(0, 3)), inverse: true,
      axisLine: { show: false }, axisTick: { show: false }, axisLabel: { color: css('--text-secondary'), interval: 0 } },
    visualMap: { type: 'continuous', min: 0, max, dimension: 2, calculable: false, orient: 'horizontal', left: 'center', bottom: 0, itemWidth: 10, itemHeight: 120,
      text: ['More', '0'], textStyle: { color: css('--text-secondary') }, inRange: { color: [css('--accent-bg'), css('--accent')] }, outOfRange: { color: css('--bg-hover') } },
    series: [{ id: 'activity', type: 'heatmap', data: cells.map(c => ({
      value: [c.Hour, c.dayIndex, c.CoveredHours > 0 ? c.Average : -1],
      label: { show: c.CoveredHours === 0, formatter: '—', color: css('--text-muted'), fontSize: 9 },
    })), itemStyle: { borderColor: css('--bg-modal'), borderWidth: 2, borderRadius: 3 },
      emphasis: { itemStyle: { borderColor: css('--text'), borderWidth: 2 } } }],
  });
  state.signature = signature;
  const plot = el.querySelector<HTMLElement>('.activity-plot')!;
  const detail = el.querySelector<HTMLElement>('.activity-cell-detail')!;
  const select = (index: number): void => {
    state!.activeCell = Math.max(0, Math.min(cells.length - 1, index));
    detail.textContent = describe(state!.activeCell);
    chart.dispatchAction({ type: 'downplay', seriesIndex: 0 });
    chart.dispatchAction({ type: 'highlight', seriesIndex: 0, dataIndex: state!.activeCell });
  };
  plot.onkeydown = event => {
    const move: Record<string, number> = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -24, ArrowDown: 24 };
    if (event.key === 'Home') { event.preventDefault(); select(0); }
    else if (event.key === 'End') { event.preventDefault(); select(cells.length - 1); }
    else if (move[event.key] !== undefined) { event.preventDefault(); select((state!.activeCell || 0) + move[event.key]!); }
  };
  chart.off('click');
  chart.on('click', params => { const index = (params as { dataIndex?: number }).dataIndex; if (index !== undefined) select(index); });
  select(state.activeCell || 0);
}
