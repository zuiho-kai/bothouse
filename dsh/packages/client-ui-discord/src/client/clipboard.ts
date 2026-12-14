// #2352: phones open the page over plain http on the LAN, where browsers hide
// navigator.clipboard. Fall back to selecting a hidden textarea and execCommand('copy'),
// the way clipboard.js does it: not readonly while selecting (iOS will not select a
// readonly field), 12pt so iOS does not zoom, placed at the current scroll offset so the
// page does not jump. Call it straight from the click handler: the fallback needs the tap.
export function copyText(text: string): Promise<boolean> {
  const clip = globalThis.navigator?.clipboard;
  if (typeof clip?.writeText === 'function') {
    return clip.writeText(text).then(() => true, () => execCopy(text));
  }
  return Promise.resolve(execCopy(text));
}

function execCopy(text: string): boolean {
  if (typeof document === 'undefined' || typeof document.execCommand !== 'function') return false;
  const el = document.createElement('textarea');
  el.value = text;
  el.style.fontSize = '12pt';
  el.style.border = '0';
  el.style.padding = '0';
  el.style.margin = '0';
  el.style.position = 'absolute';
  el.style.left = '-9999px';
  el.style.top = `${window.pageYOffset || document.documentElement.scrollTop}px`;
  const active = document.activeElement as HTMLElement | null;
  document.body.appendChild(el);
  el.focus();
  el.select();
  el.setSelectionRange(0, text.length);
  try {
    return document.execCommand('copy');
  } catch {
    return false;
  } finally {
    el.remove();
    window.getSelection()?.removeAllRanges();
    active?.focus?.();
  }
}
