import { BASE_PATH } from './basePath';

/** Collab host pages this panel can show: the wiki galaxy, the team desk, and 设备与外接端. */
export type CollabPage = 'wiki-galaxy' | 'desk' | 'devices';

/** Prefix the DSH sidebar entry mounts the panel under (dsh/collab/panel.mjs PANEL_PREFIX). */
const PANEL_MOUNT = '/collab/panel';

/**
 * URL of a collab host page as seen from this panel (#145).
 *
 * Two mounts exist, and the panel's `<base href>` says which one it is:
 *   - inside the DSH sidebar entry the panel is at `/collab/panel/` on the DSH origin, so the
 *     collab pages are that same origin's `/collab/*` (the shell's sign-in already applies);
 *   - opened directly on the management server the panel is at `/`, and DSH pages come through
 *     the management server's `/dsh/` proxy, which trades the panel token for its own cookie.
 *
 * @param page - collab page name.
 * @param mountPath - panel mount path; defaults to the page's own base.
 * @param token - panel token, used only on the `/dsh/` proxy hop (bridge/core/management_dsh_proxy.go).
 * @returns absolute path the browser should request.
 */
export function collabPageUrl(
  page: CollabPage,
  mountPath: string = BASE_PATH,
  token: string = '',
): string {
  const base = mountPath.replace(/\/+$/, '');
  const embedded = base === PANEL_MOUNT || base.endsWith(PANEL_MOUNT);
  const dshBase = embedded ? base.slice(0, -PANEL_MOUNT.length) : `${base}/dsh`;
  const query = !embedded && token ? `?token=${encodeURIComponent(token)}` : '';
  return `${dshBase}/collab/${page}${query}`;
}

/**
 * URL of DSH's channels page as seen from this panel: same two mounts as collabPageUrl, but the
 * DSH app shell itself (opened on its channels panel) rather than a /collab page.
 */
export function dshChannelsUrl(mountPath: string = BASE_PATH, token: string = ''): string {
  return `${dshHomeUrl(mountPath, token)}#channels`;
}

/** URL of the chat page itself (no DSH shell around it), on the same two mounts. */
export function channelPageUrl(mountPath: string = BASE_PATH, token: string = ''): string {
  const [base, query] = dshHomeUrl(mountPath, token).split('?');
  return `${base}collab${query ? `?${query}` : ''}`;
}

/** DSH shell home, without assuming a stable settings deep link. */
export function dshHomeUrl(mountPath: string = BASE_PATH, token: string = ''): string {
  const base = mountPath.replace(/\/+$/, '');
  const embedded = base === PANEL_MOUNT || base.endsWith(PANEL_MOUNT);
  const dshBase = embedded ? base.slice(0, -PANEL_MOUNT.length) : `${base}/dsh`;
  const query = !embedded && token ? `?token=${encodeURIComponent(token)}` : '';
  return `${dshBase}/${query}`;
}

/**
 * collabPageUrl for an old panel address that moved to a collab page: the old address's query
 * (?embed=desktop, ?scheme=…) rides along; `token` and `next` belong to the panel login and are
 * not carried (the token is added again only on the /dsh/ hop, see collabPageUrl).
 * @param page - collab page name.
 * @param search - the old address's query string, with or without '?'.
 * @param mountPath - panel mount path; defaults to the page's own base.
 * @param token - panel token for the /dsh/ hop.
 */
export function collabPageUrlKeepQuery(
  page: CollabPage,
  search: string,
  mountPath: string = BASE_PATH,
  token: string = '',
): string {
  const target = collabPageUrl(page, mountPath, token);
  const [path, own = ''] = target.split('?');
  const q = new URLSearchParams(own);
  new URLSearchParams(search).forEach((value, key) => {
    if (key !== 'token' && key !== 'next' && !q.has(key)) q.append(key, value);
  });
  const rest = q.toString();
  return rest ? `${path}?${rest}` : path;
}
