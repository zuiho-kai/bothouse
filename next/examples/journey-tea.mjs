// stdin is a literal substring. Neither a command nor a path comes from chat.
import { lstatSync, readFileSync } from 'node:fs'

const menu = new URL('./茶单.md', import.meta.url)
if (!lstatSync(menu).isFile()) throw new Error('示例茶单须为普通文件')
const query = readFileSync(0, 'utf8').trim()
const line = readFileSync(menu, 'utf8').trim().split('\n').at(-1)
const drinks = line.replace(/。$/, '').split('、').filter(name => name.includes(query))
console.log(`共 ${drinks.length} 项：${drinks.join('、')}`)
