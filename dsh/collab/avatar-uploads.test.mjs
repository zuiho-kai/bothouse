import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, existsSync, readFileSync, statSync, writeFileSync, readdirSync, utimesSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { Readable } from 'node:stream';
import { AvatarUploads } from './avatar-uploads.mjs';
import { checkAvatar, avatarImage } from './avatars.mjs';
import { Store } from './store.mjs';
import { Hub } from './hub.mjs';
import { Roster } from './roster.mjs';
import { memberAvatarRoute } from './plugin.mjs';

function fixture() {
  const dir = mkdtempSync(join(tmpdir(), 'avatar-upload-'));
  const uploads = new AvatarUploads(join(dir, 'avatars'));
  const store = new Store(join(dir, 'test.sqlite3'));
  const hub = new Hub(store, { warn() {} });
  const puts = [];
  const dsh = { putMember(m, opts) { puts.push({ id: m.id, avatarOnly: opts?.avatarOnly === true }); hub.setMember({ ...m, kind: 'dsh' }); }, dropMember(id) { hub.removeMember(id); } };
  const roster = new Roster(hub, dsh, undefined, uploads);
  const call = async (method, png, owner = true, id = 'coder') => {
    const req = Readable.from([Buffer.from(JSON.stringify({ png }))]);
    req.method = method;
    let status, result;
    const res = { setHeader() {}, writeHead(s) { status = s; }, end(body) { result = JSON.parse(body); } };
    await memberAvatarRoute(req, res, `/collab/api/members/${id}/avatar`, { roster, owner: () => owner });
    return { status, result };
  };
  const list = async (owner = true) => {
    const req = Readable.from([]);
    req.method = 'GET';
    let status, result;
    const res = { setHeader() {}, writeHead(s) { status = s; }, end(body) { result = JSON.parse(body); } };
    await memberAvatarRoute(req, res, '/collab/api/avatars/uploads', { roster, owner: () => owner });
    return { status, result };
  };
  return { dir, uploads, store, hub, roster, call, list, puts };
}

const UPLOAD_VALUE = /^upload:u-[0-9a-f]{20}\.png$/;
const fileOf = (avatar) => avatar.slice('upload:'.length);

test('avatar upload: owner stores PNG locally by content, emits members, replaces, survives reload', async () => {
  const f = fixture();
  await f.roster.create({ name: 'coder', cli: 'codex', persona: 'keep me', permissionPreset: 'read-only' });
  const events = [];
  f.hub.subscribe(e => events.push(e));
  const png = avatarImage('orange');
  const result = await f.call('POST', png.toString('base64'));
  assert.equal(result.status, 200);
  const first = result.result.member.avatar;
  assert.match(first, UPLOAD_VALUE);
  const path = join(f.dir, 'avatars', fileOf(first));
  assert.deepEqual(readFileSync(path), png);
  if (process.platform !== 'win32') { // Windows has no POSIX mode bits: stat reports 0o666
    assert.equal(statSync(path).mode & 0o777, 0o600);
    assert.equal(statSync(join(f.dir, 'avatars')).mode & 0o777, 0o700);
  }
  const memberEvent = () => events.filter(e => e.type === 'members').at(-1);
  assert.ok(memberEvent(), 'upload emits the updated member');
  const version = memberEvent().members[0].avatarVersion;
  const second = (await f.call('POST', avatarImage('whale').toString('base64'))).result.member.avatar;
  assert.notEqual(second, first, 'a different picture gets its own file');
  assert.notEqual(memberEvent().members[0].avatarVersion, version);
  assert.equal(existsSync(path), true, '#3062: the earlier upload is not overwritten');
  assert.equal(f.store.member('coder').persona, 'keep me');
  assert.equal(f.store.member('coder').permission_preset, 'read-only');
  f.store.close();
  const reopened = new Store(join(f.dir, 'test.sqlite3'));
  assert.equal(reopened.member('coder').avatar, second);
  reopened.close();
  const restored = new AvatarUploads(join(f.dir, 'avatars'));
  assert.deepEqual(restored.read(fileOf(second)), avatarImage('whale'));
});

test('avatar upload: invalid images, sizes, base64, missing members and non-owner are refused', async () => {
  const f = fixture();
  await f.roster.create({ name: 'coder' });
  const png = avatarImage('orange');
  const wrong = Buffer.from(png); wrong.writeUInt32BE(255, 16);
  for (const data of [Buffer.from('not png'), wrong, Buffer.alloc(256 * 1024 + 1)]) {
    const r = await f.call('POST', data.toString('base64'));
    assert.equal(r.status, 400); assert.match(r.result.error, /PNG|256/);
  }
  assert.equal((await f.call('POST', 'data:image/png;base64,AAAA')).status, 400);
  assert.equal((await f.call('POST', png.toString('base64'), false)).status, 401);
  assert.equal((await f.call('POST', png.toString('base64'), true, 'missing')).status, 404);
  assert.deepEqual(f.uploads.list(), [], 'nothing was stored');
  f.store.close();
});

test('#3062 reset and member removal keep the uploaded file; traversal is refused', async () => {
  const f = fixture();
  await f.roster.create({ name: 'coder' });
  const png = avatarImage('orange').toString('base64');
  const avatar = (await f.call('POST', png)).result.member.avatar;
  assert.equal((await f.call('DELETE')).status, 200);
  assert.equal(f.store.member('coder').avatar ?? '', '');
  assert.equal(existsSync(join(f.dir, 'avatars', fileOf(avatar))), true, 'a reset keeps the file for the picker');
  assert.equal((await f.call('POST', png)).result.member.avatar, avatar, 'the same picture is stored once');
  assert.equal(readdirSync(join(f.dir, 'avatars')).filter(n => n.endsWith('.png')).length, 1);
  f.roster.remove('coder');
  assert.equal(existsSync(join(f.dir, 'avatars', fileOf(avatar))), true, 'removing the member keeps the file');
  assert.equal(checkAvatar('upload:coder.png'), 'upload:coder.png');
  for (const value of ['upload:../coder.png', 'upload:a/b.png', 'upload:x.png?evil', 'upload:x_png.png']) assert.throws(() => checkAvatar(value));
  assert.equal(f.uploads.read('../coder.png'), undefined);
  assert.equal(f.uploads.has('upload:../coder.png'), false);
  f.store.close();
});

test('#3062 earlier uploads are listed newest first (legacy <id>.png too) for the owner only', async () => {
  const f = fixture();
  await f.roster.create({ name: 'coder' });
  assert.deepEqual((await f.list()).result, { avatars: [] });
  const a = (await f.call('POST', avatarImage('orange').toString('base64'))).result.member.avatar;
  const b = (await f.call('POST', avatarImage('whale').toString('base64'))).result.member.avatar;
  writeFileSync(join(f.dir, 'avatars', 'old-member.png'), avatarImage('dragon'));
  writeFileSync(join(f.dir, 'avatars', 'not_valid.png'), avatarImage('dragon'));
  const at = (s) => new Date(Date.now() - s * 1000);
  utimesSync(join(f.dir, 'avatars', 'old-member.png'), at(300), at(300));
  utimesSync(join(f.dir, 'avatars', fileOf(a)), at(200), at(200));
  utimesSync(join(f.dir, 'avatars', fileOf(b)), at(100), at(100));
  const listed = await f.list();
  assert.equal(listed.status, 200);
  assert.deepEqual(listed.result.avatars, [b, a, 'upload:old-member.png']);
  assert.equal((await f.list(false)).status, 401);
  f.store.close();
});

// #2878: an avatar change alone must not count as an edit, or the bridge restarts mid-dialog (Failed to fetch).
test('#2878 uploading or resetting an avatar is avatar-only; editing the persona is not', async () => {
  const f = fixture();
  await f.roster.create({ name: 'coder', cli: 'codex', persona: 'existing', permissionPreset: 'workspace-write' });
  f.puts.length = 0;
  assert.equal((await f.call('POST', avatarImage('orange').toString('base64'))).status, 200);
  assert.equal((await f.call('DELETE')).status, 200);
  assert.deepEqual(f.puts, [{ id: 'coder', avatarOnly: true }, { id: 'coder', avatarOnly: true }]);
  await f.roster.update('coder', { persona: 'changed' });
  assert.deepEqual(f.puts.at(-1), { id: 'coder', avatarOnly: false });
  f.store.close();
});

// #3062: picking an earlier upload in the dialog saves through update(); with nothing else changed it is avatar-only too.
test('#3062 saving the dialog with only a picked upload is avatar-only; a missing upload is refused', async () => {
  const f = fixture();
  await f.roster.create({ name: 'coder', cli: 'codex', persona: 'existing', permissionPreset: 'workspace-write' });
  const avatar = f.uploads.save(avatarImage('orange').toString('base64'));
  f.puts.length = 0;
  const m = f.store.member('coder');
  await f.roster.update('coder', { name: m.name, persona: 'existing', avatar, cli: 'codex', permissionPreset: 'workspace-write' });
  assert.equal(f.store.member('coder').avatar, avatar);
  assert.deepEqual(f.puts, [{ id: 'coder', avatarOnly: true }]);
  await f.roster.update('coder', { avatar: 'orange', persona: 'new persona' });
  assert.deepEqual(f.puts.at(-1), { id: 'coder', avatarOnly: false });
  await assert.rejects(f.roster.update('coder', { avatar: 'upload:u-00000000000000000000.png' }), /不存在/);
  f.store.close();
});
