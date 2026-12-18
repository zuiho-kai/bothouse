// Where to land after login. `next` comes from the URL the bridge prints (or from the path
// ProtectedRoute remembers), so only a same-site absolute path is allowed: an absolute URL or a
// protocol-relative `//host` would send the browser off-site right after a login.
export function sameSitePath(next: string | null | undefined): string {
  if (!next) return '/roles';
  if (!next.startsWith('/') || next.startsWith('//')) return '/roles';
  return next;
}
// A `/dsh/` target (the proxy's sign-in hop, #3149) is not an SPA route: it needs a full page load. The
// signed API call made just before (getStatus) has set the proxy's /dsh/ cookie (#3110), so no token
// rides in the address. Returns that address, or null when `next` is an ordinary SPA path.
export function dshHandoffUrl(next: string | null | undefined): string | null {
  const path = sameSitePath(next);
  if (!path.startsWith('/dsh/')) return null;
  // Parsed, so `/dsh/../x` cannot land elsewhere; a stale `?token=` from an old link is dropped.
  const target = new URL(path, window.location.origin);
  if (!target.pathname.startsWith('/dsh/')) return null;
  target.searchParams.delete('token');
  return target.pathname + target.search + target.hash;
}
