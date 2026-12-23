'use strict';

const { test } = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');
const { isSafeIPv4, scanText, scanRepo } = require('./privacy-hygiene.cjs');

const repoRoot = path.join(__dirname, '..', '..');

test('scanText allows placeholder paths, RFC5737/private IPs, and synthetic IDs', () => {
  const sample = [
    'const home = "/Users/alice/workspace";',
    'const demo = "/Users/you/project";',
    'const relay = "https://198.51.100.10:8443/api";',
    'const local = "http://127.0.0.1:8080/health";',
    'const id = "1000000000000000101";',
  ].join('\n');
  assert.deepEqual(scanText('sample.js', sample), []);
});

test('scanText catches personal home paths, public IP endpoints, and real Discord Snowflakes', () => {
  const sample = [
    'const p = "/Users/jdoe_private/repo";',
    'const u = "https://45.12.34.56:8443/relay";',
    'const sf = "1500000000000000001";',
  ].join('\n');
  const got = scanText('bad.js', sample).map((f) => `${f.line}:${f.rule}`);
  assert.deepEqual(got, [
    '1:personal_home_path',
    '2:public_ip_endpoint',
    '3:real_discord_snowflake',
  ]);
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
