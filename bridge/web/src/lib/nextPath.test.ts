import { describe, expect, it } from 'vitest';
import { dshHandoffUrl } from './nextPath';

describe('dshHandoffUrl', () => {
  it('adds the token once, ahead of any hash', () => {
    expect(dshHandoffUrl('/dsh/a?x=1&token=old#h', 'new')).toBe('/dsh/a?x=1&token=new#h');
  });
  it('hands the token only to /dsh/ pages', () => {
    for (const next of ['/usage', '/dsh/../api/v1/status', '//evil.example/dsh/', null]) {
      expect(dshHandoffUrl(next, 't')).toBeNull();
    }
    expect(dshHandoffUrl('/dsh/a', '')).toBeNull();
  });
});
