'use strict';

const { test } = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');
const { isSafeIPv4, shouldScanFile, scanText, scanRepo } = require('./privacy-hygiene.cjs');

const repoRoot = path.join(__dirname, '..', '..');

test('scanText allows placeholder paths, RFC5737/private IPs, synthetic IDs, and privacy-ok lines', () => {
  const sample = [
    'const home = "/Users/alice/workspace";',
    'const demo = "/home/bob/project";',
    'const win = "C:\\\\Users\\\\alice\\\\AppData";',
    'const relay = "https://198.51.100.10:8443/api";',
    'const local = "http://127.0.0.1:8080/health";',
    'const id = "1000000000000000101";',
    'const seq = "1234567890123456789";',
    'const ns = "1795243840735186000"; // privacy-ok',
  ].join('\n');
  assert.deepEqual(scanText('sample.js', sample), []);
});

test('scanText catches macOS/Linux/Windows personal paths, public IP endpoints, and 19-digit Snowflakes', () => {
  const sample = [
    'const p1 = "/Users/jdoe_private/repo";',
    'const p2 = "/Users/jdoe_private"',
    'const p3 = "/home/jdoe_private/work";',
    'const p4 = "C:\\\\Users\\\\jdoe_win\\\\AppData";',
    'const u = "https://45.12.34.56:8443/relay";',
    'const sf1 = "1183801673097957449";',
    'const sf2 = "1500000000000000001";',
    'const sf3 = "1700000000000000001";',
  ].join('\n');
  const got = scanText('bad.js', sample).map((f) => `${f.line}:${f.rule}`);
  assert.deepEqual(got, [
    '1:personal_home_path',
    '2:personal_home_path',
    '3:personal_home_path',
    '4:personal_home_path',
    '5:public_ip_endpoint',
    '6:real_discord_snowflake',
    '7:real_discord_snowflake',
    '8:real_discord_snowflake',
  ]);
});

test('shouldScanFile includes docs/ and skips lockfiles and binaries', () => {
  assert.equal(shouldScanFile('docs/guide.md'), true);
  assert.equal(shouldScanFile('pnpm-lock.yaml'), false);
  assert.equal(shouldScanFile('assets/logo.png'), false);
});

test('isSafeIPv4 distinguishes RFC5737/private ranges from public endpoints', () => {
  assert.equal(isSafeIPv4('127.0.0.1'), true);
  assert.equal(isSafeIPv4('10.0.0.1'), true);
  assert.equal(isSafeIPv4('192.168.1.5'), true);
  assert.equal(isSafeIPv4('198.51.100.42'), true);
  assert.equal(isSafeIPv4('203.0.113.7'), true);
  assert.equal(isSafeIPv4('45.12.34.56'), false);
  assert.equal(isSafeIPv4('139.59.10.20'), false);
});

test('tracked repository files pass static privacy hygiene gate', () => {
  const findings = scanRepo(repoRoot);
  if (findings.length > 0) {
    const preview = findings.slice(0, 20).map((f) => `${f.file}:${f.line} [${f.rule}] ${f.match}`).join('\n');
    assert.fail(`found ${findings.length} privacy hygiene issue(s):\n${preview}`);
  }
});
