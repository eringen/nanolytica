/**
 * Alpine component for the in-browser AI report generator.
 *
 * Qwen3 runs locally via a WebGPU worker, with a small WASM CPU option.
 */

import { Wllama } from '@wllama/wllama/esm';
import { CreateWebWorkerMLCEngine, hasModelInCache, MLCEngineInterface } from '@mlc-ai/web-llm';
import { buildReportMessages, buildChatMessages, CHAT_MAX_TOKENS, REPORT_CONTEXT_TOKENS, REPORT_MAX_TOKENS, type ChatTurn, type ReportPayload, type ReportMessage } from './report-prompt';
import { REPORT_MODELS, browserCapacity, checkStorage, recommendModel, reportModel, reportLoadError, webLLMModelID, type ReportModelID, type BrowserCapacity } from './report-models';
import { interruptedModelLoad, markModelLoad, captureAIError, recoverAIDiagnostic, lastAIDiagnostic } from './report-load-state';
import { PDFDocument, PDFFont, PDFPage, StandardFonts, rgb } from 'pdf-lib';
import { marked } from 'marked';
import DOMPurify from 'dompurify';

declare global {
  interface Window {
    Alpine?: {
      data: (name: string, factory: () => unknown) => void;
      store: (name: string) => unknown;
    };
  }
}

const CONFIG_PATHS = {
  'single-thread/wllama.wasm': '/static/wasm/wllama-single-thread.wasm',
  'multi-thread/wllama.wasm': '/static/wasm/wllama-multi-thread.wasm',
};

const WLLAMA_MODEL_URL =
  'https://huggingface.co/Qwen/Qwen3-0.6B-GGUF/resolve/main/Qwen3-0.6B-Q8_0.gguf';
const MODEL_PREF_KEY = 'nanolytica_report_model';

type ReportState = 'idle' | 'downloading' | 'ready' | 'generating' | 'done';
type RuntimeKind = 'webgpu' | 'wasm';

interface InferenceRuntime {
  kind: RuntimeKind;
  model: ReportModelID;
  load(onProgress: (pct: number) => void): Promise<void>;
  generate(messages: ReportMessage[], onToken: (text: string) => void, maxTokens?: number): Promise<string>;
  dispose(): Promise<void>;
}

let runtime: InferenceRuntime | null = null;
let runtimeBusy = false;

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

function getDashboardBase(): string {
  const meta = document.querySelector('meta[name="dashboard-base"]');
  const base = meta?.getAttribute('content') || '';
  return base || '/dashboard';
}

function buildReportDataUrl(): string {
  type DashStore = {
    site: string; tab: string; vp: string; bp: string;
    customFrom: string; customTo: string; timezone?: string;
    pathFilter?: string; dimFilters?: Record<string, string>; filterMatch?: string;
  };
  const store = window.Alpine?.store('dash') as DashStore | undefined;
  const site = encodeURIComponent(store?.site || '');
  const period = (store?.tab === 'bots' ? store?.bp : store?.vp) || 'week';
  let url = getDashboardBase() + '/api/report-data?period=' + encodeURIComponent(period)
    + '&site=' + site
    + '&tz=' + encodeURIComponent(store?.timezone || getUserTz());
  if (period === 'custom' && store?.customFrom && store?.customTo) {
    url += '&from=' + encodeURIComponent(store.customFrom) + '&to=' + encodeURIComponent(store.customTo);
  }
  if (store?.pathFilter) url += '&path=' + encodeURIComponent(store.pathFilter);
  for (const [key, value] of Object.entries(store?.dimFilters || {})) {
    if (value) url += '&' + encodeURIComponent(key) + '=' + encodeURIComponent(value);
  }
  if (store?.filterMatch === 'any') url += '&match=any';
  const teamID = document.querySelector('meta[name="team-id"]')?.getAttribute('content');
  if (teamID && getDashboardBase() === '/dashboard') url += '&team=' + encodeURIComponent(teamID);
  return url;
}

function statusFor(s: ReportState, pct: number, kind: RuntimeKind | null): string {
  const suffix = kind === 'webgpu' ? ' · WebGPU' : kind === 'wasm' ? ' · WASM' : '';
  switch (s) {
    case 'idle': return 'Idle' + suffix;
    case 'downloading': return `Loading ${pct}%` + suffix;
    case 'ready': return 'Ready' + suffix;
    case 'generating': return 'Generating…' + suffix;
    case 'done': return 'Done' + suffix;
  }
}

class WebLLMRuntime implements InferenceRuntime {
  kind: RuntimeKind = 'webgpu';
  model: ReportModelID;
  private engine: MLCEngineInterface | null = null;
  private worker: Worker | null = null;
  private workerFailure: Promise<never> | null = null;
  private shaderF16: boolean;

  constructor(model: ReportModelID, shaderF16: boolean) {
    this.model = model;
    this.shaderF16 = shaderF16;
  }

  async load(onProgress: (pct: number) => void): Promise<void> {
    const modelID = webLLMModelID(this.model, this.shaderF16);
    const cached = await hasModelInCache(modelID).catch(() => false);
    checkStorage(await browserCapacity(), reportModel(this.model).downloadMB * 1.2e6, cached);
    const script = document.querySelector<HTMLScriptElement>('script[src*="/static/js/reports.bundle.js"]');
    const version = script ? new URL(script.src).search : '';
    const worker = new Worker('/static/js/report-worker.bundle.js' + version);
    this.worker = worker;
    this.workerFailure = new Promise<never>((_, reject) => {
      worker.addEventListener('error', () => reject(new Error('The local model worker stopped. Try reloading the model.')), { once: true });
      worker.addEventListener('messageerror', () => reject(new Error('The local model worker response could not be read.')), { once: true });
    });
    try {
      this.engine = await Promise.race([
        CreateWebWorkerMLCEngine(worker, modelID, {
          initProgressCallback: report => onProgress(Math.max(0, Math.min(100, Math.round(report.progress * 100)))),
        }, { context_window_size: REPORT_CONTEXT_TOKENS }),
        this.workerFailure,
      ]);
    } catch (err) {
      await this.dispose();
      throw err;
    }
  }

  async generate(messages: ReportMessage[], onToken: (text: string) => void, maxTokens = REPORT_MAX_TOKENS): Promise<string> {
    if (!this.workerFailure) throw new Error('WebGPU runtime not loaded');
    return Promise.race([this.generateResponse(messages, onToken, maxTokens), this.workerFailure]);
  }

  private async generateResponse(messages: ReportMessage[], onToken: (text: string) => void, maxTokens: number): Promise<string> {
    if (!this.engine) throw new Error('WebGPU runtime not loaded');
    const stream = await this.engine.chat.completions.create({
      messages,
      stream: true,
      temperature: 0.7,
      top_p: 0.8,
      max_tokens: maxTokens,
      extra_body: { enable_thinking: false },
    });
    let acc = '';
    for await (const chunk of stream) {
      if (chunk.choices[0]?.finish_reason === 'length') {
        throw new Error('The response reached the model limit. The displayed text is incomplete; try a more specific question or regenerate the report.');
      }
      const delta = chunk.choices[0]?.delta?.content || '';
      if (!delta) continue;
      acc += delta;
      onToken(acc);
    }
    if (!acc.trim()) throw new Error('The model returned an empty report. Please try again.');
    return acc;
  }

  async dispose(): Promise<void> {
    this.worker?.terminate();
    this.worker = null;
    this.engine = null;
    this.workerFailure = null;
  }
}

class WllamaRuntime implements InferenceRuntime {
  kind: RuntimeKind = 'wasm';
  model: ReportModelID = '0.6B';
  private wllama: Wllama | null = null;

  async load(onProgress: (pct: number) => void): Promise<void> {
    const w = new Wllama(CONFIG_PATHS);
    this.wllama = w;
    try {
      const cached = (await w.modelManager.getModels()).some(model => model.url === WLLAMA_MODEL_URL);
      checkStorage(await browserCapacity(), 800e6, cached);
      await w.loadModelFromUrl(WLLAMA_MODEL_URL, {
        n_ctx: REPORT_CONTEXT_TOKENS,
        progressCallback: (p: { loaded: number; total: number }) => {
          const pct = p.total > 0 ? Math.round((p.loaded / p.total) * 100) : 0;
          onProgress(pct);
        },
      });
    } catch (err) {
      await this.dispose().catch(() => {});
      throw err;
    }
  }

  async generate(messages: ReportMessage[], onToken: (text: string) => void, maxTokens = REPORT_MAX_TOKENS): Promise<string> {
    if (!this.wllama) throw new Error('WASM runtime not loaded');
    let acc = '';
    let tokens = 0;
    // Qwen3 ChatML with the non-thinking assistant prefix.
    const prompt = messages.map(message => `<|im_start|>${message.role}\n${message.content}<|im_end|>\n`).join('')
      + '<|im_start|>assistant\n<think>\n\n</think>\n\n';
    await this.wllama.createCompletion(prompt, {
      nPredict: maxTokens,
      sampling: { temp: 0.7, top_p: 0.8, top_k: 20 },
      onNewToken: (_token: number, _piece: Uint8Array, currentText: string) => {
        tokens++;
        acc = currentText;
        onToken(acc);
      },
    });
    if (tokens >= maxTokens) {
      throw new Error('The response reached the model limit. The displayed text is incomplete; try a more specific question or regenerate the report.');
    }
    if (!acc.trim()) throw new Error('The model returned an empty report. Please try again.');
    return acc;
  }

  async dispose(): Promise<void> {
    await this.wllama?.exit();
    this.wllama = null;
  }
}

marked.setOptions({ breaks: true, gfm: true });

function renderMarkdown(src: string): string {
  if (!src) return '';
  const html = marked.parse(src, { async: false }) as string;
  return DOMPurify.sanitize(html, { FORBID_TAGS: ['img', 'picture', 'video', 'audio', 'source', 'iframe', 'object', 'embed'] });
}

// --- PDF rendering of markdown ---

interface PdfFonts {
  body: PDFFont;
  bold: PDFFont;
  italic: PDFFont;
  boldItalic: PDFFont;
  mono: PDFFont;
  monoBold: PDFFont;
}

interface PdfCtx {
  doc: PDFDocument;
  page: PDFPage;
  fonts: PdfFonts;
  pageW: number;
  pageH: number;
  margin: number;
  maxW: number;
  y: number;
}

interface Run { text: string; bold?: boolean; italic?: boolean; mono?: boolean }

// pdf-lib's standard Helvetica/Courier are WinAnsi-only; map common
// Unicode punctuation the LLM emits to ASCII so drawText doesn't throw.
function sanitizeForWinAnsi(s: string): string {
  return s
    .replace(/[\u2018\u2019\u02BC]/g, "'")
    .replace(/[\u201C\u201D]/g, '"')
    .replace(/[\u2013\u2014]/g, '-')
    .replace(/\u2026/g, '...')
    .replace(/\u00A0/g, ' ');
}

function fontFor(fonts: PdfFonts, run: Run): PDFFont {
  if (run.mono) return run.bold ? fonts.monoBold : fonts.mono;
  if (run.bold && run.italic) return fonts.boldItalic;
  if (run.bold) return fonts.bold;
  if (run.italic) return fonts.italic;
  return fonts.body;
}

interface InlineToken {
  type: string;
  text?: string;
  tokens?: InlineToken[];
}

function inlineRuns(tokens: InlineToken[] | undefined, base: Run = { text: '' }): Run[] {
  const out: Run[] = [];
  for (const t of tokens || []) {
    if (t.type === 'text') {
      if (t.tokens) out.push(...inlineRuns(t.tokens, base));
      else out.push({ ...base, text: t.text || '' });
    } else if (t.type === 'strong') {
      out.push(...inlineRuns(t.tokens, { ...base, bold: true }));
    } else if (t.type === 'em') {
      out.push(...inlineRuns(t.tokens, { ...base, italic: true }));
    } else if (t.type === 'codespan') {
      out.push({ ...base, text: t.text || '', mono: true });
    } else if (t.type === 'link' || t.type === 'del') {
      out.push(...inlineRuns(t.tokens, base));
    } else if (t.type === 'br') {
      out.push({ ...base, text: '\n' });
    } else if (typeof t.text === 'string') {
      out.push({ ...base, text: t.text });
    }
  }
  return out;
}

interface Word { text: string; run: Run }

function runsToWords(runs: Run[]): Word[] {
  const words: Word[] = [];
  for (const r of runs) {
    const text = sanitizeForWinAnsi(r.text);
    const parts = text.split(/(\s+)/);
    for (const p of parts) {
      if (!p) continue;
      if (/^\s+$/.test(p)) continue;
      words.push({ text: p, run: r });
    }
  }
  return words;
}

function ensureSpace(ctx: PdfCtx, lineHeight: number): void {
  if (ctx.y - lineHeight < ctx.margin) {
    ctx.page = ctx.doc.addPage([ctx.pageW, ctx.pageH]);
    ctx.y = ctx.pageH - ctx.margin;
  }
}

function drawWrappedRuns(
  ctx: PdfCtx,
  runs: Run[],
  size: number,
  lineHeight: number,
  indent = 0,
): void {
  const words = runsToWords(runs);
  if (!words.length) return;
  const spaceW = ctx.fonts.body.widthOfTextAtSize(' ', size);
  const maxW = ctx.maxW - indent;
  let line: Word[] = [];
  let lineW = 0;

  const flush = () => {
    if (!line.length) return;
    ensureSpace(ctx, lineHeight);
    let x = ctx.margin + indent;
    for (let i = 0; i < line.length; i++) {
      if (i > 0) x += spaceW;
      const w = line[i]!;
      const f = fontFor(ctx.fonts, w.run);
      ctx.page.drawText(w.text, { x, y: ctx.y, size, font: f });
      x += f.widthOfTextAtSize(w.text, size);
    }
    ctx.y -= lineHeight;
    line = [];
    lineW = 0;
  };

  for (const w of words) {
    const f = fontFor(ctx.fonts, w.run);
    const ww = f.widthOfTextAtSize(w.text, size);
    const sep = line.length > 0 ? spaceW : 0;
    if (lineW + sep + ww <= maxW || line.length === 0) {
      line.push(w);
      lineW += sep + ww;
    } else {
      flush();
      line = [w];
      lineW = ww;
    }
  }
  flush();
}

interface BlockToken {
  type: string;
  depth?: number;
  text?: string;
  tokens?: InlineToken[];
  items?: BlockToken[];
  ordered?: boolean;
  start?: number;
  raw?: string;
  header?: { tokens: InlineToken[] }[];
  rows?: { tokens: InlineToken[] }[][];
}

function renderBlocks(ctx: PdfCtx, blocks: BlockToken[]): void {
  const bodySize = 11;
  const bodyLine = bodySize * 1.45;

  for (const b of blocks) {
    if (b.type === 'heading') {
      const depth = b.depth || 1;
      const size = depth === 1 ? 17 : depth === 2 ? 14 : depth === 3 ? 12 : 11;
      const lh = size * 1.35;
      ctx.y -= bodyLine * 0.4;
      const runs = inlineRuns(b.tokens, { text: '', bold: true });
      drawWrappedRuns(ctx, runs, size, lh, 0);
      ctx.y -= bodyLine * 0.25;
    } else if (b.type === 'paragraph') {
      drawWrappedRuns(ctx, inlineRuns(b.tokens), bodySize, bodyLine, 0);
      ctx.y -= bodyLine * 0.45;
    } else if (b.type === 'table') {
      const header = b.header || [];
      const tableRows = [header, ...(b.rows || [])];
      for (let rowIndex = 0; rowIndex < tableRows.length; rowIndex++) {
        const cells = tableRows[rowIndex]!;
        const runs: Run[] = [];
        cells.forEach((cell, index) => {
          if (index > 0) runs.push({ text: ' | ' });
          runs.push(...inlineRuns(cell.tokens, { text: '', bold: rowIndex === 0 }));
        });
        drawWrappedRuns(ctx, runs, bodySize, bodyLine);
      }
      ctx.y -= bodyLine * 0.45;
    } else if (b.type === 'list') {
      let n = b.start || 1;
      for (const item of b.items || []) {
        const marker = b.ordered ? `${n}.` : '\u2022';
        ensureSpace(ctx, bodyLine);
        ctx.page.drawText(marker, {
          x: ctx.margin + 6, y: ctx.y, size: bodySize, font: ctx.fonts.body,
        });
        const itemBlocks = (item.tokens || []) as BlockToken[];
        const inlineOnly = itemBlocks.every((t) => t.type === 'text' || t.type === 'paragraph');
        if (inlineOnly) {
          const flat: InlineToken[] = [];
          for (const t of itemBlocks) {
            if (t.tokens) flat.push(...t.tokens);
            else if (t.text) flat.push({ type: 'text', text: t.text });
          }
          drawWrappedRuns(ctx, inlineRuns(flat), bodySize, bodyLine, 22);
        } else {
          renderBlocks(ctx, itemBlocks);
        }
        n++;
      }
      ctx.y -= bodyLine * 0.3;
    } else if (b.type === 'code') {
      const lines = (b.text || '').split('\n');
      const padding = 6;
      const lh = bodySize * 1.3;
      const blockH = lines.length * lh + padding * 2;
      ensureSpace(ctx, blockH);
      ctx.page.drawRectangle({
        x: ctx.margin,
        y: ctx.y - blockH + lh - padding,
        width: ctx.maxW,
        height: blockH,
        color: rgb(0.95, 0.95, 0.95),
      });
      ctx.y -= padding;
      for (const ln of lines) {
        ensureSpace(ctx, lh);
        ctx.page.drawText(sanitizeForWinAnsi(ln), {
          x: ctx.margin + padding,
          y: ctx.y,
          size: bodySize - 1,
          font: ctx.fonts.mono,
        });
        ctx.y -= lh;
      }
      ctx.y -= padding;
      ctx.y -= bodyLine * 0.3;
    } else if (b.type === 'blockquote') {
      const startY = ctx.y;
      const inner = (b.tokens || []) as BlockToken[];
      const mark = ctx.margin + 4;
      renderBlocksIndented(ctx, inner, 14);
      const endY = ctx.y;
      ctx.page.drawRectangle({
        x: mark,
        y: endY + bodyLine * 0.2,
        width: 2,
        height: startY - endY,
        color: rgb(0.7, 0.7, 0.7),
      });
    } else if (b.type === 'hr') {
      ensureSpace(ctx, bodyLine);
      ctx.page.drawLine({
        start: { x: ctx.margin, y: ctx.y + 4 },
        end: { x: ctx.margin + ctx.maxW, y: ctx.y + 4 },
        thickness: 0.5,
        color: rgb(0.7, 0.7, 0.7),
      });
      ctx.y -= bodyLine;
    } else if (b.type === 'space') {
      ctx.y -= bodyLine * 0.4;
    } else if (b.tokens) {
      drawWrappedRuns(ctx, inlineRuns(b.tokens), bodySize, bodyLine, 0);
      ctx.y -= bodyLine * 0.4;
    } else if (b.text) {
      drawWrappedRuns(ctx, [{ text: b.text }], bodySize, bodyLine, 0);
      ctx.y -= bodyLine * 0.4;
    }
  }
}

function renderBlocksIndented(ctx: PdfCtx, blocks: BlockToken[], indent: number): void {
  const origMargin = ctx.margin;
  const origMaxW = ctx.maxW;
  ctx.margin = origMargin + indent;
  ctx.maxW = origMaxW - indent;
  renderBlocks(ctx, blocks);
  ctx.margin = origMargin;
  ctx.maxW = origMaxW;
}

interface ReportsAppState {
  $watch(getter: () => string, callback: () => void): void;
  chatQuestion: string;
  chatTurns: ChatTurn[];
  chatAnswer: string;
  chatError: string;
  chatContext: string;
  chatBusy: boolean;
  chatVersion: number;
  clearChat(): void;
  state: ReportState;
  output: string;
  errorMsg: string;
  downloadPct: number;
  runtimeKind: RuntimeKind | null;
  statusLabel: string;
  outputHtml: string;
  selectedModel: ReportModelID;
  recommendedModel: ReportModelID;
  capacity: BrowserCapacity | null;
  checking: boolean;
  forceCPU: boolean;
  busy: boolean;
  modelDescription: string;
  recommendation: string;
  diagnosticText: string;
  diagnosticStatus: string;
  trackTask(stage: 'loading' | 'report-data' | 'report' | 'chat-data' | 'chat'): void;
  modelChanged(): void;
  ensureLoaded(): Promise<InferenceRuntime>;
  downloadModel(): Promise<void>;
  generate(): Promise<void>;
  downloadPDF(): Promise<void>;
}

function registerComponent(): void {
  if (!window.Alpine) return;
  window.Alpine.data('reportsApp', () => ({
    state: 'idle' as ReportState,
    output: '',
    errorMsg: '',
    downloadPct: 0,
    runtimeKind: null as RuntimeKind | null,
    models: REPORT_MODELS,
    selectedModel: '1.7B' as ReportModelID,
    recommendedModel: '1.7B' as ReportModelID,
    capacity: null as BrowserCapacity | null,
    checking: true,
    diagnosticText: '',
    diagnosticStatus: '',
    forceCPU: false,
    chatQuestion: '',
    chatTurns: [] as ChatTurn[],
    chatAnswer: '',
    chatError: '',
    chatContext: '',
    chatBusy: false,
    chatVersion: 0,

    async init(): Promise<void> {
      const self = this as unknown as ReportsAppState;
      self.$watch(() => buildReportDataUrl(), () => self.clearChat());
      if (!runtimeBusy && interruptedModelLoad()) {
        self.diagnosticText = recoverAIDiagnostic();
        self.errorMsg = 'The previous AI task was interrupted. The browser may have reloaded because of memory pressure. Nothing was restarted automatically. Try a smaller model on a desktop browser.';
        markModelLoad(false);
      }
      self.diagnosticText = lastAIDiagnostic();
      self.capacity = await browserCapacity();
      self.recommendedModel = recommendModel(self.capacity);
      self.selectedModel = self.recommendedModel;
      try {
        const saved = localStorage.getItem(MODEL_PREF_KEY);
        if (REPORT_MODELS.some(model => model.id === saved)) self.selectedModel = saved as ReportModelID;
      } catch { /* Preferences are optional. */ }
      self.checking = false;
    },

    get busy(): boolean {
      const self = this as unknown as ReportsAppState;
      return self.checking || self.chatBusy || self.state === 'downloading' || self.state === 'generating';
    },

    trackTask(stage: 'loading' | 'report-data' | 'report' | 'chat-data' | 'chat'): void {
      const self = this as unknown as ReportsAppState;
      self.diagnosticStatus = '';
      markModelLoad(true, {
        stage, model: self.selectedModel,
        runtime: self.capacity?.webgpu && !self.forceCPU ? 'webgpu' : 'wasm',
        capacity: self.capacity, contextTokens: REPORT_CONTEXT_TOKENS,
      });
    },

    async copyDiagnostic(): Promise<void> {
      const self = this as unknown as ReportsAppState;
      try {
        await navigator.clipboard.writeText(self.diagnosticText);
        self.diagnosticStatus = 'Diagnostic copied.';
      } catch {
        self.diagnosticStatus = 'Copy unavailable. Select and copy the diagnostic text below.';
      }
    },

    get modelDescription(): string {
      const self = this as unknown as ReportsAppState;
      const model = reportModel(self.selectedModel);
      if ((!self.capacity?.webgpu || self.forceCPU) && model.id === '0.6B') {
        return 'About 640 MB download. Runs on your CPU; generation will be slower.';
      }
      return `About ${model.downloadMB >= 1000 ? (model.downloadMB / 1000).toFixed(1) + ' GB' : model.downloadMB + ' MB'} download. Requires WebGPU; the base model uses roughly ${(model.gpuMB / 1000).toFixed(1)} GB of GPU memory, plus memory for longer reports. More is needed without half-precision support.`;
    },

    get recommendation(): string {
      const self = this as unknown as ReportsAppState;
      if (self.checking) return 'Checking this browser…';
      const name = reportModel(self.recommendedModel).name;
      if (self.capacity?.ios) return `${name} is suggested on iPhone and iPad${self.capacity.webgpu ? '' : ' in CPU mode because WebGPU is unavailable'}. You can choose another model. Memory pressure during loading or generation may reload the page; CPU mode also needs substantial memory.`;
      if (!self.capacity?.webgpu) return `${name} is suggested in CPU mode because WebGPU is unavailable.`;
      return `${name} is suggested from this browser’s memory and storage estimates. Free GPU memory cannot be measured reliably; you can choose another model.`;
    },

    modelChanged(): void {
      const self = this as unknown as ReportsAppState;
      self.clearChat();
      self.state = 'idle';
      self.output = '';
      self.errorMsg = '';
      self.runtimeKind = null;
      self.forceCPU = false;
      try { localStorage.setItem(MODEL_PREF_KEY, self.selectedModel); } catch { /* Optional. */ }
    },

    async useCPU(): Promise<void> {
      const self = this as unknown as ReportsAppState;
      if (self.busy) return;
      self.selectedModel = '0.6B';
      self.modelChanged();
      self.forceCPU = true;
      await self.downloadModel();
    },

    get statusLabel(): string {
      const self = this as unknown as ReportsAppState;
      return statusFor(self.state, self.downloadPct, self.runtimeKind);
    },

    get outputHtml(): string {
      const self = this as unknown as ReportsAppState;
      return renderMarkdown(self.output);
    },

    chatMarkdown(text: string): string {
      return renderMarkdown(text);
    },

    clearChat(): void {
      const self = this as unknown as ReportsAppState;
      self.chatVersion++;
      self.chatTurns = [];
      self.chatAnswer = '';
      self.chatError = '';
      self.chatContext = '';
    },

    destroy(): void {
      (this as unknown as ReportsAppState).clearChat();
    },

    async askQuestion(): Promise<void> {
      const self = this as unknown as ReportsAppState;
      if (self.busy || !self.chatQuestion.trim()) return;
      if (self.state !== 'ready' && self.state !== 'done') { self.chatError = 'Load a model first.'; return; }
      if (runtimeBusy) { self.chatError = 'The local model is busy. Please wait.'; return; }
      const question = self.chatQuestion.trim();
      if (question.length > 1000) { self.chatError = 'Keep your question under 1,000 characters.'; return; }
      const scope = buildReportDataUrl();
      const version = self.chatVersion;
      let previousState: ReportState = self.state;
      let inferenceStarted = false;
      const current = () => version === self.chatVersion && scope === buildReportDataUrl();
      runtimeBusy = true;
      self.chatBusy = true;
      self.chatError = '';
      self.chatAnswer = '';
      self.trackTask('chat-data');
      try {
        const url = new URL(scope, window.location.origin);
        if (url.searchParams.get('period') === 'custom') {
          const from = url.searchParams.get('from') || '', to = url.searchParams.get('to') || '';
          if (!from || !to || from > to) throw new Error('Choose a valid custom date range and press Apply.');
          const dash = window.Alpine?.store('dash') as { appliedCustomFrom: string; appliedCustomTo: string };
          if (from !== dash.appliedCustomFrom || to !== dash.appliedCustomTo) throw new Error('Press Apply to confirm the custom date range before asking.');
        }
        const res = await fetch(scope, { credentials: 'same-origin', headers: { 'X-CSRF-Token': getCSRFToken() } });
        if (!res.ok) throw new Error(`Could not load the selected analytics (HTTP ${res.status}). Try again.`);
        const payload = await res.json() as ReportPayload;
        if (!current()) return;
        const messages = buildChatMessages(payload, question, self.chatTurns);
        self.chatContext = `${payload.site.name} · ${payload.from} → ${payload.to} (end exclusive) · ${getUserTz()} · current filters`;
        const r = await self.ensureLoaded();
        if (!current()) return;
        self.trackTask('chat');
        inferenceStarted = true;
        let lastPaint = 0;
        const answer = await r.generate(messages, text => {
          if (!current() || performance.now() - lastPaint < 80) return;
          lastPaint = performance.now();
          self.chatAnswer = text;
        }, CHAT_MAX_TOKENS);
        if (!current()) return;
        self.chatTurns = [...self.chatTurns, { question, answer }].slice(-20);
        self.chatQuestion = '';
        self.chatAnswer = '';
        requestAnimationFrame(() => {
          if (!current()) return;
          const log = document.querySelector('.report-chat-history');
          if (log) log.scrollTop = log.scrollHeight;
        });
      } catch (err) {
        self.diagnosticText = captureAIError(err);
        if (inferenceStarted) {
          if (runtime) await runtime.dispose().catch(() => {});
          runtime = null;
          previousState = 'idle';
        }
        if (current()) self.chatError = err instanceof Error ? err.message : String(err);
      } finally {
        markModelLoad(false);
        self.state = previousState;
        self.chatBusy = false;
        runtimeBusy = false;
      }
    },

    async ensureLoaded(): Promise<InferenceRuntime> {
      const self = this as unknown as ReportsAppState;
      const capacity = await browserCapacity();
      self.capacity = capacity;
      const useGPU = capacity.webgpu && !self.forceCPU;
      if (!useGPU && self.selectedModel !== '0.6B') {
        throw new Error('This model requires WebGPU. Choose Qwen3 0.6B to run on the CPU.');
      }
      if (runtime && runtime.model === self.selectedModel && runtime.kind === (useGPU ? 'webgpu' : 'wasm')) {
        self.runtimeKind = runtime.kind;
        return runtime;
      }
      if (runtime) {
        await runtime.dispose();
        runtime = null;
      }
      const r = useGPU ? new WebLLMRuntime(self.selectedModel, capacity.shaderF16) : new WllamaRuntime();
      self.runtimeKind = r.kind;
      self.trackTask('loading');
      try {
        await r.load((pct) => {
          self.state = 'downloading';
          self.downloadPct = pct;
        });
      } catch (err) {
        self.diagnosticText = captureAIError(err);
        throw err;
      } finally {
        markModelLoad(false);
      }
      runtime = r;
      return r;
    },

    async downloadModel(): Promise<void> {
      const self = this as unknown as ReportsAppState;
      if (self.busy) return;
      if (runtimeBusy) { self.errorMsg = 'Another report is still running. Please wait for it to finish.'; return; }
      runtimeBusy = true;
      self.errorMsg = '';
      self.state = 'downloading';
      self.downloadPct = 0;
      self.trackTask('loading');
      try {
        await self.ensureLoaded();
        self.state = 'ready';
        self.downloadPct = 100;
      } catch (err) {
        self.diagnosticText = captureAIError(err);
        self.state = 'idle';
        self.errorMsg = reportLoadError(err);
      } finally {
        markModelLoad(false);
        runtimeBusy = false;
      }
    },

    async generate(): Promise<void> {
      const self = this as unknown as ReportsAppState;
      if (self.busy) return;
      if (runtimeBusy) { self.errorMsg = 'Another report is still running. Please wait for it to finish.'; return; }
      runtimeBusy = true;
      self.state = 'generating';
      self.errorMsg = '';
      self.output = '';
      self.trackTask('report-data');
      try {
        const res = await fetch(buildReportDataUrl(), {
          credentials: 'same-origin',
          headers: { 'X-CSRF-Token': getCSRFToken() },
        });
        if (!res.ok) {
          throw new Error(`Failed to load analytics data (HTTP ${res.status}). Check the selected dates and try again.`);
        }
        const payload = (await res.json()) as ReportPayload;
        const messages = buildReportMessages(payload);
        const r = await self.ensureLoaded();
        self.state = 'generating';
        self.trackTask('report');

        let lastPaint = 0;
        const final = await r.generate(messages, (text) => {
          if (performance.now() - lastPaint < 80) return;
          lastPaint = performance.now();
          self.output = text;
        });
        self.state = 'done';
        self.output = final;
      } catch (err) {
        self.diagnosticText = captureAIError(err);
        if (runtime) { await runtime.dispose().catch(() => {}); runtime = null; }
        self.state = 'idle';
        self.errorMsg = err instanceof Error ? err.message : String(err);
      } finally {
        markModelLoad(false);
        runtimeBusy = false;
      }
    },

    async downloadPDF(): Promise<void> {
      const self = this as unknown as ReportsAppState;
      if (!self.output) return;
      try {
        const doc = await PDFDocument.create();
        const fonts: PdfFonts = {
          body: await doc.embedFont(StandardFonts.Helvetica),
          bold: await doc.embedFont(StandardFonts.HelveticaBold),
          italic: await doc.embedFont(StandardFonts.HelveticaOblique),
          boldItalic: await doc.embedFont(StandardFonts.HelveticaBoldOblique),
          mono: await doc.embedFont(StandardFonts.Courier),
          monoBold: await doc.embedFont(StandardFonts.CourierBold),
        };
        const pageW = 595.28;
        const pageH = 841.89;
        const margin = 56;

        const ctx: PdfCtx = {
          doc,
          page: doc.addPage([pageW, pageH]),
          fonts,
          pageW,
          pageH,
          margin,
          maxW: pageW - margin * 2,
          y: pageH - margin,
        };

        ctx.page.drawText('Nanolytica Report', {
          x: margin, y: ctx.y, size: 18, font: fonts.bold,
        });
        ctx.y -= 24;
        ctx.page.drawText(new Date().toLocaleString(), {
          x: margin, y: ctx.y, size: 10, font: fonts.body,
        });
        ctx.y -= 22;

        const blocks = marked.lexer(self.output) as BlockToken[];
        renderBlocks(ctx, blocks);

        const bytes = await doc.save();
        const blob = new Blob([new Uint8Array(bytes)], { type: 'application/pdf' });
        const url = URL.createObjectURL(blob);
        const a = document.createElement('a');
        a.href = url;
        a.download = `nanolytica-report-${Date.now()}.pdf`;
        document.body.appendChild(a);
        a.click();
        document.body.removeChild(a);
        URL.revokeObjectURL(url);
      } catch (err) {
        self.errorMsg = err instanceof Error ? err.message : String(err);
      }
    },
  }));
}

if (window.Alpine) {
  registerComponent();
} else {
  document.addEventListener('alpine:init', registerComponent);
}
