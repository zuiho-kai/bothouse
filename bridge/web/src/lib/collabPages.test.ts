import { describe, expect, it } from 'vitest';
import { channelsPageUrl, collabPageUrl, collabPageUrlKeepQuery } from './collabPages';

// #145: the bothouse panel frames the collab wiki galaxy page. Which URL that is depends on how
// the panel itself was mounted, and the two mounts differ in where the DSH pages live.
describe('collabPageUrl', () => {
  it('uses the DSH origin directly when the panel runs inside the DSH sidebar entry', () => {
    // /collab/panel/ is on the DSH origin itself, so /collab/* is same-origin and signed in.
    expect(collabPageUrl('wiki-galaxy', '/collab/panel')).toBe('/collab/wiki-galaxy');
    expect(collabPageUrl('desk', '/collab/panel/')).toBe('/collab/desk');
  });

  it('goes through the management server proxy when the panel is opened directly', () => {
    expect(collabPageUrl('wiki-galaxy', '')).toBe('/dsh/collab/wiki-galaxy');
    expect(collabPageUrl('desk', '/')).toBe('/dsh/collab/desk');
  });

  it('never puts the panel token in the address (#3110: the signed API calls set the /dsh/ cookie)', () => {
    expect(collabPageUrl('wiki-galaxy', '')).not.toContain('token');
  });
});

// #3110: 「对话」 and 开始聊天 open the chat through the panel's own origin, like the desktop rail's 频道.
describe('channelsPageUrl', () => {
  it('is /collab on the panel origin', () => {
    expect(channelsPageUrl('')).toBe('/dsh/collab');
    expect(channelsPageUrl('/collab/panel/')).toBe('/collab');
  });
});

// #2739: /devices and /bridge moved to the 设备与外接端 page (dsh/collab/devices.html).
describe('collabPageUrlKeepQuery', () => {
  it('keeps the old query', () => {
    expect(collabPageUrlKeepQuery('devices', '?embed=desktop&scheme=dark', ''))
      .toBe('/dsh/collab/devices?embed=desktop&scheme=dark');
    expect(collabPageUrlKeepQuery('devices', '?embed=desktop', '/collab/panel'))
      .toBe('/collab/devices?embed=desktop');
  });
  it('drops the panel login query (token, next)', () => {
    expect(collabPageUrlKeepQuery('devices', '?token=old&next=%2Fdevices', ''))
      .toBe('/dsh/collab/devices');
  });
});
