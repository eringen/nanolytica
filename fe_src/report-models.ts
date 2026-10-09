export const REPORT_MODELS = [
  { id: '4B', name: 'Qwen3 4B', label: 'Quality', downloadMB: 2300, gpuMB: 3432 },
  { id: '1.7B', name: 'Qwen3 1.7B', label: 'Balanced', downloadMB: 1000, gpuMB: 2037 },
  { id: '0.6B', name: 'Qwen3 0.6B', label: 'Lightweight', downloadMB: 400, gpuMB: 1404 },
] as const;

export type ReportModelID = typeof REPORT_MODELS[number]['id'];
export interface BrowserCapacity {
  ios?: boolean;
  webgpu: boolean;
  shaderF16: boolean;
  memoryGB: number | null;
  availableBytes: number | null;
  gpuLimits?: { maxBufferSize: number | null; maxStorageBufferBindingSize: number | null };
}

export function reportModel(id: string) {
  return REPORT_MODELS.find(model => model.id === id) || REPORT_MODELS[1];
}

export function webLLMModelID(id: ReportModelID, shaderF16: boolean): string {
  return `Qwen3-${id}-q4f${shaderF16 ? '16' : '32'}_1-MLC`;
}

export function recommendModel(capacity: BrowserCapacity): ReportModelID {
  if (capacity.ios || !capacity.webgpu || capacity.memoryGB === null || capacity.memoryGB <= 4) return '0.6B';
  let choice: ReportModelID = capacity.shaderF16 && (capacity.memoryGB || 0) >= 8 ? '4B' : '1.7B';
  if (capacity.availableBytes !== null) {
    if (capacity.availableBytes < 2.8e9) choice = '1.7B';
    if (capacity.availableBytes < 1.3e9) choice = '0.6B';
  }
  return choice;
}

export function isIOSBrowser(nav: { userAgent: string; platform: string; maxTouchPoints: number }): boolean {
  return /iPhone|iPad|iPod/i.test(nav.userAgent) || (nav.platform === 'MacIntel' && nav.maxTouchPoints > 1);
}

export async function browserCapacity(): Promise<BrowserCapacity> {
  const nav = navigator as Navigator & {
    deviceMemory?: number;
    gpu?: { requestAdapter(): Promise<{ features: { has(name: string): boolean }; limits?: { maxBufferSize: number; maxStorageBufferBindingSize: number } } | null> };
  };
  const capacity: BrowserCapacity = {
    ios: isIOSBrowser(nav), webgpu: false, shaderF16: false, memoryGB: nav.deviceMemory || null, availableBytes: null,
  };
  try {
    const adapter = await nav.gpu?.requestAdapter();
    capacity.webgpu = Boolean(adapter);
    capacity.shaderF16 = adapter?.features.has('shader-f16') || false;
    capacity.gpuLimits = { maxBufferSize: adapter?.limits?.maxBufferSize ?? null, maxStorageBufferBindingSize: adapter?.limits?.maxStorageBufferBindingSize ?? null };
  } catch { /* CPU remains available. */ }
  try {
    const storage = await nav.storage?.estimate();
    if (storage?.quota !== undefined && storage.usage !== undefined) {
      capacity.availableBytes = Math.max(0, storage.quota - storage.usage);
    }
  } catch { /* Storage estimates are optional. */ }
  return capacity;
}

export function checkStorage(capacity: BrowserCapacity, requiredBytes: number, cached: boolean): void {
  if (!cached && capacity.availableBytes !== null && capacity.availableBytes < requiredBytes) {
    throw new Error('Not enough browser storage for this model. Choose a smaller model or free space in browser settings.');
  }
}

export function reportLoadError(error: unknown): string {
  const message = error instanceof Error ? error.message : String(error);
  if (/failed to fetch|networkerror|load failed/i.test(message)) {
    return 'A model download could not be reached. Check your connection and allow downloads from Hugging Face and its CDN. If this persists, the site or proxy security policy may be blocking the download. Switching to CPU also requires a download.';
  }
  return message;
}
