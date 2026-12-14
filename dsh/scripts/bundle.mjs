#!/usr/bin/env node
// Generate the DSH plugin the bridge embeds: bridge/core/dsh_bundle/{collab,packages}. Those two
// directories are not in git; dsh_bundle/install.sh is, and is left alone. `make dshbundle` in
// bridge/ runs this, and `make build` / `make build-noweb` run that first (same shape as hubsrc).
//
//   collab/                      dsh/collab without tests (the team rules stay in the bridge since #1662)
//   packages/bothouse-dsh-*/     dsh/packages/bothouse-dsh-* as committed
//   packages/client-ui-discord/  package.json, locale/ and lib/ (built here when its stamp does not match src)
//
// PNPM overrides the pnpm command (CI: PNPM="npx -y pnpm@10.34.7").
import { execSync, spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { basename, join } from 'node:path'

const dsh = join(import.meta.dirname, '..')
const core = join(dsh, '../bridge/core')
const out = join(core, 'dsh_bundle')
const pnpm = process.env.PNPM || 'pnpm'

for (const file of ['manifest.json', 'apply.mjs', 'dsh-acp-steer.patch']) {
  cpSync(join(dsh, 'runtime-patches', file), join(out, 'runtime-patches', file))
}

for (const dir of ['collab', 'packages']) rmSync(join(out, dir), { recursive: true, force: true })

// #2185: the channel page bothouse runs without DSH (collab/standalone.mjs) needs the plugin's pure-JS npm
// dependency, ws, next to it (node-datachannel is native, one build per OS: remote-p2p.mjs loadDatachannel
// installs it the first time a phone calls from outside, #2190): node_modules/ws here is found from collab/ by node's lookup, so a fresh
// machine needs no npm install. The version is the one collab/package.json pins; npm pack when no checkout has it.
const wsVersion = JSON.parse(readFileSync(join(dsh, 'collab/package.json'), 'utf8')).dependencies.ws
const wsOut = join(out, 'node_modules/ws')
const wsHave = () => { try { return JSON.parse(readFileSync(join(wsOut, 'package.json'), 'utf8')).version === wsVersion } catch { return false } }
if (!wsHave()) {
  rmSync(wsOut, { recursive: true, force: true })
  const tmp = mkdtempSync(join(tmpdir(), 'dshbundle-ws-'))
  execSync(`npm pack ws@${wsVersion} --silent`, { cwd: tmp, stdio: ['ignore', 'ignore', 'inherit'] })
  // #2190 审查 13: the tarball must be the one collab/pnpm-lock.yaml recorded (its sha512), not whatever the registry gives today.
  // \r?\n: a Windows checkout (core.autocrlf) gives the lock file CRLF line ends.
  const lock = readFileSync(join(dsh, 'collab/pnpm-lock.yaml'), 'utf8')
  const want = new RegExp(`\\r?\\n  ws@${wsVersion.replace(/\./g, '\\.')}:\\r?\\n    resolution: \\{integrity: (sha512-[^}\\s]+)\\}`).exec(lock)?.[1]
  const got = `sha512-${createHash('sha512').update(readFileSync(join(tmp, `ws-${wsVersion}.tgz`))).digest('base64')}`
  if (want === undefined || got !== want) throw new Error(`dshbundle: ws ${wsVersion} tarball ${got} does not match collab/pnpm-lock.yaml (${want ?? 'not recorded'})`)
  execSync(`tar -xzf ws-${wsVersion}.tgz`, { cwd: tmp, stdio: 'inherit' })
  mkdirSync(join(out, 'node_modules'), { recursive: true })
  cpSync(join(tmp, 'package'), wsOut, { recursive: true })
  rmSync(tmp, { recursive: true, force: true })
  if (!wsHave()) throw new Error(`dshbundle: ws ${wsVersion} not unpacked into ${wsOut}`)
}

// collab: everything the plugin runs or serves; tests, their fixtures and install leftovers stay out.
const skipDirs = new Set(['node_modules', 'test', 'ui-snap', 'desk-e2e'])
const skipFiles = new Set(['.npmrc', 'package-lock.json', '.DS_Store'])
cpSync(join(dsh, 'collab'), join(out, 'collab'), {
  recursive: true,
  filter: (src) => {
    const name = basename(src)
    return !skipDirs.has(name) && !skipFiles.has(name) && !name.endsWith('.test.mjs')
  },
})

for (const name of ['bothouse-dsh-desk', 'bothouse-dsh-panel', 'bothouse-dsh-devices']) {
  cpSync(join(dsh, 'packages', name), join(out, 'packages', name), { recursive: true, filter: (src) => basename(src) !== 'node_modules' })
}

// client-ui-discord: lib/ is a build product (tsdown + wrap-client.mjs). wrap-client.mjs --check
// compares the stamps in lib/client.js and lib/standalone/app.js (#2404 no-DSH page) with a digest of
// the build inputs, so an up-to-date lib/ is reused.
const ui = join(dsh, 'packages/client-ui-discord')
const fresh = () => spawnSync(process.execPath, ['scripts/wrap-client.mjs', '--check'], { cwd: ui, stdio: 'ignore' }).status === 0
if (!fresh()) {
  console.log('dshbundle: building client-ui-discord')
  execSync(`${pnpm} install --frozen-lockfile --ignore-workspace`, { cwd: ui, stdio: 'inherit' })
  execSync(`${pnpm} run bundle`, { cwd: ui, stdio: 'inherit' })
  if (!fresh()) throw new Error('dshbundle: client-ui-discord lib/ still does not match its sources after the build')
}
const uiOut = join(out, 'packages/client-ui-discord')
mkdirSync(uiOut, { recursive: true })
cpSync(join(ui, 'package.json'), join(uiOut, 'package.json'))
for (const dir of ['locale', 'lib']) cpSync(join(ui, dir), join(uiOut, dir), { recursive: true })
for (const f of ['collab/plugin.mjs', 'packages/client-ui-discord/lib/client.js', 'packages/client-ui-discord/lib/standalone/app.js', 'packages/client-ui-discord/lib/standalone/style.css']) {
  if (!existsSync(join(out, f))) throw new Error(`dshbundle: ${f} missing from ${out}`)
}
console.log(`dshbundle: wrote ${out}`)
