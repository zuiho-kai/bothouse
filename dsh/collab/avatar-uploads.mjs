import { createHash, randomUUID } from 'node:crypto';
import { mkdirSync, readdirSync, readFileSync, renameSync, statSync, unlinkSync, utimesSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { CollabError } from './store.mjs';

export const UPLOAD_FILE = /^[a-z0-9-]+\.png$/;
export const MAX_AVATAR_BYTES = 256 * 1024;
const SIGNATURE = Buffer.from('89504e470d0a1a0a', 'hex');

/**
 * Local portraits; only validated filenames ever reach the filesystem.
 * #3062: an upload is named after its content (u-<sha256 prefix>.png), not after the member, so a
 * new upload or a reset never overwrites or deletes an earlier one; list() offers them all again.
 */
export class AvatarUploads {
  constructor(dir) { this.dir = dir; }

  /** Validated PNG bytes of a base64 upload: 256×256, at most MAX_AVATAR_BYTES. */
  static decode(png) {
    if (typeof png !== 'string' || !png || (png.length % 4 !== 0 || !/^[A-Za-z0-9+/]*={0,2}$/.test(png))) {
      throw new CollabError('invalid', '头像必须是有效的 PNG base64 数据（不含 data: 前缀）');
    }
    const bytes = Buffer.from(png, 'base64');
    if (bytes.length > MAX_AVATAR_BYTES) throw new CollabError('invalid', '头像不能超过 256KB');
    if (bytes.length < 33 || !bytes.subarray(0, 8).equals(SIGNATURE) || bytes.readUInt32BE(8) !== 13 || bytes.toString('ascii', 12, 16) !== 'IHDR') {
      throw new CollabError('invalid', '头像必须是 PNG 图片');
    }
    if (bytes.readUInt32BE(16) !== 256 || bytes.readUInt32BE(20) !== 256) throw new CollabError('invalid', '头像尺寸必须是 256×256 像素');
    return bytes;
  }

  /** Stores the image once per content and returns its avatar value (upload:<file>). */
  save(png) {
    const bytes = AvatarUploads.decode(png);
    const file = `u-${createHash('sha256').update(bytes).digest('hex').slice(0, 20)}.png`;
    mkdirSync(this.dir, { recursive: true, mode: 0o700 });
    const target = join(this.dir, file);
    let exists = false;
    try { exists = statSync(target).isFile(); } catch (error) { if (error.code !== 'ENOENT') throw error; }
    if (exists) {
      const now = new Date();
      utimesSync(target, now, now); // the same picture uploaded again moves to the front of list()
      return `upload:${file}`;
    }
    const temporary = join(this.dir, `${file}.${randomUUID()}.tmp`);
    try {
      writeFileSync(temporary, bytes, { mode: 0o600, flag: 'wx' });
      renameSync(temporary, target);
    } finally {
      try { unlinkSync(temporary); } catch (error) { if (error.code !== 'ENOENT') throw error; }
    }
    return `upload:${file}`;
  }

  read(file) {
    if (!UPLOAD_FILE.test(file)) return undefined;
    try { return readFileSync(join(this.dir, file)); } catch (error) { if (error.code === 'ENOENT') return undefined; throw error; }
  }

  /** Has the upload behind an avatar value (upload:<file>). */
  has(avatar) {
    const file = String(avatar ?? '').replace(/^upload:/, '');
    if (!UPLOAD_FILE.test(file)) return false;
    try { return statSync(join(this.dir, file)).isFile(); } catch (error) { if (error.code === 'ENOENT') return false; throw error; }
  }

  /** Every uploaded portrait (also the older <member id>.png ones) as avatar values, newest first. */
  list() {
    let names;
    try { names = readdirSync(this.dir); } catch (error) { if (error.code === 'ENOENT') return []; throw error; }
    return names
      .filter(name => UPLOAD_FILE.test(name))
      .map(name => { try { return { name, at: statSync(join(this.dir, name)).mtimeMs }; } catch { return undefined; } })
      .filter(entry => entry !== undefined)
      .sort((a, b) => b.at - a.at || a.name.localeCompare(b.name))
      .map(entry => `upload:${entry.name}`);
  }
}
