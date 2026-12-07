import { join } from 'node:path';
import type { IncomingMessage, ServerResponse } from 'node:http';
import { resolveExisting, sendFile, sendText } from './http.ts';
import { PACKAGE_ROOT } from './paths.ts';

const assets = {
  '/overlay': ['assets/overlay', 'index.html', 'text/html; charset=utf-8'],
  '/overlay.css': ['assets/overlay', 'style.css', 'text/css; charset=utf-8'],
  '/overlay.js': ['lib', 'overlay.js', 'text/javascript; charset=utf-8'],
} as const;

export function isOverlayPath(path: string): path is keyof typeof assets {
  return Object.prototype.hasOwnProperty.call(assets, path);
}

/** The standalone root URL and the plugin's scoped URL serve the same three files. */
export function overlayAsset(path: string, method: string) {
  if (!isOverlayPath(path)) return undefined;
  if (method !== 'GET' && method !== 'HEAD') {
    return { kind: 'text', status: 405, body: 'dsh-pet: expected GET or HEAD' } as const;
  }
  const [dir, name, contentType] = assets[path];
  const file = resolveExisting(join(PACKAGE_ROOT, dir), name);
  return file
    ? ({ kind: 'file', file, contentType } as const)
    : ({ kind: 'text', status: 404, body: 'dsh-pet: overlay asset not found' } as const);
}

export function serveOverlay(req: IncomingMessage, res: ServerResponse, path: string): boolean {
  const asset = overlayAsset(path, req.method ?? 'GET');
  if (asset === undefined) return false;
  if (asset.kind === 'file') sendFile(req, res, asset.file, asset.contentType);
  else sendText(res, asset.status, asset.body);
  return true;
}
