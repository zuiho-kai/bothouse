'use strict';

const fs = require('node:fs');
const path = require('node:path');
const { execFileSync } = require('node:child_process');

const PLACEHOLDER_USERS = new Set([
  'you', 'yourname', 'your-name', 'your_name', 'user', 'username', 'alice', 'bob',
  'dev', 'developer', 'runner', 'example', 'test', 'test-other', 'tester', 'admin',
  'administrator', 'me', 'name', 'someone', 'placeholder', 'xxx', 'agent', 'worker',
  'demo', 'ci', 'bot', 'owner', 'home', 'path', 'foo', 'bar', 'shared', 'nobody',
  'jane', 'ref', 'coder', 'supervisor', 'private', 'ubuntu', 'linuxbrew', 'node',
  'app', 'default', 'public', 'leigh',
]);

const SKIP_EXT = new Set([
  '.png', '.jpg', '.jpeg', '.webp', '.gif', '.avif', '.ico', '.svg',
  '.woff', '.woff2', '.ttf', '.eot', '.pdf', '.zip', '.tgz', '.gz',
  '.mp4', '.mp3', '.wav', '.mov', '.webm', '.bin', '.exe', '.dll', '.so', '.dylib',
]);

const SKIP_BASENAMES = new Set([
  'package-lock.json', 'pnpm-lock.yaml', 'yarn.lock', 'go.sum',
]);

const PERSONAL_HOME_RE = /(?:(?<![A-Za-z0-9._~-])\/(?:Users|home)\/|[A-Za-z]:\\+Users\\+|[A-Za-z]:\/Users\/)([A-Za-z0-9._-]+)(?=[\\/\s"'`,;:)\]}]|$)/g;
const PUBLIC_IP_URL_RE = /\b(?:https?|wss?):\/\/(\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3})(?::\d+)?/g;
const REAL_SNOWFLAKE_RE = /\b1[1-9]\d{17}\b/g;
const SYNTHETIC_SEQ_ID_RE = /^1234567890/;

function isSafeIPv4(ip) {
  const parts = ip.split('.').map(Number);
  if (parts.length !== 4 || parts.some((n) => !Number.isInteger(n) || n < 0 || n > 255)) {
    return true;
  }
  const [a, b, c] = parts;
  if (a === 0 || a === 10 || a === 127) return true;
  if (a === 172 && b >= 16 && b <= 31) return true;
  if (a === 192 && b === 168) return true;
  if (a === 169 && b === 254) return true;
  // RFC 6598 CGNAT / Tailscale non-routable range.
  if (a === 100 && b >= 64 && b <= 127) return true;
  if ((a === 192 && b === 0 && c === 2) ||
      (a === 198 && b === 51 && c === 100) ||
      (a === 203 && b === 0 && c === 113)) return true;
  if (ip === '1.1.1.1' || ip === '8.8.8.8' || ip === '8.8.4.4' || ip === '9.9.9.9' || ip === '1.2.3.4') {
    return true;
  }
  return false;
}

function shouldScanFile(relPath) {
  const norm = relPath.replace(/\\/g, '/');
  if (norm === '.github/ci/privacy-hygiene.cjs' || norm === '.github/ci/privacy-hygiene.test.cjs') {
    return false;
  }
  const base = path.posix.basename(norm);
  if (SKIP_BASENAMES.has(base)) return false;
  const ext = path.posix.extname(base).toLowerCase();
  if (SKIP_EXT.has(ext)) return false;
  return true;
}

function scanText(relPath, text) {
  const findings = [];
  const lines = text.split(/\r?\n/);
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (line.includes('privacy-ok')) continue;
    const lineNo = i + 1;

    PERSONAL_HOME_RE.lastIndex = 0;
    for (let m; (m = PERSONAL_HOME_RE.exec(line)) !== null;) {
      const user = m[1].toLowerCase();
      if (user.length > 1 && !user.startsWith('.') && !PLACEHOLDER_USERS.has(user)) {
        findings.push({ file: relPath, line: lineNo, rule: 'personal_home_path', match: m[0] });
      }
    }

    PUBLIC_IP_URL_RE.lastIndex = 0;
    for (let m; (m = PUBLIC_IP_URL_RE.exec(line)) !== null;) {
      if (!isSafeIPv4(m[1])) {
        findings.push({ file: relPath, line: lineNo, rule: 'public_ip_endpoint', match: m[0] });
      }
    }

    REAL_SNOWFLAKE_RE.lastIndex = 0;
    for (let m; (m = REAL_SNOWFLAKE_RE.exec(line)) !== null;) {
      if (!SYNTHETIC_SEQ_ID_RE.test(m[0])) {
        findings.push({ file: relPath, line: lineNo, rule: 'real_discord_snowflake', match: m[0] });
      }
    }
  }
  return findings;
}

function scanRepo(repoRoot) {
  const out = execFileSync('git', ['-C', repoRoot, 'ls-files', '-z'], { encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 });
  const files = out.split('\0').filter(Boolean);
  const findings = [];
  for (const rel of files) {
    if (!shouldScanFile(rel)) continue;
    const full = path.join(repoRoot, rel);
    let buf;
    try {
      buf = fs.readFileSync(full);
    } catch {
      continue;
    }
    if (buf.includes(0)) continue; // skip binary files
    findings.push(...scanText(rel, buf.toString('utf8')));
  }
  return findings;
}

module.exports = { isSafeIPv4, shouldScanFile, scanText, scanRepo };
