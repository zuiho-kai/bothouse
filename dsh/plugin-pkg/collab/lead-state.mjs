import { existsSync, mkdirSync, readFileSync, renameSync, writeFileSync } from 'node:fs';
import { dirname } from 'node:path';

/**
 * The product-wide primary-role state shared with bridge and the optional
 * gate. An absent file means the configured fallback is still in effect.
 */
export class LeadState {
  constructor(path, logger) {
    this.path = path;
    this.logger = logger;
  }

  selected() {
    if (!existsSync(this.path)) return undefined;
    try {
      const value = JSON.parse(readFileSync(this.path, 'utf8'));
      const lead = typeof value?.lead === 'string' ? value.lead.trim() : '';
      return lead || undefined;
    } catch (error) {
      this.logger?.warn?.('collab: cannot read lead state %s: %s', this.path, error?.message ?? error);
      return undefined;
    }
  }

  /** #2282: the selection was made by the install (auto), not by the user: it may follow the first usable member. */
  auto() {
    if (!existsSync(this.path)) return true;
    try { return JSON.parse(readFileSync(this.path, 'utf8'))?.auto === true; } catch { return true; }
  }

  /**
   * auto: the install picked it, the user did not (same flag the bridge writes, core/setup_dsh_team.go
   * selectDSHLeadIfUnset): the gate adds no "user switched the primary role" note for it.
   */
  set(id, name, { auto = false } = {}) {
    mkdirSync(dirname(this.path), { recursive: true, mode: 0o700 });
    const temp = `${this.path}.tmp-${process.pid}`;
    // #2353: an install pick has no "at", like the bridge's own first record (core/lead_entry.go): "at" is what tells
    // the bridge a switch happened, and with it a fresh install's first reply opened with "已接手主角色" (lead_handoff.go).
    writeFileSync(temp, `${JSON.stringify(auto ? { lead: id, name, auto: true } : { lead: id, name, at: new Date().toISOString() })}\n`, { mode: 0o600 });
    renameSync(temp, this.path);
  }
}
