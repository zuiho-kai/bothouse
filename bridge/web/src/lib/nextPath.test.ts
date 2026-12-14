import { describe, expect, it } from 'vitest';
import { dshHandoffUrl } from './nextPath';

describe('dshHandoffUrl', () => {
  it('keeps the page address and drops a stale token (#3110: the cookie signs the page in)', () => {
    expect(dshHandoffUrl('/dsh/a?x=1&token=old#h')).toBe('/dsh/a?x=1#h');
    expect(dshHandoffUrl('/dsh/collab')).toBe('/dsh/collab');
  });
  it('is only for /dsh/ pages', () => {
    for (const next of ['/usage', '/dsh/../api/v1/status', '//evil.example/dsh/', null]) {
      expect(dshHandoffUrl(next)).toBeNull();
    }
  });
});
