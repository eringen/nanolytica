import morph from '@alpinejs/morph';

let key = '', revision = 0, replace = true, lastHTML = '', pending = false, changed = false;
export function liveReceiver(): string { return 'content-live-' + revision; }
export function contentChanged(): boolean { return changed; }
export function contentReady(): boolean { return !pending; }
export function prepareContent(url: string): { revision: number; finish: () => boolean } {
  const el = document.getElementById('content');
  if (key !== url) {
    key = url; replace = true; lastHTML = '';
    const store = window.Alpine?.store('dash') as { _activeBreakdown: string };
    store._activeBreakdown = '';
  }
  revision++;
  if (el) {
    const socket = el.getAttribute('receiver')?.split(' ws: ')[1];
    el.setAttribute('receiver', 'content ' + liveReceiver() + (socket ? ' ws: ' + socket : ''));
  }
  pending = true;
  const requestRevision = revision;
  return { revision, finish: () => {
    if (requestRevision !== revision) return false;
    pending = false;
    return true;
  } };
}
export function installUpdates(alpine: AlpineInstance): void {
  alpine.plugin(morph);
  const td = window.talkDOM!;
  const apply = td.methods['apply:']!;
  td.methods['apply:'] = (...args: unknown[]) => {
    const [el, content, op] = args as [HTMLElement, string, string];
    if (el.id !== 'content') return apply(...args);
    if (op !== 'inner') { lastHTML = ''; return apply(...args); }
    changed = content !== lastHTML;
    if (!changed) return content;
    if (replace) {
      apply(...args);
      replace = false;
    } else {
      const next = el.cloneNode(false) as HTMLElement;
      next.innerHTML = content;
      alpine.morph(el, next, {
        key: (node: Element) => node.id || node.getAttribute('data-ui-key'),
        updating: (from: Node, to: Node, _childrenOnly: () => void, skip: () => void, skipChildren: () => void) => {
          if (!(from instanceof HTMLElement) || !(to instanceof HTMLElement)) return;
          // Charts own their canvas and controls; only their data attributes change.
          if (from.matches('.analytics-chart, #combined-chart, .overview-sparkline, .activity-heatmap')) {
            for (const attr of Array.from(from.attributes)) if (attr.name.startsWith('data-') && !to.hasAttribute(attr.name)) from.removeAttribute(attr.name);
            for (const attr of Array.from(to.attributes)) if (attr.name.startsWith('data-')) from.setAttribute(attr.name, attr.value);
            skip(); return;
          }
          // Keep lazily fetched details until the selection (URL key) changes.
          if (from.matches('[data-preserve-content]') && from.childNodes.length) { skip(); return; }
          if (from instanceof HTMLDetailsElement && to instanceof HTMLDetailsElement) to.open = from.open;
          if (from === document.activeElement && from.matches('input, textarea, select')) { skip(); return; }
          if (from === document.getElementById('content')) return;
          // Equal static subtrees need no traversal. Stateful Alpine roots still morph.
          if (!from.hasAttribute('x-data') && from.isEqualNode(to)) skipChildren();
        },
      });
    }
    lastHTML = content;
    return content;
  };
}
