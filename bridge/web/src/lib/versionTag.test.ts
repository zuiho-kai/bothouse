import { describe, expect, it } from 'vitest';
import { buildInfoTitle, versionTag } from './utils';

// #3090 #14/#24: a source build says "dev"; the commit must show so a screenshot names the build.
describe('versionTag', () => {
  it('adds the short commit to a dev build', () => {
    expect(versionTag('dev', 'b74ab7cb1234567890')).toBe('dev · b74ab7c');
    expect(versionTag('dev')).toBe('dev');
  });
  it('keeps release and describe versions as they were', () => {
    expect(versionTag('1.2.3', 'abc1234')).toBe('v1.2.3');
    expect(versionTag('v0.1.111-32-ge5b5fe185', 'e5b5fe185')).toBe('v0.1.111-32-ge5b5fe185');
    expect(versionTag('')).toBe('');
  });
  it('builds hover text only from what the bridge reported', () => {
    expect(buildInfoTitle('abc', '2026-12-14T08:00:00Z')).toBe('commit abc · built 2026-12-14T08:00:00Z');
    expect(buildInfoTitle()).toBeUndefined();
  });
});
