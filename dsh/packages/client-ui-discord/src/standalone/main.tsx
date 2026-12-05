/** #2404: browser entry of lib/standalone/app.js (tsdown.config.ts); the shell page has a #root. */
import { mount } from './app.tsx'

const el = document.getElementById('root')
if (el !== null) mount(el)
