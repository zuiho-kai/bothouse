import { fileURLToPath } from 'node:url'
import { defineConfig } from 'tsdown'

// Standalone build (no DSH monorepo needed). client.js is emitted as CJS and then
// wrapped by scripts/wrap-client.mjs into the window.__ModuleLoader__ format the
// DSH web frontend loads from /plugins/; style.css is inlined into that wrapper.
const external = [/^@deepseek-ai\//, 'react', 'react-dom', /^react\//]

// Lightning CSS's default [hash] includes the absolute file path, so the same source
// produced different class names (and byte sizes) in different worktrees. [name] (the CSS
// module's file name) keeps scoped names stable and readable, and keeps two modules that
// both define e.g. .row from overriding each other.
const css = { modules: { generateScopedName: 'dshc_[name]_[local]' } }

export default defineConfig([
  {
    entry: { client: 'src/client/index.ts' },
    outDir: 'lib', format: 'cjs', platform: 'neutral',
    outExtensions: () => ({ js: '.js' }),
    external, dts: false, clean: true,
    css,
  },
  {
    entry: { index: 'src/index.ts' },
    outDir: 'lib', format: 'esm', platform: 'node',
    outExtensions: () => ({ js: '.js' }),
    external, dts: false, clean: false,
    css,
  },
  // #2404: the channels page bothouse serves without DSH (GET /collab, dsh/collab/plugin.mjs).
  // One browser script with React bundled in; the host primitives package is swapped for this
  // package's own MarkdownText (src/standalone/primitives.tsx). Emits lib/standalone/app.js + style.css.
  {
    entry: { app: 'src/standalone/main.tsx' },
    outDir: 'lib/standalone', format: 'iife', platform: 'browser',
    // iife output is named [name].iife.js by tsdown; the route serves a fixed app.js.
    outputOptions: { entryFileNames: 'app.js' },
    noExternal: [/.*/], dts: false, clean: false,
    alias: { '@deepseek-ai/dsh-client-ui-primitives': fileURLToPath(new URL('src/standalone/primitives.tsx', import.meta.url)) },
    define: { 'process.env.NODE_ENV': '"production"' },
    css,
  },
])
