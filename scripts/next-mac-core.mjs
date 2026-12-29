import { realpath, writeFile } from 'node:fs/promises'
import { createRequire } from 'node:module'
import { resolve, sep } from 'node:path'

// Use the same Rollup installation as the locked bridge/web Vite build.
export async function buildCore() {
  const web = createRequire(new URL('../bridge/web/package.json', import.meta.url))
  const { rollup } = createRequire(web.resolve('vite'))('rollup')
  const root = await realpath(new URL('../next/', import.meta.url))
  const bundle = await rollup({
    input: resolve(root, 'runtime/mac.mjs'),
    // service.mjs also exports worker functions. Their unused Node imports
    // must disappear entirely, including the filesystem and child process.
    treeshake: { moduleSideEffects: 'no-external' },
    plugins: [{
      name: 'mac-queue',
      resolveId(id, importer) {
        if (!importer) return
        if (id === 'node:crypto') return resolve(root, 'runtime/mac-crypto.mjs')
        if (id.startsWith('node:')) return { id, external: true }
        if (!id.startsWith('./') && !id.startsWith('../')) throw new Error('Expected a local Next module: ' + id)
      },
      async load(id) {
        const path = await realpath(id)
        if (!path.startsWith(root + sep) || !path.endsWith('.mjs')) throw new Error('Unexpected Next source: ' + id)
      },
    }],
    onwarn(warning) { throw new Error(warning.message) },
  })
  const { output } = await bundle.generate({ format: 'iife' })
  const [chunk] = output
  if (output.length !== 1 || chunk.imports.length || chunk.dynamicImports.length)
    throw new Error('The native queue must run without external modules')
  return chunk.code
}

if (import.meta.main) {
  const out = process.argv[2]
  if (!out) throw new Error('Usage: node scripts/next-mac-core.mjs <out.js>')
  await writeFile(out, await buildCore())
}
