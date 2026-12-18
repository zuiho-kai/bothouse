import { $, button, el } from './forms.mjs'

const paths = {
  pulse:'M2 12h4l3-8 5 16 3-8h5',
  palette:'M12 3a9 9 0 1 0 0 18h1a2 2 0 0 0 1-3.7 2 2 0 0 1 1-3.8h3A3 3 0 0 0 21 10c-.6-4-4.4-7-9-7ZM7 12h.2M10 8h.2M15 8h.2',
  channels:'M4 13V6a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2v3M4 11h7l4 4h6v5H3v-9M9 15h1',
  hive:'m12 2 8.5 5v10L12 22l-8.5-5V7zM3.5 7l8.5 5 8.5-5M12 12v10M8 9.5v-5m8 5V4.5M8 14.5l-4.5 2.6m12.5-2.6 4.5 2.6',
  town:'M3 5l6-2 6 2 6-2v16l-6 2-6-2-6 2ZM9 3v16m6-14v16',
  forum:'M14 13H8l-4 3V5a2 2 0 0 1 2-2h8a2 2 0 0 1 2 2v6a2 2 0 0 1-2 2ZM8 16v.5a2 2 0 0 0 2 2h6l4 3V10a2 2 0 0 0-1-1.7M8 8h4',
  moon:'M21 13a9 9 0 1 1-10-10 8 8 0 0 0 10 10Z',
  sun:'M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.4 1.4M17.6 17.6 19 19M19 5l-1.4 1.4M6.4 17.6 5 19M17 12a5 5 0 1 1-10 0 5 5 0 0 1 10 0',
  grid:'M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z',
  tasks:'M9 5h12M9 12h12M9 19h12M2 5l1.5 1.5L6 3.5M2 12l1.5 1.5L6 10.5M2 19l1.5 1.5L6 17.5',
  library:'M3.5 4v16M8.5 4v16M12.5 5l4-1 4 15-4 1z',
  house:'M3 10l9-7 9 7v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2zM9 21v-8h6v8',
  search:'M18 10.5a7.5 7.5 0 1 1-15 0 7.5 7.5 0 0 1 15 0Zm-2 5.5 5 5',
  plus:'M12 4v16M4 12h16', close:'M5 5l14 14M19 5 5 19',menu:'M4 6h16M4 12h16M4 18h16',
  settings:'M3 7h9m5 0h4M3 17h4m5 0h9M17 7a2.5 2.5 0 1 1-5 0 2.5 2.5 0 0 1 5 0M12 17a2.5 2.5 0 1 1-5 0 2.5 2.5 0 0 1 5 0',
  window:'M5 4h14a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2Zm6 8h7v5h-7zM6 7h4',
  radio:'M9.5 12a2.5 2.5 0 1 0 5 0 2.5 2.5 0 0 0-5 0ZM7.5 7.5a6.3 6.3 0 0 0 0 9m9-9a6.3 6.3 0 0 1 0 9M4.5 4.5a10.6 10.6 0 0 0 0 15m15-15a10.6 10.6 0 0 1 0 15',
  upRight:'M6 18 18 6M6 6h12v12', chevron:'m9 5 7 7-7 7',down:'m6 9 6 6 6-6',
  clip:'M20.4 11.3 12 19.8a6 6 0 1 1-8.4-8.5l8.7-8.7a4 4 0 0 1 5.6 5.7l-8.4 8.4a2 2 0 1 1-2.8-2.8l7.6-7.6',
  layers:'m12 3 10 5-10 5L2 8zM2 12l10 5 10-5M2 16l10 5 10-5',
  queue:'M3 5h12M3 11h8M3 17h5M22 16a6 6 0 1 1-12 0 6 6 0 1 1 12 0M16 13v3l2 1',
  send:'M12 20V4M5 11l7-7 7 7', clock:'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0M12 7v5l3 2',
  copy:'M9 9h12v12H9zM5 15H3V3h12v2',file:'M5 3h9l5 5v13H5zM14 3v6h5M9 13h6M9 17h4',
  check:'m4 12 5 5 11-11',run:'M8 4 20 12 8 20Z',
  share:'M3 17h5v5H3zM16 17h5v5h-5zM9.5 2h5v5h-5zM12 7v5M5.5 17v-5h13v5',
  laptop:'M4 5h16v12H4zM2 20h20M8 9l2 2-2 2m5 0h3',
  edit:'m15 5 4 4M4 20l5-1L21 7l-4-4L5 15Z',bookmark:'M6 3h12v18l-6-4-6 4Z',
  download:'M12 3v12M7 10l5 5 5-5M4 16v5h16v-5',
  chat:'M20 16a3 3 0 0 1-3 3h-7l-6 3v-5a3 3 0 0 1-1-2V7a3 3 0 0 1 3-3h11a3 3 0 0 1 3 3ZM8 10h8M8 14h4',
  star:'M12 2c1 7 3 9 10 10-7 1-9 3-10 10-1-7-3-9-10-10 7-1 9-3 10-10',
  alarm:'M5 11a7 7 0 1 1 14 0v4l2 3H3l2-3zM10 21h4M12 2v2',
  upload:'M12 16V3m-5 5 5-5 5 5M4 15v6h16v-6',
  cup:'M4 9h13v5a6 6 0 0 1-6 6h-1a6 6 0 0 1-6-6ZM17 10h1a3 3 0 0 1 0 6h-1M7 3v2m4-2v2m4-2v2',
}

export function icon(key) {
  const ns = 'http://www.w3.org/2000/svg', svg = document.createElementNS(ns, 'svg')
  const path = document.createElementNS(ns, 'path')
  svg.setAttribute('viewBox', '0 0 24 24')
  svg.setAttribute('aria-hidden', 'true')
  path.setAttribute('d', paths[key])
  svg.append(path)
  return svg
}
for (const host of document.querySelectorAll('[data-icon]')) host.prepend(icon(host.dataset.icon))

export function action(key, label, click, cls = '') {
  const b = button('', click, cls)
  b.append(icon(key), el('span',label))
  return b
}
export function avatar(person) {
  const image = el('img')
  image.className = 'avatar'
  image.alt = ''
  image.src = person.avatar
  image.loading = 'lazy'
  return image
}
export const time = value => new Date(value).toLocaleTimeString('zh-CN', {hour:'2-digit', minute:'2-digit'})
export function stamp(value) {
  const d = new Date(value)
  return (d.toDateString() === new Date().toDateString() ? '今天' : (d.getMonth()+1) + ' 月 ' + d.getDate() + ' 日') + ' ' + time(value)
}
export function row(title, detail, start, click) {
  const line = button('', click, 'list-row')
  const text = el('span',undefined,'rowtext')
  text.append(el('strong',title),el('small',detail))
  line.append(start,text)
  return line
}
export function heading(title, link) {
  const bar = el('div',undefined,'sectionhead')
  bar.append(el('h2',title))
  if (link) bar.append(link)
  return bar
}
let timer
export function toast(text, open) {
  const notice = $('#toast')
  notice.textContent = text
  if (open) notice.append(button('看进度',()=>{ notice.hidden=true;open() }))
  notice.hidden = false
  clearTimeout(timer)
  timer = setTimeout(() => { $('#toast').hidden = true }, 3700)
}
export async function copy(text) {
  await navigator.clipboard.writeText(text)
  toast('已复制')
}
export function download(name, text) {
  const anchor = el('a')
  anchor.download = name
  anchor.href = URL.createObjectURL(new Blob([text],{type:'text/plain;charset=utf-8'}))
  anchor.click()
  setTimeout(() => URL.revokeObjectURL(anchor.href),1000)
}
