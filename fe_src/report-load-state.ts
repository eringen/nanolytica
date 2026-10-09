import type { BrowserCapacity } from './report-models';

const KEY = 'nanolytica_report_load';
const ACTIVE_KEY = KEY + '_details';
const ERROR_KEY = KEY + '_error';

interface TaskDetails {
  stage: 'loading' | 'report-data' | 'report' | 'chat-data' | 'chat';
  model: string;
  runtime: string;
  capacity: BrowserCapacity | null;
  contextTokens: number;
}

interface Diagnostic {
  version: number;
  stage: TaskDetails['stage'] | 'unknown';
  model: string;
  runtime: string;
  startedAt: string;
  browser: string;
  ios: boolean;
  webgpu: boolean;
  shaderF16: boolean;
  memoryGB: number | null;
  gpuLimits: BrowserCapacity['gpuLimits'] | null;
  contextTokens: number | null;
  crossOriginIsolated: boolean;
  status?: 'error' | 'interrupted';
  category?: string;
}

let active: Diagnostic | null = null;
let lastError = '';

export function errorCategory(error: unknown): string {
  const message = error instanceof Error ? error.message : String(error);
  if (/out of memory|memory unavailable|allocation|\boom\b/i.test(message)) return 'memory-allocation';
  if (/device.*lost|gpu.*lost/i.test(message)) return 'gpu-device-lost';
  if (/worker/i.test(message)) return 'worker-error';
  if (/storage|quota/i.test(message)) return 'storage';
  if (/fetch|network|download|HTTP/i.test(message)) return 'network-or-data';
  if (/limit|context/i.test(message)) return 'context-or-output-limit';
  return 'runtime-error';
}

function browserVersion(): string {
  const ua = navigator.userAgent;
  for (const name of ['Edg', 'CriOS', 'FxiOS', 'Chrome', 'Firefox', 'Version']) {
    const version = ua.match(new RegExp('\\b' + name + '/([\\d.]+)'))?.[1];
    if (version) return (name === 'Version' ? 'Safari' : name) + ' ' + version;
  }
  return 'unknown';
}

function saveError(diagnostic: Diagnostic): string {
  lastError = JSON.stringify(diagnostic, null, 2);
  try { sessionStorage.setItem(ERROR_KEY, JSON.stringify({ path: location.pathname, diagnostic })); }
  catch { /* Copy remains available without browser storage. */ }
  return lastError;
}

export function lastAIDiagnostic(): string {
  if (lastError) return lastError;
  try {
    const stored = JSON.parse(sessionStorage.getItem(ERROR_KEY) || 'null');
    if (stored?.path === location.pathname) return JSON.stringify(stored.diagnostic, null, 2);
  } catch { /* Ignore unavailable or malformed storage. */ }
  return '';
}

export function captureAIError(error: unknown): string {
  if (!active) return lastAIDiagnostic();
  return saveError({ ...active, status: 'error', category: errorCategory(error) });
}

export function recoverAIDiagnostic(): string {
  try {
    const stored = JSON.parse(sessionStorage.getItem(ACTIVE_KEY) || 'null');
    if (stored?.path === location.pathname) {
      return saveError({ ...stored.diagnostic, status: 'interrupted', category: 'cause-unknown-reload-or-termination' });
    }
  } catch { /* Older loads may have no diagnostic details. */ }
  return lastAIDiagnostic();
}

export function interruptedModelLoad(): boolean {
  try { return sessionStorage.getItem(KEY) === location.pathname; }
  catch { return false; }
}

export function markModelLoad(loading: boolean, details?: TaskDetails): void {
  if (loading && details) {
    active = {
      version: 1, stage: details.stage, model: details.model, runtime: details.runtime,
      startedAt: new Date().toISOString(), browser: browserVersion(),
      ios: details.capacity?.ios || false, webgpu: details.capacity?.webgpu || false,
      shaderF16: details.capacity?.shaderF16 || false, memoryGB: details.capacity?.memoryGB ?? null,
      gpuLimits: details.capacity?.gpuLimits ?? null, contextTokens: details.contextTokens,
      crossOriginIsolated: globalThis.crossOriginIsolated === true,
    };
  }
  if (!loading) active = null;
  try {
    if (loading) {
      sessionStorage.setItem(KEY, location.pathname);
      if (active) sessionStorage.setItem(ACTIVE_KEY, JSON.stringify({ path: location.pathname, diagnostic: active }));
    } else {
      sessionStorage.removeItem(KEY);
      sessionStorage.removeItem(ACTIVE_KEY);
    }
  } catch { /* Recovery is optional when storage is unavailable. */ }
}
