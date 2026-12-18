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
 *     the management server's `/dsh/` proxy. Every API call the panel signs with its token also
 *     sets the proxy's /dsh/-only cookie (#3110, bridge/core/management.go wrap), so no token
 *     travels in these addresses.
 *
 * @param page - collab page name.
 * @param mountPath - panel mount path; defaults to the page's own base.
 * @returns absolute path the browser should request.
 */
export function collabPageUrl(page: CollabPage, mountPath: string = BASE_PATH): string {
  return `${collabBase(mountPath)}/collab/${page}`;
}

/** Where the collab pages live as seen from a panel mounted at `mountPath`. */
function collabBase(mountPath: string): string {
  const base = mountPath.replace(/\/+$/, '');
  const embedded = base === PANEL_MOUNT || base.endsWith(PANEL_MOUNT);
  return embedded ? base.slice(0, -PANEL_MOUNT.length) : `${base}/dsh`;
}

/**
 * The channels (chat) page in a plain browser: `/collab`, served by DSH or by the standalone channel
 * page without DSH — the address the desktop window frames for its 频道 entry (DesktopShell).
 */
export function channelsPageUrl(mountPath: string = BASE_PATH): string {
  return `${collabBase(mountPath)}/collab`;
}

/**
 * URL of DSH's channels page as seen from this panel: same two mounts as collabPageUrl, but the
 * DSH app shell itself (opened on its channels panel) rather than a /collab page.
 */
export function dshChannelsUrl(mountPath: string = BASE_PATH): string {
  return `${collabBase(mountPath)}/#channels`;
}

/**
 * collabPageUrl for an old panel address that moved to a collab page: the old address's query
 * (?embed=desktop, ?scheme=…) rides along; `token` and `next` belong to the panel login and are
 * not carried.
 * @param page - collab page name.
 * @param search - the old address's query string, with or without '?'.
 * @param mountPath - panel mount path; defaults to the page's own base.
 */
export function collabPageUrlKeepQuery(page: CollabPage, search: string, mountPath: string = BASE_PATH): string {
  const path = collabPageUrl(page, mountPath);
  const q = new URLSearchParams();
  new URLSearchParams(search).forEach((value, key) => {
    if (key !== 'token' && key !== 'next') q.append(key, value);
  });
  const rest = q.toString();
  return rest ? `${path}?${rest}` : path;
}
