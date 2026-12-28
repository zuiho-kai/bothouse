import { beforeEach, describe, expect, it } from 'vitest';
import { normalizeModelShortlist, readModelShortlist, writeModelShortlist } from './roleModelShortlist';

beforeEach(() => localStorage.clear());

describe('per-role model shortlist storage', () => {
  it('keeps one role list independently from another and round-trips exact IDs', () => {
    const models = ['Opus', 'sonnet', 'Haiku'];
    writeModelShortlist('dev', models);
    writeModelShortlist('review', ['Haiku']);

    expect(readModelShortlist('dev')).toEqual(models);
    expect(readModelShortlist('review')).toEqual(['Haiku']);
    expect(readModelShortlist('missing')).toBeNull();
  });

  it('treats damaged or unusable local data as no preference', () => {
    localStorage.setItem('cc.roleModelShortlist.v1:dev', '{bad json');
    expect(readModelShortlist('dev')).toBeNull();
    localStorage.setItem('cc.roleModelShortlist.v1:dev', JSON.stringify(['model-A', '', 'model-B']));
    expect(readModelShortlist('dev')).toBeNull();
    localStorage.setItem('cc.roleModelShortlist.v1:dev', JSON.stringify({ models: ['model-A'] }));
    expect(readModelShortlist('dev')).toBeNull();
  });

  it('first visit starts with every advertised model, in the Agent order and spelling', () => {
    expect(normalizeModelShortlist(['b', 'A', 'a', 'A', ''], 'b', null)).toEqual(['b', 'A', 'a']);
  });

  it('restores remembered entries that still exist and always keeps the current default checked', () => {
    expect(normalizeModelShortlist(['a', 'B', 'c', 'd'], 'c', ['d', 'retired'])).toEqual(['c', 'd']);
    expect(normalizeModelShortlist(['a', 'B', 'c'], 'c', ['retired'])).toEqual(['c']);
    expect(normalizeModelShortlist(['a', 'B', 'c'], 'retired', ['B'])).toEqual(['B']);
  });
});
