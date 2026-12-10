import { describe, expect, it } from 'vitest';
import { collabPageUrl, collabPageUrlKeepQuery } from './collabPages';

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

  it('trades the panel token for the /dsh/-only cookie on that hop, and only there', () => {
    expect(collabPageUrl('wiki-galaxy', '', 'secret token')).toBe('/dsh/collab/wiki-galaxy?token=secret%20token');
    // Inside the DSH sidebar entry the frame is same-origin with DSH and needs no token.
    expect(collabPageUrl('wiki-galaxy', '/collab/panel', 'secret')).toBe('/collab/wiki-galaxy');
  });
});

// #2739: /devices and /bridge moved to the 设备与外接端 page (dsh/collab/devices.html).
describe('collabPageUrlKeepQuery', () => {
  it('keeps the old query and adds the token only on the /dsh/ hop', () => {
    expect(collabPageUrlKeepQuery('devices', '?embed=desktop&scheme=dark', '', 'tok'))
      .toBe('/dsh/collab/devices?token=tok&embed=desktop&scheme=dark');
    expect(collabPageUrlKeepQuery('devices', '?embed=desktop', '/collab/panel', 'tok'))
      .toBe('/collab/devices?embed=desktop');
  });
  it('drops the panel login query (token, next)', () => {
    expect(collabPageUrlKeepQuery('devices', '?token=old&next=%2Fdevices', '', ''))
      .toBe('/dsh/collab/devices');
  });
});
