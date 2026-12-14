import api from './client';
import { getStatus } from './status';

let ready: Promise<void> | null = null;
let readyFor = '';

/**
 * #3110: resolves once a call signed with the panel token has come back, which also set the management
 * server's /dsh/-only cookie (bridge/core/management.go wrap). A page that opens or frames a /dsh/ address
 * right away (a direct visit to /devices or /wiki-galaxy) waits for it so the first request is signed in.
 * A failed call resolves too: the /dsh/ proxy then sends the page to the sign-in, as before.
 */
export function dshCookieReady(): Promise<void> {
  const token = api.getToken();
  if (!ready || readyFor !== token) {
    readyFor = token;
    ready = getStatus().then(() => undefined, () => undefined);
  }
  return ready;
}
