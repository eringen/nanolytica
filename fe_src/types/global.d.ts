/**
 * Global type declarations for Nanolytica Cloud
 */

interface TalkDOMGlobal {
  send: (msg: string) => Promise<unknown>;
  deliver: (el: HTMLElement, selector: string, args: unknown[]) => Promise<unknown>;
  methods: Record<string, (...args: unknown[]) => unknown>;
}

interface AlpineInstance {
  plugin: (plugin: unknown) => void;
  morph: (from: Element, to: string | Element, options?: Record<string, unknown>) => void;
  initTree: (el: HTMLElement) => void;
  store: (name: string, value?: unknown) => unknown;
  data: (name: string, fn: () => Record<string, unknown>) => void;
  start: () => void;
}

interface Window {
  Alpine?: AlpineInstance;
  Nanolytica?: {
    track: () => void;
  };
  doNotTrack: string | undefined;
  talkDOM?: TalkDOMGlobal;
}

interface Navigator {
  doNotTrack: string | undefined;
  sendBeacon: (url: string, data?: Blob | FormData | ArrayBufferView) => boolean;
}


declare module "@alpinejs/morph" { const plugin: unknown; export default plugin; }
